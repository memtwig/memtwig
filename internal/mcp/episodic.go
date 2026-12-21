package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/episodic"
	"github.com/memtwig/memtwig/internal/lint"
	"github.com/memtwig/memtwig/internal/scope"
)

// Episodic memory surface: the five local OSS tools (memory_episode_*) and the
// cloud consumer `episode` tool. The canonical store is the append-only JSONL
// log under <vault>/.episodes (internal/episodic); every write here best-effort
// refreshes the rebuildable SQLite index via SyncVaultEpisodes.

func epStrArg(args map[string]any, k string) string {
	if v, ok := args[k].(string); ok {
		return v
	}
	return ""
}

func epIntArg(args map[string]any, k string, def int) int {
	switch v := args[k].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return n
		}
	}
	return def
}

// epIntArgOK returns the value and whether the argument was present and numeric.
func epIntArgOK(args map[string]any, k string) (int, bool) {
	switch v := args[k].(type) {
	case float64:
		return int(v), true
	case int:
		return v, true
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return n, true
		}
	}
	return 0, false
}

func sanitizeEpisodeSpans(spans []episodic.Span) []episodic.Span {
	out := make([]episodic.Span, len(spans))
	for i, sp := range spans {
		sp.Text = sanitizeRecall(lint.StripInvisibleUnicode(sp.Text))
		sp.Summary = sanitizeRecall(lint.StripInvisibleUnicode(sp.Summary))
		out[i] = sp
	}
	return out
}

// sanitizePendingBlock copies blk with every input sanitized (private blocks
// stripped, secrets redacted, invisible Unicode removed): pending inputs are
// raw stored episode text and must never reach the model unsanitized.
func sanitizePendingBlock(blk *episodic.PendingBlock) *episodic.PendingBlock {
	if blk == nil {
		return nil
	}
	cp := *blk
	cp.Inputs = make([]string, len(blk.Inputs))
	for i, in := range blk.Inputs {
		cp.Inputs[i] = sanitizeRecall(lint.StripInvisibleUnicode(in))
	}
	return &cp
}

// sanitizeInvalidated sanitizes summary text of invalidated nodes in payloads.
func sanitizeInvalidated(nodes []episodic.Node) []episodic.Node {
	if nodes == nil {
		return []episodic.Node{}
	}
	out := make([]episodic.Node, len(nodes))
	for i, n := range nodes {
		n.Summary = sanitizeRecall(lint.StripInvisibleUnicode(n.Summary))
		out[i] = n
	}
	return out
}

// episodePathAllowed reports whether av may touch episodic logs of scopeName:
// full access, or a PathGlobs allowlist covering .episodes/<scope>.jsonl. A
// restricted vault (e.g. personal with PathGlobs=["persona/**"] exposed inside
// an org session) must never win automatic vault scoring nor be reachable by
// an explicit vault argument.
func episodePathAllowed(av scope.ActiveVault, scopeName string) bool {
	rel, err := episodic.RelPath(scopeName)
	if err != nil {
		return false
	}
	return av.FullAccess || av.AllowsPath(rel)
}

// isPrivateEpisodeScope reports whether a scope belongs to the private
// namespace ("private" or any "private*" scope), mirroring the Cloud private
// folder rule. Private scopes are hidden from the Cloud MCP surface.
func isPrivateEpisodeScope(scopeName string) bool {
	s, err := episodic.NormalizeScope(scopeName)
	if err != nil {
		return false
	}
	return strings.HasPrefix(s, "private")
}

// episodePendingInfo reports the pending-block count and the next ready block.
func episodePendingInfo(root, scopeName string) (int, *episodic.PendingBlock) {
	st, err := episodic.LoadState(root, scopeName)
	if err != nil {
		return 0, nil
	}
	return len(episodic.PendingNodes(st)), episodic.NextReadyPending(st)
}

