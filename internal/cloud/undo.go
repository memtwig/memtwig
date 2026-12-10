package cloud

// undo.go implements 1-click Studio undo:
//
//   - GET  /api/v1/history            recent reversible Memtwig commits in the tenant repo
//   - POST /api/v1/undo/{sha}         git revert of an allowlisted commit (409 on conflict)
//   - POST /api/v1/undo/{hash}?note=  removes a remembered bullet by content hash, matching the
//     undo URL returned by Cloud remember (/n/<note>?undo=<hash12>)
//
// Only commits whose subject starts with an allowlisted prefix can be reverted: user edits,
// snapshots, raw imports and arbitrary commits are rejected.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var reversibleCommitPrefixes = []string{"curator:", "remember:", "import-distill:", "bootstrap:"}

var (
	reUndoSHA         = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
	reUndoHash        = regexp.MustCompile(`^[0-9a-f]{12,64}$`)
	reRevertsCommit   = regexp.MustCompile(`This reverts commit ([0-9a-f]{40})`)
	reRememberBullet  = regexp.MustCompile(`^- \[\d{4}-\d{2}-\d{2} · [^\]]*\] ?(.*)$`)
	errUndoNotAllowed = errors.New("commit is not a reversible memtwig commit")
	errUndoNotFound   = errors.New("commit not found in tenant history")
	errUndoReverted   = errors.New("commit already reverted")
)

func reversibleKind(subject string) string {
	for _, p := range reversibleCommitPrefixes {
		if strings.HasPrefix(subject, p) {
			return strings.TrimSuffix(p, ":")
		}
	}
	return ""
}

// HistoryEntry is one reversible commit shown in the Studio activity view.
type HistoryEntry struct {
	SHA      string    `json:"sha"`
	Short    string    `json:"short"`
	Kind     string    `json:"kind"`
	Subject  string    `json:"subject"`
	Date     time.Time `json:"date"`
	Reverted bool      `json:"reverted"`
}

// tenantHistory lists up to limit reversible commits (newest first) and marks reverted ones.
func tenantHistory(ctx context.Context, gitDir, vaultDir string, limit int) ([]HistoryEntry, error) {
	out, err := runGit(ctx, gitDir, vaultDir, "log", "-n", "400", "--no-merges", "--format=%H%x1f%s%x1f%cI%x1f%b%x1e")
	if err != nil {
		if strings.Contains(err.Error(), "does not have any commits yet") {
			return []HistoryEntry{}, nil
		}
		return nil, err
	}
	reverted := map[string]bool{}
	type rec struct{ sha, subject, date string }
	var recs []rec
	for _, chunk := range strings.Split(out, "\x1e") {
		parts := strings.SplitN(strings.TrimLeft(chunk, "\n"), "\x1f", 4)
		if len(parts) < 3 {
			continue
		}
		if len(parts) == 4 && strings.HasPrefix(parts[1], "Revert ") {
			for _, m := range reRevertsCommit.FindAllStringSubmatch(parts[3], -1) {
				reverted[m[1]] = true
			}
		}
		recs = append(recs, rec{sha: parts[0], subject: parts[1], date: parts[2]})
	}
	entries := []HistoryEntry{}
	for _, r := range recs {
		kind := reversibleKind(r.subject)
		if kind == "" {
			continue
		}
		ts, _ := time.Parse(time.RFC3339, strings.TrimSpace(r.date))
		entries = append(entries, HistoryEntry{
			SHA: r.sha, Short: r.sha[:minInt(12, len(r.sha))], Kind: kind,
			Subject: oneLine(r.subject, 200), Date: ts.UTC(), Reverted: reverted[r.sha],
		})
		if len(entries) >= limit {
			break
		}
	}
	return entries, nil
}

// handleHistory serves GET /api/v1/history?limit=N.
func (s *CloudServer) handleHistory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	t, _, _, err := s.authenticateTenant(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	limit := 30
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 && v <= 100 {
		limit = v
	}
	var entries []HistoryEntry
	err = s.tenants.WithTenantRead(r.Context(), t.ID, TenantOptions{}, func(tc *TenantContext) error {
		var hErr error
		entries, hErr = tenantHistory(r.Context(), tc.GitDir, tc.VaultDir, limit)
		return hErr
	})
	if err != nil {
		log.Printf("[cloud-undo] history tenant=%s: %v", t.ID, err)
		writeJSONError(w, http.StatusInternalServerError, "history_failed")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"commits": entries})
}

