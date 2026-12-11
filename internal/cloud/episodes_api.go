package cloud

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/memtwig/memtwig/internal/episodic"
	"github.com/memtwig/memtwig/internal/lint"
)

// Episodic-memory panel REST endpoints: GET timeline/zoom and POST
// add/compress/forget on the tenant's single vault. Auth mirrors the rest of
// the panel API (authenticateTenant: cookie session or OAuth Bearer); writes
// require a writable tenant, run under the exclusive WithTenant lock (which
// invalidates the cached snapshot), sync the SQLite episode index and notify
// the worker pool via OnTenantMutated so new episode chunks get embedded.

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

// isEpisodeStoreError reports whether err looks like an internal I/O, lock,
// or corrupt-store failure (500) rather than a client validation error (400).
// Store errors are logged server-side with the full detail and surfaced to
// clients only as "store_error", never leaking absolute filesystem paths.
func isEpisodeStoreError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	if strings.Contains(msg, "timed out waiting for lock") ||
		strings.Contains(msg, "invalid JSONL record") ||
		strings.Contains(msg, "episodic: read ") {
		return true
	}
	var pe *os.PathError
	if errors.As(err, &pe) {
		return true
	}
	var le *os.LinkError
	if errors.As(err, &le) {
		return true
	}
	var se *os.SyscallError
	if errors.As(err, &se) {
		return true
	}
	return false
}

// writeEpisodeOpError maps an episodic operation error to 400 (validation,
// message is client-safe) or 500 store_error (I/O/lock/store, logged only).
// infra=true means WithTenant itself failed outside the operation closure.
func writeEpisodeOpError(w http.ResponseWriter, tenantID string, err error, infra bool) {
	if infra || isEpisodeStoreError(err) {
		log.Printf("[cloud-panel] episodes tenant=%s store error: %v", tenantID, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "store_error"})
		return
	}
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
}

// checkEpisodeQuota enforces the tenant storage quota before an episodic
// write, compacting git first (mirrors handleNotePut). quotaExceeded is set
// (and nil returned by the closure) when the write must be refused with 413.
func (s *CloudServer) checkEpisodeQuota(r *http.Request, tc *TenantContext, tenantID string, incoming int64) (quotaExceeded bool, err error) {
	if s.maxTenantBytes <= 0 {
		return false, nil
	}
	curBytes, bErr := TenantStorageBytes(tc.RootDir)
	if bErr != nil {
		return false, fmt.Errorf("measure tenant storage: %w", bErr)
	}
	if curBytes+incoming > s.maxTenantBytes {
		if ran, gcErr := compactTenantGit(r.Context(), tc.GitDir, tc.VaultDir); gcErr != nil {
			log.Printf("[cloud-panel] tenant=%s git gc: %v", tenantID, gcErr)
		} else if ran {
			if curBytes, bErr = TenantStorageBytes(tc.RootDir); bErr != nil {
				return false, fmt.Errorf("measure tenant storage: %w", bErr)
			}
		}
	}
	if curBytes+incoming > s.maxTenantBytes {
		return true, nil
	}
	return false, nil
}

// authenticateEpisodeWrite resolves the tenant for a write endpoint and
// enforces the panel write rules (cookie Origin check, read-only tenants).
// It writes the error response itself and returns ok=false when refused.
func (s *CloudServer) authenticateEpisodeWrite(w http.ResponseWriter, r *http.Request) (Tenant, bool) {
	t, readOnly, isCookieAuth, err := s.authenticateTenant(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return Tenant{}, false
	}
	if isCookieAuth && s.sessions != nil && !s.sessions.CheckOrigin(r) {
		writeJSONError(w, http.StatusForbidden, "origin_not_allowed")
		return Tenant{}, false
	}
	if readOnly {
		writeJSONError(w, http.StatusForbidden, "write_permission_required")
		return Tenant{}, false
	}
	return t, true
}