// pendingCompressionBlock picks the block an agent should compress inline right
// after an Add: the just-closed block when it is ready, else the next ready one.
func pendingCompressionBlock(res episodic.AddResult) *episodic.PendingBlock {
	if res.Pending != nil && res.Pending.Ready {
		return res.Pending
	}
	return res.NextPending
}

func syncEpisodesBestEffort(ctx context.Context, s *Server, vaultName, root string) {
	if s == nil || s.Store == nil {
		return
	}
	_ = s.Store.SyncVaultEpisodes(ctx, vaultName, root, s.Cfg)
}

// resolveEpisodeVault picks the vault for an episode operation on scopeName.
// Only vaults allowed to touch .episodes/<scope>.jsonl participate: a named
// vault without that access is refused, and automatic scoring never selects
// such a vault (cross-vault leak guard). Without a name the primary vault
// wins (first full-access vault, else the first active one), mirroring the
// CLI's resolvePrimaryVault. Writes require default_write="direct".
func (s *Server) resolveEpisodeVault(vaultArg, scopeName string, write bool) (scope.ActiveVault, string, string) {
	// Base list resolves without the tool-supplied vault name: passing the
	// name to scope.Resolve would upgrade a restricted always_include vault
	// to FullAccess, defeating the PathGlobs check below. A named vault that
	// is absent from the base list keeps the legacy explicit-activation
	// semantics (scope.Resolve --vault), but a vault present in the base
	// list is judged strictly on its base access level.
	all := s.activeVaults("")
	if vaultArg != "" {
		inBase := false
		for _, av := range all {
			if av.Name == vaultArg {
				inBase = true
				break
			}
		}
		if !inBase {
			for _, av := range s.activeVaults(vaultArg) {
				if av.Name == vaultArg {
					all = append(all, av)
				}
			}
		}
	}
	candidates := make([]scope.ActiveVault, 0, len(all))
	for _, av := range all {
		if episodePathAllowed(av, scopeName) {
			candidates = append(candidates, av)
		}
	}
	if vaultArg != "" {
		for _, av := range candidates {
			if av.Name == vaultArg {
				if write && av.Config.DefaultWrite != "direct" {
					return scope.ActiveVault{}, "", fmt.Sprintf("vault %q has default_write=%q: episode writes require a direct vault", av.Name, av.Config.DefaultWrite)
				}
				return av, config.ExpandHome(av.Config.Path), ""
			}
		}
		// Refused: distinguish "not in scope at all" from "in scope but
		// .episodes/ denied by PathGlobs".
		for _, av := range all {
			if av.Name == vaultArg {
				return scope.ActiveVault{}, "", fmt.Sprintf("vault %q is not allowed to access .episodes/ in current scope", vaultArg)
			}
		}
		return scope.ActiveVault{}, "", fmt.Sprintf("vault %q is not in current scope", vaultArg)
	}
	if len(candidates) == 0 {
		return scope.ActiveVault{}, "", "no active vault in current scope is allowed to access .episodes/"
	}
	active := candidates
	pick := active[0]
	if write {
		// Unnamed writes prefer a direct vault (full-access direct first):
		// a readonly/propose vault must never shadow the writable default.
		best := -1
		for _, av := range active {
			score := 0
			if av.Config.DefaultWrite == "direct" {
				score += 2
			}
			if av.FullAccess {
				score++
			}
			if score > best {
				best, pick = score, av
			}
		}
	} else {
		for _, av := range active {
			if av.FullAccess {
				pick = av
				break
			}
		}
	}
	if write && pick.Config.DefaultWrite != "direct" {
		return scope.ActiveVault{}, "", fmt.Sprintf("vault %q has default_write=%q: episode writes require a direct vault", pick.Name, pick.Config.DefaultWrite)
	}
	return pick, config.ExpandHome(pick.Config.Path), ""
}

func episodeJSON(payload map[string]any) (string, bool) {
	b, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err.Error(), true
	}
	return string(b), false
}

