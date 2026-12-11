package cloud

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/episodic"
)

func mustEpisodeSession(t *testing.T, srv *CloudServer, store *MemStore, sess *SessionManager, email string) (Tenant, *http.Cookie) {
	t.Helper()
	ctx := context.Background()
	u, tenant, err := store.CreateUserWithTenant(ctx, email, "Ep", 40, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	sessRec := httptest.NewRecorder()
	if _, _, err := sess.CreateSession(ctx, sessRec, u.ID, tenant.ID); err != nil {
		t.Fatal(err)
	}
	return tenant, sessRec.Result().Cookies()[0]
}

// P0-4: tenant quota applies to episode add/compress (413 quota_exceeded).
func TestCloudEpisodesQuotaEnforced(t *testing.T) {
	ctx := context.Background()
	origin := "https://staging.memtwig.com"
	srv, store, sess, tm, _ := newPanelTestServer(t, 1024, config.EmbeddingsConfig{Provider: "none"}, false, nil)
	tenant, cookie := mustEpisodeSession(t, srv, store, sess, "epquota@example.com")

	// Seed two episodes directly (under the tenant lock) so compress has a target.
	vaultDir := ""
	err := tm.WithTenant(ctx, tenant.ID, TenantOptions{}, func(tc *TenantContext) error {
		vaultDir = tc.VaultDir
		for _, txt := range []string{"seeded episode one for quota", "seeded episode two for quota"} {
			if _, err := episodic.Add(tc.VaultDir, "default", "2026-12-01", txt); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = vaultDir

	rec := episodesPanelDo(t, srv, http.MethodPost, "/api/v1/episodes", `{"text":"over quota episode text here"}`, cookie, origin)
	if rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), "quota_exceeded") {
		t.Fatalf("add over quota: got %d %s, want 413 quota_exceeded", rec.Code, rec.Body.String())
	}
	rec = episodesPanelDo(t, srv, http.MethodPost, "/api/v1/episodes/compress", `{"start":0,"end":2,"summary":"over quota summary text"}`, cookie, origin)
	if rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), "quota_exceeded") {
		t.Fatalf("compress over quota: got %d %s, want 413 quota_exceeded", rec.Code, rec.Body.String())
	}
}

