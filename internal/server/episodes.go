package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/memtwig/memtwig/internal/audit"
	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/episodic"
	"github.com/memtwig/memtwig/internal/lint"
	"github.com/memtwig/memtwig/internal/scope"
)

// Episodic-memory REST endpoints for Studio: the canonical store is the
// append-only JSONL log under <vault>/.episodes (internal/episodic); writes
// best-effort refresh the rebuildable SQLite index via SyncVaultEpisodes.
// RBAC is vault-level (the principal's vault allowlist) plus the route role
// enforced by Handler's withAuth wrappers (reader for reads, writer for writes).

type episodeVaultResolution struct {
	av      scope.ActiveVault
	root    string
	allowed []string
}

// episodePathAllowedServer reports whether av may touch episodic logs of
// scopeName (full access, or PathGlobs covering .episodes/<scope>.jsonl).
func episodePathAllowedServer(av scope.ActiveVault, scopeName string) bool {
	rel, err := episodic.RelPath(scopeName)
	if err != nil {
		return false
	}
	return av.FullAccess || av.AllowsPath(rel)
}

// resolveEpisodeVault picks the episode vault for a principal on scopeName:
// a named vault must be in the principal's allowed set AND allowed to touch
// .episodes/<scope>.jsonl, otherwise the primary episode-allowed vault wins
// (first full-access vault, else the first episode-allowed one). Vaults
// without .episodes/ access never win automatic scoring and are refused
// when named explicitly.
func (s *Server) resolveEpisodeVault(p principal, vaultName, scopeName string) (episodeVaultResolution, int, string) {
	all := s.activeVaultsFor(p, "")
	candidates := make([]scope.ActiveVault, 0, len(all))
	for _, av := range all {
		if episodePathAllowedServer(av, scopeName) {
			candidates = append(candidates, av)
		}
	}
	names := make([]string, 0, len(candidates))
	for _, av := range candidates {
		names = append(names, av.Name)
	}
	if vaultName != "" {
		for _, av := range candidates {
			if av.Name == vaultName {
				return episodeVaultResolution{av: av, root: config.ExpandHome(av.Config.Path), allowed: names}, 0, ""
			}
		}
		for _, av := range all {
			if av.Name == vaultName {
				return episodeVaultResolution{}, http.StatusForbidden, "vault not allowed to access .episodes/"
			}
		}
		return episodeVaultResolution{}, http.StatusForbidden, "vault not allowed"
	}
	if len(candidates) == 0 {
		return episodeVaultResolution{}, http.StatusForbidden, "no vault in scope is allowed to access .episodes/"
	}
	pick := candidates[0]
	for _, av := range candidates {
		if av.FullAccess {
			pick = av
			break
		}
	}
	return episodeVaultResolution{av: pick, root: config.ExpandHome(pick.Config.Path), allowed: names}, 0, ""
}

func episodeWriteGuard(av scope.ActiveVault) (int, string) {
	if av.Config.DefaultWrite != "direct" {
		return http.StatusConflict, "vault requires direct writes for episodes"
	}
	return 0, ""
}

func (s *Server) syncEpisodesBestEffort(r *http.Request, vaultName, root string) {
	if s.Store == nil {
		return
	}
	_ = s.Store.SyncVaultEpisodes(r.Context(), vaultName, root, s.Cfg)
}

func sanitizeEpisodeSpans(spans []episodic.Span) []episodic.Span {
	out := make([]episodic.Span, len(spans))
	for i, sp := range spans {
		sp.Text = lint.StripInvisibleUnicode(sp.Text)
		sp.Summary = lint.StripInvisibleUnicode(sp.Summary)
		out[i] = sp
	}
	return out
}

func episodePendingInfo(root, scopeName string) (int, *episodic.PendingBlock) {
	st, err := episodic.LoadState(root, scopeName)
	if err != nil {
		return 0, nil
	}
	return len(episodic.PendingNodes(st)), episodic.NextReadyPending(st)
}

func pendingCompressionBlock(res episodic.AddResult) *episodic.PendingBlock {
	if res.Pending != nil && res.Pending.Ready {
		return res.Pending
	}
	return res.NextPending
}