func episodeScopeArg(args map[string]any) (string, string) {
	scopeName, err := episodic.NormalizeScope(epStrArg(args, "scope"))
	if err != nil {
		return "", err.Error()
	}
	return scopeName, ""
}

// episodeRangeArgs extracts required start/end (start=0 is valid, so presence
// is checked explicitly).
func episodeRangeArgs(args map[string]any) (int, int, string) {
	start, ok1 := epIntArgOK(args, "start")
	end, ok2 := epIntArgOK(args, "end")
	if !ok1 || !ok2 {
		return 0, 0, "start and end are required"
	}
	return start, end, ""
}

// --- local OSS tools (memory_episode_*) --------------------------------------

func (s *Server) episodeAdd(ctx context.Context, args map[string]any) (string, bool) {
	text := epStrArg(args, "text")
	if strings.TrimSpace(text) == "" {
		return "text is required", true
	}
	if findings := s.scanWriteSecrets(text); len(findings) > 0 {
		return lint.SecretRejectionMessage(findings), true
	}
	scopeName, errMsg := episodeScopeArg(args)
	if errMsg != "" {
		return errMsg, true
	}
	if s.isCloud() && isPrivateEpisodeScope(scopeName) {
		return fmt.Sprintf("scope %q is private and hidden from AI", scopeName), true
	}
	av, root, errMsg := s.resolveEpisodeVault(epStrArg(args, "vault"), scopeName, true)
	if errMsg != "" {
		return errMsg, true
	}
	res, err := episodic.Add(root, scopeName, epStrArg(args, "date"), text)
	if err != nil {
		return err.Error(), true
	}
	syncEpisodesBestEffort(ctx, s, av.Name, root)
	pending := sanitizePendingBlock(pendingCompressionBlock(res))
	return episodeJSON(map[string]any{
		"vault":               av.Name,
		"scope":               scopeName,
		"episode":             res.Episode,
		"total":               res.Total,
		"pending":             pending,
		"pending_compression": pending,
		"next_pending":        sanitizePendingBlock(res.NextPending),
	})
}

func (s *Server) episodeCompress(ctx context.Context, args map[string]any) (string, bool) {
	scopeName, errMsg := episodeScopeArg(args)
	if errMsg != "" {
		return errMsg, true
	}
	if s.isCloud() && isPrivateEpisodeScope(scopeName) {
		return fmt.Sprintf("scope %q is private and hidden from AI", scopeName), true
	}
	av, root, errMsg := s.resolveEpisodeVault(epStrArg(args, "vault"), scopeName, true)
	if errMsg != "" {
		return errMsg, true
	}
	start, end, errMsg := episodeRangeArgs(args)
	if errMsg != "" {
		return errMsg, true
	}
	summary := epStrArg(args, "summary")
	if strings.TrimSpace(summary) == "" {
		return "summary is required", true
	}
	if findings := s.scanWriteSecrets(summary); len(findings) > 0 {
		return lint.SecretRejectionMessage(findings), true
	}
	res, err := episodic.Compress(root, scopeName, start, end, summary)
	if err != nil {
		return err.Error(), true
	}
	syncEpisodesBestEffort(ctx, s, av.Name, root)
	nextPending := sanitizePendingBlock(res.NextPending)
	return episodeJSON(map[string]any{
		"vault":               av.Name,
		"scope":               scopeName,
		"node":                res.Node,
		"next_pending":        nextPending,
		"pending_compression": nextPending,
	})
}

