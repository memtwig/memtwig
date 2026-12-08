package cloud

import (
	"context"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/memtwig/memtwig/cloud/migrations"
	"github.com/memtwig/memtwig/internal/config"
)

// runV3Curation seeds the V3 fixture tenant, runs one curate job and returns the
// curator: commit SHA recorded on the run.
func runV3Curation(t *testing.T, ctx context.Context, store *MemStore, tm *TenantManager, tenantID string) string {
	t.Helper()
	seedV3Tenant(t, ctx, tm, tenantID)
	var calls atomic.Int32
	llm := v3LLMStub(t, &calls)
	t.Cleanup(llm.Close)
	pool, err := NewWorkerPool(WorkerPoolConfig{Store: store, Tenants: tm, LLM: config.LLMConfig{Provider: "openai", Endpoint: llm.URL, Model: "m"}})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := store.MarkTenantDirty(ctx, tenantID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.EnqueueCurateJob(ctx, tenantID); err != nil {
		t.Fatal(err)
	}
	if ok, err := pool.ProcessOnce(ctx, "wrk-seam"); err != nil || !ok {
		t.Fatalf("ProcessOnce: %v %v", ok, err)
	}
	run, err := store.GetLatestCompletedCuratorRun(ctx, tenantID)
	if err != nil || run.CommitSHA == "" {
		t.Fatalf("curator run: %+v %v", run, err)
	}
	return run.CommitSHA
}

// Seam 2A <-> 2B: a worker auto-apply commit carries the curator: prefix the Undo
// allowlist accepts, and POST /api/v1/undo/{sha} reverts it losslessly.
func TestWorkerCuratorCommitIsUndoable(t *testing.T) {
	ctx := context.Background()
	srv, store, sess, tm, _ := newPanelTestServer(t, 100*1024*1024, config.EmbeddingsConfig{Provider: "none"}, false, nil)
	tenant, cookie := createImportTestUser(t, store, sess, "seam-undo@example.com")
	if err := tm.EnsureTenant(ctx, tenant.ID); err != nil {
		t.Fatal(err)
	}
	_, vaultDir, gitDir, _, _ := tm.tenantDirs(tenant.ID)
	// Commit the seed first so the curator commit contains only the curator's changes.
	seedV3Tenant(t, ctx, tm, tenant.ID)
	if _, err := gitCommitAll(ctx, gitDir, vaultDir, "user: seed"); err != nil {
		t.Fatal(err)
	}
	acmeBefore, _ := os.ReadFile(filepath.Join(vaultDir, "clients", "acme.md"))

	sha := runV3Curation(t, ctx, store, tm, tenant.ID)
	subject, err := runGit(ctx, gitDir, vaultDir, "log", "-1", "--format=%s", sha)
	if err != nil {
		t.Fatal(err)
	}
	if reversibleKind(strings.TrimSpace(subject)) != "curator" {
		t.Fatalf("worker commit subject %q is not on the undo allowlist", subject)
	}
	if acme, _ := os.ReadFile(filepath.Join(vaultDir, "clients", "acme.md")); strings.Contains(string(acme), "vps-nord-2") {
		t.Fatalf("curation did not supersede acme:\n%s", acme)
	}

	rec := doJSON(t, srv, cookie, http.MethodPost, "/api/v1/undo/"+sha, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("undo curator commit status=%d body=%s", rec.Code, rec.Body.String())
	}
	if acme, _ := os.ReadFile(filepath.Join(vaultDir, "clients", "acme.md")); string(acme) != string(acmeBefore) {
		t.Fatalf("undo must restore acme.md byte-for-byte:\n%s", acme)
	}
	if _, err := os.Stat(filepath.Join(vaultDir, "clients", "archive", "acme.md")); !os.IsNotExist(err) {
		t.Fatalf("archive created by the curator must be gone after undo: %v", err)
	}
	if status, _ := runGit(ctx, gitDir, vaultDir, "status", "--porcelain"); strings.TrimSpace(status) != "" {
		t.Fatalf("working tree dirty after undo: %q", status)
	}
}

// A user edit on top of the curator's change makes the revert conflict: 409, nothing
// touched, no REVERT_HEAD left behind.
func TestWorkerCuratorCommitUndoConflict(t *testing.T) {
	ctx := context.Background()
	srv, store, sess, tm, _ := newPanelTestServer(t, 100*1024*1024, config.EmbeddingsConfig{Provider: "none"}, false, nil)
	tenant, cookie := createImportTestUser(t, store, sess, "seam-conflict@example.com")
	if err := tm.EnsureTenant(ctx, tenant.ID); err != nil {
		t.Fatal(err)
	}
	_, vaultDir, gitDir, _, _ := tm.tenantDirs(tenant.ID)
	seedV3Tenant(t, ctx, tm, tenant.ID)
	if _, err := gitCommitAll(ctx, gitDir, vaultDir, "user: seed"); err != nil {
		t.Fatal(err)
	}
	sha := runV3Curation(t, ctx, store, tm, tenant.ID)

	acmePath := filepath.Join(vaultDir, "clients", "acme.md")
	curated, _ := os.ReadFile(acmePath)
	edited := strings.Replace(string(curated), "Referente: Mario.", "Referente: Mario Rossi (cambiato da me).", 1)
	edited = strings.Replace(edited, "invalidated", "invalidated (letto)", 1)
	if edited == string(curated) {
		t.Fatalf("fixture drift: cannot edit curated acme.md:\n%s", curated)
	}
	if err := os.WriteFile(acmePath, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := gitCommitAll(ctx, gitDir, vaultDir, "user: edit acme"); err != nil {
		t.Fatal(err)
	}

	rec := doJSON(t, srv, cookie, http.MethodPost, "/api/v1/undo/"+sha, nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "revert_conflict") {
		t.Fatalf("conflicting undo status=%d body=%s", rec.Code, rec.Body.String())
	}
	if raw, _ := os.ReadFile(acmePath); string(raw) != edited {
		t.Fatalf("conflict must leave the user's note untouched:\n%s", raw)
	}
	if _, err := os.Stat(filepath.Join(gitDir, "REVERT_HEAD")); err == nil {
		t.Fatal("revert left REVERT_HEAD behind")
	}
	if status, _ := runGit(ctx, gitDir, vaultDir, "status", "--porcelain"); strings.TrimSpace(status) != "" {
		t.Fatalf("working tree dirty after aborted revert: %q", status)
	}
}

// Migration 007 is embedded, runs after 006 in lexical order and its CHECK admits every
// import status the importer writes.
func TestMigration007EmbeddedAndCoversImportStatuses(t *testing.T) {
	entries, err := fs.ReadDir(migrations.FS, ".")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	i006, i007 := -1, -1
	for i, n := range names {
		switch n {
		case "006_imports.sql":
			i006 = i
		case "007_import_ready_preview.sql":
			i007 = i
		}
	}
	if i006 < 0 || i007 < 0 || i007 <= i006 {
		t.Fatalf("migration order: %v", names)
	}
	raw, err := fs.ReadFile(migrations.FS, "007_import_ready_preview.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(raw)
	if !strings.Contains(sql, "DROP CONSTRAINT IF EXISTS import_jobs_status_check") {
		t.Fatal("007 must replace 006's default-named inline CHECK idempotently")
	}
	for _, st := range []string{"queued", "running", ImportStatusReadyPreview, "completed", "failed"} {
		if !strings.Contains(sql, "'"+st+"'") {
			t.Fatalf("007 CHECK does not admit status %q", st)
		}
	}
}