func parseEpisodeQueryInt(r *http.Request, key string) (int, bool) {
	raw := strings.TrimSpace(r.URL.Query().Get(key))
	if raw == "" {
		return 0, false
	}
	n, err := strconv.Atoi(raw)
	return n, err == nil
}

// handleEpisodes serves GET (timeline) and POST (add) /api/v1/episodes.
// Registered at reader role; POST additionally requires writer inside.
func (s *Server) handleEpisodes(w http.ResponseWriter, r *http.Request, p principal) {
	switch r.Method {
	case http.MethodGet:
		s.handleEpisodesGet(w, r, p)
	case http.MethodPost:
		if !p.allowsRole("writer") {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden: requires role writer"})
			return
		}
		s.handleEpisodesAdd(w, r, p)
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "GET or POST required"})
	}
}

func (s *Server) handleEpisodesGet(w http.ResponseWriter, r *http.Request, p principal) {
	scopeName, err := episodic.NormalizeScope(r.URL.Query().Get("scope"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	res, status, errMsg := s.resolveEpisodeVault(p, strings.TrimSpace(r.URL.Query().Get("vault")), scopeName)
	if errMsg != "" {
		writeJSON(w, status, map[string]string{"error": errMsg})
		return
	}
	budget := episodic.DefaultBudget
	if raw := strings.TrimSpace(r.URL.Query().Get("budget")); raw != "" {
		n, convErr := strconv.Atoi(raw)
		if convErr != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid budget"})
			return
		}
		budget = n
	}
	if budget > episodic.MaxBudget {
		budget = episodic.MaxBudget
	}
	tl, err := episodic.Timeline(res.root, scopeName, budget)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	pendingCount, nextPending := episodePendingInfo(res.root, scopeName)
	scopes, _ := episodic.ListScopes(res.root)
	if scopes == nil {
		scopes = []string{}
	}
	filteredScopes := scopes[:0]
	for _, sc := range scopes {
		if episodePathAllowedServer(res.av, sc) {
			filteredScopes = append(filteredScopes, sc)
		}
	}
	scopes = filteredScopes
	writeJSON(w, http.StatusOK, map[string]any{
		"vault":         res.av.Name,
		"vaults":        res.allowed,
		"scope":         tl.Scope,
		"scopes":        scopes,
		"total":         tl.Total,
		"budget":        tl.Budget,
		"spans":         sanitizeEpisodeSpans(tl.Spans),
		"pending_count": pendingCount,
		"next_pending":  nextPending,
	})
}

func (s *Server) handleEpisodesAdd(w http.ResponseWriter, r *http.Request, p principal) {
	var req struct {
		Vault string `json:"vault"`
		Scope string `json:"scope"`
		Date  string `json:"date"`
		Text  string `json:"text"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	scopeName, err := episodic.NormalizeScope(req.Scope)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	res, status, errMsg := s.resolveEpisodeVault(p, strings.TrimSpace(req.Vault), scopeName)
	if errMsg != "" {
		writeJSON(w, status, map[string]string{"error": errMsg})
		return
	}
	if status, errMsg := episodeWriteGuard(res.av); errMsg != "" {
		writeJSON(w, status, map[string]string{"error": errMsg})
		return
	}
	if findings := s.scanWriteSecrets(req.Text); len(findings) > 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": lint.SecretRejectionMessage(findings), "secret_kinds": lint.SecretFindingKinds(findings)})
		return
	}
	added, err := episodic.Add(res.root, scopeName, req.Date, req.Text)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.syncEpisodesBestEffort(r, res.av.Name, res.root)
	_ = s.Audit.Log(audit.Event{Actor: p.Name, Role: p.Role, Action: "episode_add", Vault: res.av.Name, Outcome: "ok", Detail: "scope=" + scopeName})
	pending := pendingCompressionBlock(added)
	writeJSON(w, http.StatusCreated, map[string]any{
		"vault":               res.av.Name,
		"scope":               scopeName,
		"episode":             added.Episode,
		"total":               added.Total,
		"pending":             pending,
		"pending_compression": pending,
		"next_pending":        added.NextPending,
	})
}

func (s *Server) handleEpisodesZoom(w http.ResponseWriter, r *http.Request, p principal) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "GET required"})
		return
	}
	scopeName, err := episodic.NormalizeScope(r.URL.Query().Get("scope"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	res, status, errMsg := s.resolveEpisodeVault(p, strings.TrimSpace(r.URL.Query().Get("vault")), scopeName)
	if errMsg != "" {
		writeJSON(w, status, map[string]string{"error": errMsg})
		return
	}
	start, ok1 := parseEpisodeQueryInt(r, "start")
	end, ok2 := parseEpisodeQueryInt(r, "end")
	if !ok1 || !ok2 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "start and end are required"})
		return
	}
	spans, err := episodic.Zoom(res.root, scopeName, start, end)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"vault": res.av.Name,
		"scope": scopeName,
		"start": start,
		"end":   end,
		"spans": sanitizeEpisodeSpans(spans),
	})
}

func (s *Server) handleEpisodesCompress(w http.ResponseWriter, r *http.Request, p principal) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST required"})
		return
	}
	var req struct {
		Vault   string `json:"vault"`
		Scope   string `json:"scope"`
		Start   *int   `json:"start"`
		End     *int   `json:"end"`
		Summary string `json:"summary"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if req.Start == nil || req.End == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "start and end are required"})
		return
	}
	scopeName, err := episodic.NormalizeScope(req.Scope)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	res, status, errMsg := s.resolveEpisodeVault(p, strings.TrimSpace(req.Vault), scopeName)
	if errMsg != "" {
		writeJSON(w, status, map[string]string{"error": errMsg})
		return
	}
	if status, errMsg := episodeWriteGuard(res.av); errMsg != "" {
		writeJSON(w, status, map[string]string{"error": errMsg})
		return
	}
	if findings := s.scanWriteSecrets(req.Summary); len(findings) > 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": lint.SecretRejectionMessage(findings), "secret_kinds": lint.SecretFindingKinds(findings)})
		return
	}
	comp, err := episodic.Compress(res.root, scopeName, *req.Start, *req.End, req.Summary)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.syncEpisodesBestEffort(r, res.av.Name, res.root)
	_ = s.Audit.Log(audit.Event{Actor: p.Name, Role: p.Role, Action: "episode_compress", Vault: res.av.Name, Outcome: "ok", Detail: "scope=" + scopeName})
	writeJSON(w, http.StatusOK, map[string]any{
		"vault":               res.av.Name,
		"scope":               scopeName,
		"node":                comp.Node,
		"next_pending":        comp.NextPending,
		"pending_compression": comp.NextPending,
	})
}