func (s *Server) episodeTimeline(args map[string]any) (string, bool) {
	scopeName, errMsg := episodeScopeArg(args)
	if errMsg != "" {
		return errMsg, true
	}
	if s.isCloud() && isPrivateEpisodeScope(scopeName) {
		return fmt.Sprintf("scope %q is private and hidden from AI", scopeName), true
	}
	vaultArg := epStrArg(args, "vault")
	av, root, errMsg := s.resolveEpisodeVault(vaultArg, scopeName, false)
	if errMsg != "" {
		return errMsg, true
	}
	budget := epIntArg(args, "budget", episodic.DefaultBudget)
	if budget > episodic.MaxBudget {
		budget = episodic.MaxBudget
	}
	res, err := episodic.Timeline(root, scopeName, budget)
	if err != nil {
		return err.Error(), true
	}
	res.Spans = sanitizeEpisodeSpans(res.Spans)
	pendingCount, nextPending := episodePendingInfo(root, scopeName)
	scopes, _ := episodic.ListScopes(root)
	if scopes == nil {
		scopes = []string{}
	}
	filteredScopes := scopes[:0]
	for _, sc := range scopes {
		if s.isCloud() && isPrivateEpisodeScope(sc) {
			continue
		}
		if !episodePathAllowed(av, sc) {
			continue
		}
		filteredScopes = append(filteredScopes, sc)
	}
	scopes = filteredScopes
	vaultNames := make([]string, 0)
	for _, a := range s.activeVaults("") {
		if episodePathAllowed(a, scopeName) {
			vaultNames = append(vaultNames, a.Name)
		}
	}
	rendered := lint.WrapUntrustedData("memtwig_episodic_memory", `source="memtwig"`, episodic.RenderTimeline(av.Name, res))
	return episodeJSON(map[string]any{
		"vault":         av.Name,
		"vaults":        vaultNames,
		"scope":         res.Scope,
		"scopes":        scopes,
		"total":         res.Total,
		"budget":        res.Budget,
		"spans":         res.Spans,
		"pending_count": pendingCount,
		"next_pending":  sanitizePendingBlock(nextPending),
		"rendered":      rendered,
	})
}

func (s *Server) episodeZoom(args map[string]any) (string, bool) {
	scopeName, errMsg := episodeScopeArg(args)
	if errMsg != "" {
		return errMsg, true
	}
	if s.isCloud() && isPrivateEpisodeScope(scopeName) {
		return fmt.Sprintf("scope %q is private and hidden from AI", scopeName), true
	}
	av, root, errMsg := s.resolveEpisodeVault(epStrArg(args, "vault"), scopeName, false)
	if errMsg != "" {
		return errMsg, true
	}
	start, end, errMsg := episodeRangeArgs(args)
	if errMsg != "" {
		return errMsg, true
	}
	spans, err := episodic.Zoom(root, scopeName, start, end)
	if err != nil {
		return err.Error(), true
	}
	return episodeJSON(map[string]any{
		"vault": av.Name,
		"scope": scopeName,
		"start": start,
		"end":   end,
		"spans": sanitizeEpisodeSpans(spans),
	})
}

func (s *Server) episodeForget(ctx context.Context, args map[string]any) (string, bool) {
	scopeName, errMsg := episodeScopeArg(args)
	if errMsg != "" {
		return errMsg, true
	}
	if s.isCloud() && isPrivateEpisodeScope(scopeName) {
		return fmt.Sprintf("scope %q is private and hidden from AI", scopeName), true
	}
	av, root, errMsg := s.resolveEpisodeVault(epStrArg(args, "vault"), scopeName, true)
	if errMsg != "" {
		return errMsg, true
	}
	start, end, errMsg := episodeRangeArgs(args)
	if errMsg != "" {
		return errMsg, true
	}
	res, err := episodic.Forget(root, scopeName, start, end)
	if err != nil {
		return err.Error(), true
	}
	syncEpisodesBestEffort(ctx, s, av.Name, root)
	return episodeJSON(map[string]any{
		"vault":        av.Name,
		"scope":        res.Scope,
		"start":        res.Start,
		"end":          res.End,
		"invalidated":  sanitizeInvalidated(res.Invalidated),
		"next_pending": sanitizePendingBlock(res.NextPending),
	})
}

// --- cloud consumer tool (episode) -------------------------------------------

func isEpisodeWriteAction(action string) bool {
	switch action {
	case "add", "compress", "forget":
		return true
	}
	return false
}