// handleUndo serves POST /api/v1/undo/{sha} and POST /api/v1/undo/{hash}?note=<path>.
func (s *CloudServer) handleUndo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	t, ok := s.authorizeTenantWrite(w, r)
	if !ok {
		return
	}
	id := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/api/v1/undo/")))
	if !s.rl.Allow("undo:"+t.ID, 30, time.Hour) {
		writeJSONError(w, http.StatusTooManyRequests, "rate_limited")
		return
	}

	if note := strings.TrimSpace(r.URL.Query().Get("note")); note != "" {
		if !reUndoHash.MatchString(id) {
			writeJSONError(w, http.StatusBadRequest, "invalid_hash")
			return
		}
		s.undoRemember(w, r, t, note, id)
		return
	}
	if !reUndoSHA.MatchString(id) {
		writeJSONError(w, http.StatusBadRequest, "invalid_sha")
		return
	}

	var revertSHA, fullSHA, subject string
	var storage int64
	err := s.tenants.WithTenant(r.Context(), t.ID, TenantOptions{}, func(tc *TenantContext) error {
		var err error
		fullSHA, subject, revertSHA, err = revertTenantCommit(r.Context(), tc, id)
		if err != nil {
			return err
		}
		if _, err := tc.Store.EnsureFresh(r.Context(), tc.Cfg); err != nil {
			return fmt.Errorf("refresh index after undo: %w", err)
		}
		if sz, szErr := TenantStorageBytes(tc.RootDir); szErr == nil {
			storage = sz
		}
		return nil
	})
	switch {
	case errors.Is(err, errUndoNotFound):
		writeJSONError(w, http.StatusNotFound, "commit_not_found")
		return
	case errors.Is(err, errUndoNotAllowed):
		writeJSONError(w, http.StatusForbidden, "commit_not_reversible")
		return
	case errors.Is(err, errUndoReverted):
		writeJSONError(w, http.StatusConflict, "already_reverted")
		return
	case errors.Is(err, ErrRevertConflict):
		writeJSONError(w, http.StatusConflict, "revert_conflict")
		return
	case err != nil:
		log.Printf("[cloud-undo] tenant=%s sha=%s: %v", t.ID, id, err)
		writeJSONError(w, http.StatusInternalServerError, "undo_failed")
		return
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(subject)), "curator:") {
		if runs, rErr := s.store.ListCuratorRuns(r.Context(), t.ID, 50); rErr == nil {
			for _, run := range runs {
				if run.CommitSHA == fullSHA && run.RevertedBySHA == "" {
					_ = s.store.MarkCuratorRunReverted(r.Context(), t.ID, run.ID, revertSHA)
					break
				}
			}
		}
	}
	s.afterUndo(r.Context(), t.ID, storage)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"status":        "reverted",
		"reverted":      fullSHA,
		"subject":       subject,
		"revert_commit": revertSHA,
	})
}

func (s *CloudServer) afterUndo(ctx context.Context, tenantID string, storage int64) {
	if storage > 0 {
		_ = s.store.UpdateTenantStorageBytes(ctx, tenantID, storage, s.now().UTC())
	}
	if s.workers != nil {
		s.workers.OnTenantMutated(ctx, tenantID)
	}
}

// revertTenantCommit validates and reverts one allowlisted commit inside the tenant lock.
func revertTenantCommit(ctx context.Context, tc *TenantContext, id string) (fullSHA, subject, revertSHA string, err error) {
	if _, statErr := os.Stat(filepath.Join(tc.GitDir, "REVERT_HEAD")); statErr == nil {
		_ = clearStaleGitLocks(tc.GitDir)
		_, _ = runGit(ctx, tc.GitDir, tc.VaultDir, "revert", "--quit")
	}
	out, gErr := runGit(ctx, tc.GitDir, tc.VaultDir, "rev-parse", "--verify", "--quiet", id+"^{commit}")
	fullSHA = strings.TrimSpace(out)
	if gErr != nil || len(fullSHA) != 40 {
		return "", "", "", errUndoNotFound
	}
	// Must be reachable from HEAD (the tenant's own history), not a dangling object.
	if _, aErr := runGit(ctx, tc.GitDir, tc.VaultDir, "merge-base", "--is-ancestor", fullSHA, "HEAD"); aErr != nil {
		return "", "", "", errUndoNotFound
	}
	parents, _ := runGit(ctx, tc.GitDir, tc.VaultDir, "rev-list", "--parents", "-n", "1", fullSHA)
	if n := len(strings.Fields(parents)); n < 1 || n > 2 {
		return fullSHA, "", "", errUndoNotAllowed // merge commits are never reverted
	}
	subj, _ := runGit(ctx, tc.GitDir, tc.VaultDir, "log", "-n", "1", "--format=%s", fullSHA)
	subject = strings.TrimSpace(subj)
	if reversibleKind(subject) == "" {
		return fullSHA, subject, "", errUndoNotAllowed
	}
	hist, _ := tenantHistory(ctx, tc.GitDir, tc.VaultDir, 400)
	for _, h := range hist {
		if h.SHA == fullSHA && h.Reverted {
			return fullSHA, subject, "", errUndoReverted
		}
	}

	if _, err := gitCommitAll(ctx, tc.GitDir, tc.VaultDir, "user: snapshot before undo"); err != nil {
		return fullSHA, subject, "", fmt.Errorf("snapshot before undo: %w", err)
	}
	if _, rErr := runGit(ctx, tc.GitDir, tc.VaultDir, "revert", "--no-edit", "--no-gpg-sign", fullSHA); rErr != nil {
		if _, aErr := runGit(ctx, tc.GitDir, tc.VaultDir, "revert", "--abort"); aErr != nil {
			_, _ = runGit(ctx, tc.GitDir, tc.VaultDir, "revert", "--quit")
		}
		return fullSHA, subject, "", fmt.Errorf("%w: %s: %v", ErrRevertConflict, fullSHA, rErr)
	}
	head, hErr := runGit(ctx, tc.GitDir, tc.VaultDir, "rev-parse", "HEAD")
	if hErr != nil {
		return fullSHA, subject, "", hErr
	}
	return fullSHA, subject, strings.TrimSpace(head), nil
}