// notifyEpisodeMutated records storage usage and wakes the embed/curate
// workers after a successful episode write (outside the tenant lock).
func (s *CloudServer) notifyEpisodeMutated(r *http.Request, tenantID string, usedBytes int64) {
	if usedBytes > 0 {
		_ = s.store.UpdateTenantStorageBytes(r.Context(), tenantID, usedBytes, s.now().UTC())
	}
	if s.workers != nil {
		s.workers.OnTenantMutated(r.Context(), tenantID)
	}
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
func (s *CloudServer) handleEpisodes(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleEpisodesGet(w, r)
	case http.MethodPost:
		s.handleEpisodesAdd(w, r)
	default:
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
	}
}

func (s *CloudServer) handleEpisodesGet(w http.ResponseWriter, r *http.Request) {
	t, _, _, err := s.authenticateTenant(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	scopeName, err := episodic.NormalizeScope(r.URL.Query().Get("scope"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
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

	var payload map[string]any
	var opErr error
	err = s.tenants.WithTenantRead(r.Context(), t.ID, TenantOptions{ReadOnly: true}, func(tc *TenantContext) error {
		tlc, tlErr := episodic.Timeline(tc.VaultDir, scopeName, budget)
		if tlErr != nil {
			opErr = tlErr
			return tlErr
		}
		tl := tlc
		pendingCount, nextPending := episodePendingInfo(tc.VaultDir, scopeName)
		scopes, _ := episodic.ListScopes(tc.VaultDir)
		if scopes == nil {
			scopes = []string{}
		}
		payload = map[string]any{
			"scope":         tl.Scope,
			"scopes":        scopes,
			"total":         tl.Total,
			"budget":        tl.Budget,
			"spans":         sanitizeEpisodeSpans(tl.Spans),
			"pending_count": pendingCount,
			"next_pending":  nextPending,
		}
		return nil
	})
	if err != nil {
		writeEpisodeOpError(w, t.ID, err, opErr == nil)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, payload)
}

func (s *CloudServer) handleEpisodesAdd(w http.ResponseWriter, r *http.Request) {
	t, ok := s.authenticateEpisodeWrite(w, r)
	if !ok {
		return
	}
	var req struct {
		Scope string `json:"scope"`
		Date  string `json:"date"`
		Text  string `json:"text"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_json"})
		return
	}
	scopeName, err := episodic.NormalizeScope(req.Scope)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	var payload map[string]any
	var usedBytes int64
	var opErr error
	var quotaExceeded bool
	err = s.tenants.WithTenant(r.Context(), t.ID, TenantOptions{ReadOnly: false}, func(tc *TenantContext) error {
		qExceeded, qErr := s.checkEpisodeQuota(r, tc, t.ID, int64(len(req.Text)))
		if qErr != nil {
			opErr = qErr
			return qErr
		}
		if qExceeded {
			quotaExceeded = true
			return nil
		}
		added, err := episodic.Add(tc.VaultDir, scopeName, req.Date, req.Text)
		if err != nil {
			opErr = err
			return err
		}
		if sErr := tc.Store.SyncVaultEpisodes(r.Context(), DefaultVaultName, tc.VaultDir, tc.Cfg); sErr != nil {
			log.Printf("[cloud-panel] episodes sync tenant=%s: %v", t.ID, sErr)
		}
		if sz, bErr := TenantStorageBytes(tc.RootDir); bErr == nil {
			usedBytes = sz
		}
		pending := pendingCompressionBlock(added)
		payload = map[string]any{
			"scope":               scopeName,
			"episode":             added.Episode,
			"total":               added.Total,
			"pending":             pending,
			"pending_compression": pending,
			"next_pending":        added.NextPending,
		}
		return nil
	})
	if quotaExceeded {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "quota_exceeded")
		return
	}
	if err != nil {
		writeEpisodeOpError(w, t.ID, err, opErr == nil)
		return
	}
	s.notifyEpisodeMutated(r, t.ID, usedBytes)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, payload)
}

func (s *CloudServer) handleEpisodesZoom(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	t, _, _, err := s.authenticateTenant(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	scopeName, err := episodic.NormalizeScope(r.URL.Query().Get("scope"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	start, ok1 := parseEpisodeQueryInt(r, "start")
	end, ok2 := parseEpisodeQueryInt(r, "end")
	if !ok1 || !ok2 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "start and end are required"})
		return
	}

	var payload map[string]any
	var opErr error
	err = s.tenants.WithTenantRead(r.Context(), t.ID, TenantOptions{ReadOnly: true}, func(tc *TenantContext) error {
		spans, zErr := episodic.Zoom(tc.VaultDir, scopeName, start, end)
		if zErr != nil {
			opErr = zErr
			return zErr
		}
		payload = map[string]any{
			"scope": scopeName,
			"start": start,
			"end":   end,
			"spans": sanitizeEpisodeSpans(spans),
		}
		return nil
	})
	if err != nil {
		writeEpisodeOpError(w, t.ID, err, opErr == nil)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, payload)
}

func (s *CloudServer) handleEpisodesCompress(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	t, ok := s.authenticateEpisodeWrite(w, r)
	if !ok {
		return
	}
	var req struct {
		Scope   string `json:"scope"`
		Start   *int   `json:"start"`
		End     *int   `json:"end"`
		Summary string `json:"summary"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_json"})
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

	var payload map[string]any
	var usedBytes int64
	var opErr error
	var quotaExceeded bool
	err = s.tenants.WithTenant(r.Context(), t.ID, TenantOptions{ReadOnly: false}, func(tc *TenantContext) error {
		qExceeded, qErr := s.checkEpisodeQuota(r, tc, t.ID, int64(len(req.Summary)))
		if qErr != nil {
			opErr = qErr
			return qErr
		}
		if qExceeded {
			quotaExceeded = true
			return nil
		}
		comp, err := episodic.Compress(tc.VaultDir, scopeName, *req.Start, *req.End, req.Summary)
		if err != nil {
			opErr = err
			return err
		}
		if sErr := tc.Store.SyncVaultEpisodes(r.Context(), DefaultVaultName, tc.VaultDir, tc.Cfg); sErr != nil {
			log.Printf("[cloud-panel] episodes sync tenant=%s: %v", t.ID, sErr)
		}
		if sz, bErr := TenantStorageBytes(tc.RootDir); bErr == nil {
			usedBytes = sz
		}
		payload = map[string]any{
			"scope":               scopeName,
			"node":                comp.Node,
			"next_pending":        comp.NextPending,
			"pending_compression": comp.NextPending,
		}
		return nil
	})
	if quotaExceeded {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "quota_exceeded")
		return
	}
	if err != nil {
		writeEpisodeOpError(w, t.ID, err, opErr == nil)
		return
	}
	s.notifyEpisodeMutated(r, t.ID, usedBytes)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, payload)
}

func (s *CloudServer) handleEpisodesForget(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	t, ok := s.authenticateEpisodeWrite(w, r)
	if !ok {
		return
	}
	var req struct {
		Scope string `json:"scope"`
		Start *int   `json:"start"`
		End   *int   `json:"end"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_json"})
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

	var payload map[string]any
	var usedBytes int64
	var opErr error
	err = s.tenants.WithTenant(r.Context(), t.ID, TenantOptions{ReadOnly: false}, func(tc *TenantContext) error {
		forgot, err := episodic.Forget(tc.VaultDir, scopeName, *req.Start, *req.End)
		if err != nil {
			opErr = err
			return err
		}
		if sErr := tc.Store.SyncVaultEpisodes(r.Context(), DefaultVaultName, tc.VaultDir, tc.Cfg); sErr != nil {
			log.Printf("[cloud-panel] episodes sync tenant=%s: %v", t.ID, sErr)
		}
		if sz, bErr := TenantStorageBytes(tc.RootDir); bErr == nil {
			usedBytes = sz
		}
		payload = map[string]any{
			"scope":        forgot.Scope,
			"start":        forgot.Start,
			"end":          forgot.End,
			"invalidated":  forgot.Invalidated,
			"next_pending": forgot.NextPending,
		}
		return nil
	})
	if err != nil {
		writeEpisodeOpError(w, t.ID, err, opErr == nil)
		return
	}
	s.notifyEpisodeMutated(r, t.ID, usedBytes)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, payload)
}
