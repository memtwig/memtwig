package cloud

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/memtwig/memtwig/internal/mcp"
	"github.com/memtwig/memtwig/internal/proposal"
)

// privateToolErrorText is the exact refusal MCP clients see for private paths.
const privateToolErrorText = "path is private and hidden from AI"

// privateMCPTarget reports whether a tools/call targets a private note and must
// be refused before the MCP server runs (fetch/memory_read/memory_write/
// memory_edit/memory_propose/memory_delete/forget by id, proposal decisions on
// private paths, remember items filed under a private topic, forget-by-query
// that matches only a private note).
func privateMCPTarget(toolName string, args map[string]any, vaultDir string) bool {
	if args == nil {
		return false
	}
	str := func(k string) string {
		if v, ok := args[k].(string); ok {
			return v
		}
		return ""
	}
	anyPrivate := func(vals ...string) bool {
		for _, v := range vals {
			if isPrivatePath(v) {
				return true
			}
		}
		return false
	}
	strList := func(k string) []string {
		raw, ok := args[k].([]any)
		if !ok {
			return nil
		}
		out := make([]string, 0, len(raw))
		for _, e := range raw {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}

	switch toolName {
	case "fetch":
		return anyPrivate(append([]string{str("id")}, strList("ids")...)...)
	case "memory_read":
		return anyPrivate(append([]string{str("path")}, strList("paths")...)...)
	case "memory_write", "memory_edit", "memory_propose", "memory_delete":
		return anyPrivate(str("path"))
	case "memory_decide":
		return anyPrivate(str("note_path"))
	case "forget":
		if anyPrivate(str("id")) {
			return true
		}
		return str("id") == "" && forgetQueryMatchesOnlyPrivate(vaultDir, str("query"))
	case "remember":
		if anyPrivate(str("topic")) {
			return true
		}
		if strings.EqualFold(strings.TrimSpace(str("kind")), "episode") && isPrivateScopeArg(str("topic")) {
			return true
		}
		for _, item := range strListItems(args, "items") {
			if anyPrivate(item) {
				return true
			}
		}
		if hasPrivateEpisodeItem(args) {
			return true
		}
		return false
	case "episode", "memory_episode_add", "memory_episode_compress", "memory_episode_timeline", "memory_episode_zoom", "memory_episode_forget":
		return isPrivateScopeArg(str("scope"))
	case "memory_proposal_decide":
		return proposalTargetsPrivate(vaultDir, str("id"))
	}
	return false
}

func isPrivateScopeArg(raw string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(raw)), "private")
}

func hasPrivateEpisodeItem(args map[string]any) bool {
	raw, ok := args["items"].([]any)
	if !ok {
		return false
	}
	for _, e := range raw {
		m, ok := e.(map[string]any)
		if !ok {
			continue
		}
		kind, _ := m["kind"].(string)
		topic, _ := m["topic"].(string)
		if strings.EqualFold(strings.TrimSpace(kind), "episode") && isPrivateScopeArg(topic) {
			return true
		}
	}
	return false
}