// P0-4 + P2-13 + P1-10: MaxBytesReader on POSTs, budget cap, and the
// 400-validation vs 500-store_error split (no absolute paths leaked).
func TestCloudEpisodesMaxBytesBudgetAndStoreError(t *testing.T) {
	ctx := context.Background()
	origin := "https://staging.memtwig.com"
	srv, store, sess, tm, _ := newPanelTestServer(t, 10*1024*1024, config.EmbeddingsConfig{Provider: "none"}, false, nil)
	tenant, cookie := mustEpisodeSession(t, srv, store, sess, "epmax@example.com")

	// Padded body past 16 KiB is rejected at decode; nothing is stored.
	padded := `{"text":"padded episode must not land","pad":"` + strings.Repeat("x", 20*1024) + `"}`
	rec := episodesPanelDo(t, srv, http.MethodPost, "/api/v1/episodes", padded, cookie, origin)
	if rec.Code == http.StatusCreated {
		t.Fatalf("padded oversized add must not succeed: %d %s", rec.Code, rec.Body.String())
	}
	rec = episodesPanelDo(t, srv, http.MethodGet, "/api/v1/episodes", "", cookie, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("timeline: %d %s", rec.Code, rec.Body.String())
	}
	if m := episodesPanelJSON(t, rec); m["total"] != float64(0) {
		t.Fatalf("padded body stored an episode: %+v", m)
	}

	// One real episode for the checks below.
	rec = episodesPanelDo(t, srv, http.MethodPost, "/api/v1/episodes", `{"date":"2026-12-01","text":"real episode for error split"}`, cookie, origin)
	if rec.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", rec.Code, rec.Body.String())
	}

	// Budget cap.
	rec = episodesPanelDo(t, srv, http.MethodGet, "/api/v1/episodes?budget=99999", "", cookie, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("budget timeline: %d %s", rec.Code, rec.Body.String())
	}
	if m := episodesPanelJSON(t, rec); m["budget"] != float64(episodic.MaxBudget) {
		t.Fatalf("budget=%v want %d", m["budget"], episodic.MaxBudget)
	}

	// Validation errors stay 400 with a client-safe message.
	rec = episodesPanelDo(t, srv, http.MethodGet, "/api/v1/episodes/zoom?start=0&end=99", "", cookie, "")
	if rec.Code != http.StatusBadRequest || strings.Contains(rec.Body.String(), "store_error") {
		t.Fatalf("zoom beyond total: got %d %s, want 400 validation", rec.Code, rec.Body.String())
	}

	// Corrupt the canonical log: store failures become 500 store_error and
	// never leak the tenant's absolute path.
	var vaultDir, rootDir string
	err := tm.WithTenant(ctx, tenant.ID, TenantOptions{}, func(tc *TenantContext) error {
		vaultDir, rootDir = tc.VaultDir, tc.RootDir
		return os.WriteFile(filepath.Join(tc.VaultDir, ".episodes", "default.jsonl"), []byte("{not json at all\n"), 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	rec = episodesPanelDo(t, srv, http.MethodGet, "/api/v1/episodes", "", cookie, "")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("corrupt log timeline: got %d %s, want 500", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "store_error") {
		t.Fatalf("corrupt log timeline body=%s want store_error", body)
	}
	for _, leak := range []string{vaultDir, rootDir, ".episodes/default.jsonl\"}"} {
		// The filename itself is fine in logs but must not matter here: we
		// assert the absolute dirs never appear.
		if leak == ".episodes/default.jsonl\"}" {
			continue
		}
		if strings.Contains(body, leak) {
			t.Fatalf("500 response leaked absolute path %q: %s", leak, body)
		}
	}
}

// P0-4: ExportZIP includes regular .episodes/<scope>.jsonl logs (skipping
// .lock, symlinks, and invalid scope files) alongside markdown notes.
func TestExportZIPIncludesEpisodeLogs(t *testing.T) {
	ctx := context.Background()
	srv, store, sess, tm, _ := newPanelTestServer(t, 10*1024*1024, config.EmbeddingsConfig{Provider: "none"}, false, nil)
	tenant, _ := mustEpisodeSession(t, srv, store, sess, "epexport@example.com")
	_ = srv

	outside := filepath.Join(t.TempDir(), "outside-target.jsonl")
	if err := os.WriteFile(outside, []byte("SYMLINKLEAK\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := tm.WithTenant(ctx, tenant.ID, TenantOptions{}, func(tc *TenantContext) error {
		if _, err := episodic.Add(tc.VaultDir, "default", "2026-12-01", "exportable episode text"); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Join(tc.VaultDir, "projects"), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(tc.VaultDir, "projects", "note.md"), []byte("# Note\nbody\n"), 0o644); err != nil {
			return err
		}
		// Lock file, invalid-scope file and a symlink must all be skipped.
		if err := os.WriteFile(filepath.Join(tc.VaultDir, ".episodes", ".lock"), []byte{}, 0o644); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(tc.VaultDir, ".episodes", "BadScope.jsonl"), []byte("bad\n"), 0o644); err != nil {
			return err
		}
		if err := os.Symlink(outside, filepath.Join(tc.VaultDir, ".episodes", "evil.jsonl")); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if err := tm.ExportZIP(ctx, tenant.ID, &buf); err != nil {
		t.Fatalf("ExportZIP: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatalf("invalid zip: %v", err)
	}
	names := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(rc)
		_ = rc.Close()
		names[f.Name] = string(b)
	}
	if !strings.Contains(names[".episodes/default.jsonl"], "exportable episode text") {
		t.Fatalf("zip missing episode log, entries=%v", keysOf(names))
	}
	if _, ok := names["projects/note.md"]; !ok {
		t.Fatalf("zip missing markdown note, entries=%v", keysOf(names))
	}
	for _, bad := range []string{".episodes/.lock", ".episodes/BadScope.jsonl", ".episodes/evil.jsonl"} {
		if _, ok := names[bad]; ok {
			t.Fatalf("zip must not contain %s, entries=%v", bad, keysOf(names))
		}
	}
	for _, content := range names {
		if strings.Contains(content, "SYMLINKLEAK") {
			t.Fatalf("zip leaked symlink target content")
		}
	}
}

func keysOf(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