// rememberContentHash mirrors the Cloud remember content hash (whitespace-normalized SHA-256).
func rememberContentHash(s string) string {
	sum := sha256.Sum256([]byte(strings.Join(strings.Fields(s), " ")))
	return hex.EncodeToString(sum[:])
}

// removeRememberedBullet drops the dated bullet (and its indented continuation lines) whose
// content hash starts with hashPrefix. Returns the new content and whether it changed.
func removeRememberedBullet(raw, hashPrefix string) (string, bool) {
	lines := strings.Split(raw, "\n")
	for i := 0; i < len(lines); i++ {
		m := reRememberBullet.FindStringSubmatch(strings.TrimRight(lines[i], "\r"))
		if len(m) != 2 {
			continue
		}
		body := []string{m[1]}
		j := i + 1
		for ; j < len(lines) && strings.HasPrefix(lines[j], "  ") && strings.TrimSpace(lines[j]) != ""; j++ {
			body = append(body, strings.TrimSpace(lines[j]))
		}
		if strings.HasPrefix(rememberContentHash(strings.Join(body, "\n")), hashPrefix) {
			out := append(append([]string{}, lines[:i]...), lines[j:]...)
			return strings.Join(out, "\n"), true
		}
	}
	return raw, false
}

func (s *CloudServer) undoRemember(w http.ResponseWriter, r *http.Request, t Tenant, note, hash string) {
	var commit string
	var storage int64
	var rel string
	err := s.tenants.WithTenant(r.Context(), t.ID, TenantOptions{}, func(tc *TenantContext) error {
		var abs string
		var vErr error
		rel, abs, vErr = validateCloudNotePath(tc.VaultDir, note)
		if vErr != nil || strings.HasPrefix(rel, "imported/") {
			return errUndoNotAllowed
		}
		raw, rErr := readRegularFileIfExists(abs)
		if rErr != nil {
			return rErr
		}
		updated, changed := removeRememberedBullet(string(raw), hash)
		if !changed {
			return errUndoNotFound
		}
		// Snapshot pending edits first so the undo commit holds only this removal.
		if _, err := gitCommitAll(r.Context(), tc.GitDir, tc.VaultDir, "user: snapshot before undo"); err != nil {
			return fmt.Errorf("snapshot before undo: %w", err)
		}
		if err := os.WriteFile(abs, []byte(updated), 0o644); err != nil {
			return err
		}
		if _, err := tc.Store.EnsureFresh(r.Context(), tc.Cfg); err != nil {
			return fmt.Errorf("refresh index after undo: %w", err)
		}
		sha, err := gitCommitAll(r.Context(), tc.GitDir, tc.VaultDir, fmt.Sprintf("undo: remember %s in %s", hash[:12], rel))
		if err != nil {
			return err
		}
		commit = sha
		if sz, szErr := TenantStorageBytes(tc.RootDir); szErr == nil {
			storage = sz
		}
		return nil
	})
	switch {
	case errors.Is(err, errUndoNotAllowed):
		writeJSONError(w, http.StatusBadRequest, "invalid_note")
		return
	case errors.Is(err, errUndoNotFound):
		writeJSONError(w, http.StatusNotFound, "memory_not_found")
		return
	case err != nil:
		log.Printf("[cloud-undo] remember tenant=%s note=%s: %v", t.ID, note, err)
		writeJSONError(w, http.StatusInternalServerError, "undo_failed")
		return
	}
	s.afterUndo(r.Context(), t.ID, storage)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"status": "removed", "note": rel, "commit": commit})
}