func (s *Server) handleEpisodesForget(w http.ResponseWriter, r *http.Request, p principal) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST required"})
		return
	}
	var req struct {
		Vault string `json:"vault"`
		Scope string `json:"scope"`
		Start *int   `json:"start"`
		End   *int   `json:"end"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if req.Start == nil || req.End == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "start and end are required"})
		return
	}
	scopeName, err := episodic.NormalizeScope(req.Scope)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	res, status, errMsg := s.resolveEpisodeVault(p, strings.TrimSpace(req.Vault), scopeName)
	if errMsg != "" {
		writeJSON(w, status, map[string]string{"error": errMsg})
		return
	}
	if status, errMsg := episodeWriteGuard(res.av); errMsg != "" {
		writeJSON(w, status, map[string]string{"error": errMsg})
		return
	}
	forgot, err := episodic.Forget(res.root, scopeName, *req.Start, *req.End)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.syncEpisodesBestEffort(r, res.av.Name, res.root)
	_ = s.Audit.Log(audit.Event{Actor: p.Name, Role: p.Role, Action: "episode_forget", Vault: res.av.Name, Outcome: "ok", Detail: "scope=" + scopeName})
	writeJSON(w, http.StatusOK, map[string]any{
		"vault":        res.av.Name,
		"scope":        forgot.Scope,
		"start":        forgot.Start,
		"end":          forgot.End,
		"invalidated":  forgot.Invalidated,
		"next_pending": forgot.NextPending,
	})
}