// strListItems extracts one string field (here: topic) from each object in an
// array argument such as remember items[].
func strListItems(args map[string]any, key string) []string {
	raw, ok := args[key].([]any)
	if !ok {
		return nil
	}
	var out []string
	for _, e := range raw {
		if m, ok := e.(map[string]any); ok {
			if s, ok := m["topic"].(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

// forgetQueryMatchesOnlyPrivate mirrors forget-by-query semantics: the server
// archives only when exactly one note matches, so a query that matches a
// private note and no public note must be refused up front.
func forgetQueryMatchesOnlyPrivate(vaultDir, query string) bool {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" || vaultDir == "" {
		return false
	}
	notes, err := walkPanelNotes(vaultDir)
	if err != nil {
		return false
	}
	privateHit, publicHit := false, false
	for _, n := range notes {
		body := n.Body
		if strings.TrimSpace(body) == "" {
			body = n.Raw
		}
		if !strings.Contains(strings.ToLower(n.RelPath+" "+n.Title+" "+body), q) {
			continue
		}
		if isPrivatePath(n.RelPath) {
			privateHit = true
		} else {
			publicHit = true
		}
	}
	return privateHit && !publicHit
}

func proposalTargetsPrivate(vaultDir, id string) bool {
	if strings.TrimSpace(id) == "" || vaultDir == "" {
		return false
	}
	props, err := proposal.List(vaultDir, false)
	if err != nil {
		return false
	}
	for _, p := range props {
		if p.ID == id && isPrivatePath(p.Path) {
			return true
		}
	}
	return false
}

// privateToolErrorResponse builds a JSON-RPC tools/call error result.
func privateToolErrorResponse(id json.RawMessage, protocolVersion string) []byte {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	result := map[string]any{
		"content": []map[string]string{{"type": "text", "text": privateToolErrorText}},
		"isError": true,
	}
	if protocolVersion == mcp.ProtocolVersion20260728 {
		result["resultType"] = mcp.ResultTypeComplete
	}
	resp := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"result":  result,
	}
	b, _ := json.Marshal(resp)
	return b
}

var reNumberedHitLine = regexp.MustCompile(`^\s*\d+\.\s`)

// shouldFilterPrivateMCPResponse reports whether an MCP response may contain
// cross-vault listings/hits/snapshots that need post-filtering. Verified single-note
// reads (fetch / memory_read) already pass privateMCPTarget up front and must not
// have lines stripped from legitimate public note prose.
func shouldFilterPrivateMCPResponse(method, toolName string) bool {
	if method != "tools/call" {
		return method == "resources/list" || method == "resources/read"
	}
	switch toolName {
	case "search", "memory_search", "get_context", "memory_list", "memory_proposals", "memory_status":
		return true
	}
	return false
}

// filterPrivateMCPResponse strips private-note hits from an MCP JSON-RPC
// response: structuredContent results/snapshots and text content (JSON payloads
// for memory_search/memory_list, wrapped hit lists for cloud search/get_context).
// Responses without any private path reference pass through byte-identical.
func filterPrivateMCPResponse(resp []byte) []byte {
	if len(resp) == 0 || !rePrivatePathRef.Match(resp) {
		return resp
	}
	var root map[string]any
	if err := json.Unmarshal(resp, &root); err != nil {
		return resp
	}
	result, ok := root["result"].(map[string]any)
	if !ok {
		return resp
	}
	filtered, ok := filterPrivateValue(result).(map[string]any)
	if !ok {
		return resp
	}
	root["result"] = filtered
	out, err := json.Marshal(root)
	if err != nil {
		return resp
	}
	return out
}

// filterPrivateValue recursively drops private hit objects / private path
// strings from arrays and sanitizes snapshot/text strings.
func filterPrivateValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			switch k {
			case "snapshot":
				if s, ok := val.(string); ok {
					out[k] = sanitizePrivateLines(s)
					continue
				}
			case "text":
				if s, ok := val.(string); ok {
					out[k] = filterPrivateMCPText(s)
					continue
				}
			}
			out[k] = filterPrivateValue(val)
		}
		return out
	case []any:
		out := make([]any, 0, len(t))
		for _, e := range t {
			if isPrivateHitValue(e) {
				continue
			}
			out = append(out, filterPrivateValue(e))
		}
		return out
	default:
		return v
	}
}

func isPrivateHitValue(e any) bool {
	switch t := e.(type) {
	case map[string]any:
		for _, k := range []string{"id", "path", "url", "source"} {
			if s, ok := t[k].(string); ok && isPrivatePath(s) {
				return true
			}
		}
	case string:
		return isPrivatePath(t)
	}
	return false
}

// filterPrivateMCPText removes private material from a tool text payload:
// JSON payloads are filtered structurally; prose hit lists lose the private
// hit line plus its continuation snippet line (cloud search) or the whole
// proposal block (memory_proposals "=== ..." entries).
func filterPrivateMCPText(text string) string {
	trimmed := strings.TrimSpace(text)
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		var v any
		if err := json.Unmarshal([]byte(text), &v); err == nil {
			if b, mErr := json.MarshalIndent(filterPrivateValue(v), "", "  "); mErr == nil {
				return string(b)
			}
		}
	}
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	dropContinuation := false
	droppingProposal := false
	for _, line := range lines {
		if droppingProposal {
			if strings.HasPrefix(line, "===") {
				droppingProposal = false
			} else {
				continue
			}
		}
		if dropContinuation {
			dropContinuation = false
			if strings.HasPrefix(line, "   ") || strings.HasPrefix(line, "\t") {
				continue
			}
		}
		if containsPrivatePathRef(line) {
			if strings.HasPrefix(strings.TrimSpace(line), "===") {
				droppingProposal = true
				continue
			}
			if reNumberedHitLine.MatchString(line) {
				dropContinuation = true
			}
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}