func episodePendingText(blk *episodic.PendingBlock) string {
	blk = sanitizePendingBlock(blk)
	if blk == nil {
		return ""
	}
	var header strings.Builder
	fmt.Fprintf(&header, "Pending compression [%d,%d) mode=%s: call episode action=\"compress\" with start=%d, end=%d and a one-line summary (max %d bytes) of these inputs:", blk.Start, blk.End, blk.Mode, blk.Start, blk.End, episodic.MaxEpisodeBytes)
	var inputs strings.Builder
	for i, in := range blk.Inputs {
		clean := sanitizeRecall(lint.StripInvisibleUnicode(in))
		inputs.WriteString(fmt.Sprintf("\n%d. %s", i+1, oneLine(clean, episodic.MaxEpisodeBytes)))
	}
	wrapped := lint.WrapUntrustedData("memtwig_episodic_memory", `source="memtwig"`, strings.TrimLeft(inputs.String(), "\n"))
	return "\n" + header.String() + "\n" + wrapped
}

func (s *Server) toolEpisode(ctx context.Context, args map[string]any) cloudToolResult {
	av, root, ok := s.cloudVault()
	if !ok {
		return toolError("no memory vault is available")
	}
	action := strings.ToLower(strings.TrimSpace(epStrArg(args, "action")))
	if action == "" {
		return toolError("action is required (add, timeline, zoom, compress, forget)")
	}
	write := isEpisodeWriteAction(action)
	switch action {
	case "add", "timeline", "zoom", "compress", "forget":
	default:
		return toolError("unknown action %q (add, timeline, zoom, compress, forget)", action)
	}
	if write {
		if s.ReadOnly {
			return toolError("this memory connection is read-only: episode %s is not available", action)
		}
		if av.Config.DefaultWrite != "direct" {
			return toolError("this memory is read-only: nothing was saved")
		}
	}
	scopeName, errMsg := episodeScopeArg(args)
	if errMsg != "" {
		return toolError("%s", errMsg)
	}
	if isPrivateEpisodeScope(scopeName) {
		return toolError("scope %q is private and hidden from AI", scopeName)
	}
	if !episodePathAllowed(av, scopeName) {
		return toolError("vault %q is not allowed to access .episodes/ in current scope", av.Name)
	}

	switch action {
	case "add":
		text := epStrArg(args, "text")
		if strings.TrimSpace(text) == "" {
			return toolError("text is required for action \"add\"")
		}
		text, _ = sanitizeMemoryContent(text)
		if strings.TrimSpace(text) == "" {
			return toolError("text is required for action \"add\"")
		}
		res, err := episodic.Add(root, scopeName, epStrArg(args, "date"), text)
		if err != nil {
			return toolError("%s", err.Error())
		}
		syncEpisodesBestEffort(ctx, s, av.Name, root)
		pending := sanitizePendingBlock(pendingCompressionBlock(res))
		textOut := fmt.Sprintf("Saved episode #%d (scope %s).", res.Episode.Idx, scopeName) + episodePendingText(pending)
		structured := map[string]any{
			"action":              "add",
			"scope":               scopeName,
			"episode":             res.Episode,
			"total":               res.Total,
			"pending":             pending,
			"pending_compression": pending,
			"next_pending":        sanitizePendingBlock(res.NextPending),
		}
		return cloudToolResult{Text: textOut, Structured: structured}

	case "timeline":
		budget := epIntArg(args, "budget", episodic.DefaultBudget)
		if budget > episodic.MaxBudget {
			budget = episodic.MaxBudget
		}
		res, err := episodic.Timeline(root, scopeName, budget)
		if err != nil {
			return toolError("%s", err.Error())
		}
		res.Spans = sanitizeEpisodeSpans(res.Spans)
		pendingCount, nextPending := episodePendingInfo(root, scopeName)
		scopes, _ := episodic.ListScopes(root)
		if scopes == nil {
			scopes = []string{}
		}
		filtered := scopes[:0]
		for _, sc := range scopes {
			if !isPrivateEpisodeScope(sc) {
				filtered = append(filtered, sc)
			}
		}
		scopes = filtered
		var sb strings.Builder
		fmt.Fprintf(&sb, "Episodic timeline (scope=%s, %d episodes):", res.Scope, res.Total)
		for _, span := range res.Spans {
			sb.WriteString("\n" + oneLine(episodic.RenderSpan(span), 400))
		}
		textOut := lint.WrapUntrustedData("memtwig_episodic_memory", `source="memtwig"`, sb.String())
		return cloudToolResult{
			Text: textOut,
			Structured: map[string]any{
				"action":        "timeline",
				"scope":         res.Scope,
				"scopes":        scopes,
				"total":         res.Total,
				"budget":        res.Budget,
				"spans":         res.Spans,
				"pending_count": pendingCount,
				"next_pending":  sanitizePendingBlock(nextPending),
			},
		}

	case "zoom":
		start, end, errMsg := episodeRangeArgs(args)
		if errMsg != "" {
			return toolError("%s", errMsg)
		}
		spans, err := episodic.Zoom(root, scopeName, start, end)
		if err != nil {
			return toolError("%s", err.Error())
		}
		spans = sanitizeEpisodeSpans(spans)
		var sb strings.Builder
		for _, span := range spans {
			if sb.Len() > 0 {
				sb.WriteString("\n")
			}
			sb.WriteString(oneLine(episodic.RenderSpan(span), 400))
		}
		textOut := lint.WrapUntrustedData("memtwig_episodic_memory", `source="memtwig"`, sb.String())
		return cloudToolResult{
			Text: textOut,
			Structured: map[string]any{
				"action": "zoom",
				"scope":  scopeName,
				"start":  start,
				"end":    end,
				"spans":  spans,
			},
		}

	case "compress":
		start, end, errMsg := episodeRangeArgs(args)
		if errMsg != "" {
			return toolError("%s", errMsg)
		}
		summary := epStrArg(args, "summary")
		if strings.TrimSpace(summary) == "" {
			return toolError("summary is required for action \"compress\"")
		}
		summary, _ = sanitizeMemoryContent(summary)
		if strings.TrimSpace(summary) == "" {
			return toolError("summary is required for action \"compress\"")
		}
		res, err := episodic.Compress(root, scopeName, start, end, summary)
		if err != nil {
			return toolError("%s", err.Error())
		}
		syncEpisodesBestEffort(ctx, s, av.Name, root)
		nextPending := sanitizePendingBlock(res.NextPending)
		textOut := fmt.Sprintf("Compressed [%d,%d): %s", res.Node.Start, res.Node.End, res.Node.Summary) + episodePendingText(nextPending)
		return cloudToolResult{
			Text: textOut,
			Structured: map[string]any{
				"action":              "compress",
				"scope":               scopeName,
				"node":                res.Node,
				"next_pending":        nextPending,
				"pending_compression": nextPending,
			},
		}

	case "forget":
		start, end, errMsg := episodeRangeArgs(args)
		if errMsg != "" {
			return toolError("%s", errMsg)
		}
		res, err := episodic.Forget(root, scopeName, start, end)
		if err != nil {
			return toolError("%s", err.Error())
		}
		syncEpisodesBestEffort(ctx, s, av.Name, root)
		return cloudToolResult{
			Text: fmt.Sprintf("Forgot [%d,%d) (scope %s): invalidated %d summary node(s).", res.Start, res.End, res.Scope, len(res.Invalidated)),
			Structured: map[string]any{
				"action":       "forget",
				"scope":        res.Scope,
				"start":        res.Start,
				"end":          res.End,
				"invalidated":  sanitizeInvalidated(res.Invalidated),
				"next_pending": sanitizePendingBlock(res.NextPending),
			},
		}
	}
	return toolError("unknown action %q", action)
}
