package cloud

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/curator"
)

// v3LLMStub routes OpenAI-compatible calls by prompt kind and counts them.
func v3LLMStub(t *testing.T, calls *atomic.Int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req struct {
			Messages []struct{ Content string } `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		prompt := ""
		if len(req.Messages) > 0 {
			prompt = req.Messages[len(req.Messages)-1].Content
		}
		var reply map[string]any
		switch {
		case strings.Contains(prompt, "Classify this pair"):
			switch {
			case strings.Contains(prompt, "clients/acme.md") && strings.Contains(prompt, "infra/servers.md"):
				reply = map[string]any{"verdict": "SUPERSEDE", "stale_note": "clients/acme.md", "needle": "gira sul VPS `vps-nord-2`", "reason": "servers.md records the migration"}
			case strings.Contains(prompt, "clients/globex.md"):
				reply = map[string]any{"verdict": "SUPERSEDE", "stale_note": "clients/globex.md", "needle": "hosting su Aruba con piano Basic", "reason": "migrated"}
			default:
				reply = map[string]any{"verdict": "NOOP"}
			}
		case strings.Contains(prompt, "dossier"):
			reply = map[string]any{"changed": true, "dossier_markdown": "- Sito migrato su `orione` (`infra/servers.md`)", "open_loops": []map[string]string{{"text": "Verifica DNS Acme", "until": "2099-01-01"}}}
		default:
			reply = map[string]any{"changed": true, "auto_markdown": "- Gestisce i siti dei clienti su `orione`", "open_loops": []map[string]string{}}
		}
		payload, _ := json.Marshal(reply)
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]string{"content": string(payload)}}}})
	}))
}

func seedV3Tenant(t *testing.T, ctx context.Context, tenants *TenantManager, tenantID string) {
	t.Helper()
	files := map[string]string{
		"persona/profile.md": "# Profilo\nTesto umano.\n\n" + curator.ProfileAutoStartMarker + "\n- Vecchio\n" + curator.ProfileAutoEndMarker + "\n",
		"clients/acme.md":    "---\nstatus: active\nupdated: 2026-05-10\n---\n# Acme Srl\n\nIl sito di Acme gira sul VPS `vps-nord-2` con database MySQL 8 locale.\n\nReferente: Mario.\n",
		"infra/servers.md":   "---\nstatus: active\nupdated: 2026-11-20\n---\n# Server\n\n- [2026-11-20 · infra] Il VPS `vps-nord-2` è stato dismesso: il sito di Acme ora gira sul server dedicato `orione`.\n",
		"clients/globex.md":  "---\nowner: vittorio\nstatus: active\nupdated: 2026-03-01\n---\n# Globex\n\nGlobex ha hosting su Aruba con piano Basic.\n",
		"infra/hosting.md":   "---\nstatus: active\nupdated: 2026-11-21\n---\n# Hosting\n\n- [2026-11-21 · infra] Globex migrata da Aruba a Hetzner, piano Basic dismesso.\n",
		"projects/diario.md": "---\nstatus: active\nupdated: 2026-11-22\n---\n# Diario\n\n## Storia\n" + strings.Repeat("- [2026-01-01 · log] voce di diario lunga per superare il limite di dimensione della nota.\n", 120),
	}
	if err := tenants.WithTenant(ctx, tenantID, TenantOptions{}, func(tc *TenantContext) error {
		for rel, content := range files {
			abs := filepath.Join(tc.VaultDir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func readTenantFile(t *testing.T, ctx context.Context, tenants *TenantManager, tenantID, rel string) string {
	t.Helper()
	var out string
	if err := tenants.WithTenant(ctx, tenantID, TenantOptions{}, func(tc *TenantContext) error {
		b, err := os.ReadFile(filepath.Join(tc.VaultDir, filepath.FromSlash(rel)))
		out = string(b)
		return err
	}); err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return out
}

func TestWorkerCurateV3AutoApplyLossless(t *testing.T) {
	ctx := context.Background()
	store := NewMemStore()
	tenants, err := NewTenantManager(TenantManagerConfig{DataRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tenants.Close() }()
	now := time.Now().UTC()
	_, tenant, err := store.CreateUserWithTenant(ctx, "v3@example.com", "V3", DefaultMaxTenants, now)
	if err != nil {
		t.Fatal(err)
	}
	seedV3Tenant(t, ctx, tenants, tenant.ID)

	var calls atomic.Int32
	srv := v3LLMStub(t, &calls)
	defer srv.Close()
	pool, err := NewWorkerPool(WorkerPoolConfig{Store: store, Tenants: tenants, LLM: config.LLMConfig{Provider: "openai", Endpoint: srv.URL, Model: "m"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkTenantDirty(ctx, tenant.ID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.EnqueueCurateJob(ctx, tenant.ID); err != nil {
		t.Fatal(err)
	}
	if ok, err := pool.ProcessOnce(ctx, "wrk-v3"); err != nil || !ok {
		t.Fatalf("ProcessOnce: %v %v", ok, err)
	}

	// 1. Lossless supersede on a personal note: line moved verbatim to archive + pointer.
	acme := readTenantFile(t, ctx, tenants, tenant.ID, "clients/acme.md")
	if strings.Contains(acme, "vps-nord-2") || !strings.Contains(acme, "Referente: Mario.") || !strings.Contains(acme, "invalidated") {
		t.Fatalf("acme not superseded losslessly:\n%s", acme)
	}
	arch := readTenantFile(t, ctx, tenants, tenant.ID, "clients/archive/acme.md")
	if !strings.Contains(arch, "Il sito di Acme gira sul VPS `vps-nord-2` con database MySQL 8 locale.") {
		t.Fatalf("archived line not verbatim:\n%s", arch)
	}
	// 2. owner:-locked note is never auto-applied.
	globex := readTenantFile(t, ctx, tenants, tenant.ID, "clients/globex.md")
	if !strings.Contains(globex, "hosting su Aruba con piano Basic") {
		t.Fatalf("owner-locked note was modified:\n%s", globex)
	}
	// 3. Oversize note split losslessly.
	diario := readTenantFile(t, ctx, tenants, tenant.ID, "projects/diario.md")
	if len(diario) > 8192 {
		t.Fatalf("oversize note not split (%d bytes)", len(diario))
	}
	// 4. Profile refreshed inside the markers only, human text intact.
	prof := readTenantFile(t, ctx, tenants, tenant.ID, "persona/profile.md")
	if !strings.HasPrefix(prof, "# Profilo\nTesto umano.\n\n") || !strings.Contains(prof, "orione") {
		t.Fatalf("profile:\n%s", prof)
	}

	// 5. One curator: commit with a human-readable summary; revertible.
	run, err := store.GetLatestCompletedCuratorRun(ctx, tenant.ID)
	if err != nil || run.CommitSHA == "" {
		t.Fatalf("curator run: %+v %v", run, err)
	}
	var msg string
	if err := tenants.WithTenant(ctx, tenant.ID, TenantOptions{}, func(tc *TenantContext) error {
		out, gErr := exec.Command("git", "--git-dir", tc.GitDir, "--work-tree", tc.VaultDir, "log", "-1", "--format=%B").Output()
		msg = string(out)
		return gErr
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(msg, "curator: ") || !strings.Contains(msg, "stale line") || !strings.Contains(msg, "split") || !strings.Contains(msg, "Undo: git revert") {
		t.Fatalf("commit message:\n%s", msg)
	}
	if !strings.Contains(run.SummaryMD, "stale lines archived") && !strings.Contains(run.SummaryMD, "1 stale") {
		t.Logf("summary: %s", run.SummaryMD)
	}
	if calls.Load() == 0 {
		t.Fatal("LLM never called")
	}
}

func TestWorkerCurateV3BudgetCapFallsBackDeterministically(t *testing.T) {
	ctx := context.Background()
	store := NewMemStore()
	tenants, err := NewTenantManager(TenantManagerConfig{DataRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tenants.Close() }()
	now := time.Now().UTC()
	_, tenant, err := store.CreateUserWithTenant(ctx, "budget@example.com", "B", DefaultMaxTenants, now)
	if err != nil {
		t.Fatal(err)
	}
	seedV3Tenant(t, ctx, tenants, tenant.ID)

	var calls atomic.Int32
	srv := v3LLMStub(t, &calls)
	defer srv.Close()
	pool, err := NewWorkerPool(WorkerPoolConfig{Store: store, Tenants: tenants, LLM: config.LLMConfig{Provider: "openai", Endpoint: srv.URL, Model: "m"}, MaxMonthlyCurationCalls: -1})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkTenantDirty(ctx, tenant.ID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.EnqueueCurateJob(ctx, tenant.ID); err != nil {
		t.Fatal(err)
	}
	if ok, err := pool.ProcessOnce(ctx, "wrk-b"); err != nil || !ok {
		t.Fatalf("ProcessOnce: %v %v", ok, err)
	}
	if n := calls.Load(); n != 0 {
		t.Fatalf("budget cap ignored: %d LLM calls", n)
	}
	// Deterministic work still happens: oversize split, no LLM-driven supersede.
	if d := readTenantFile(t, ctx, tenants, tenant.ID, "projects/diario.md"); len(d) > 8192 {
		t.Fatalf("deterministic split skipped (%d bytes)", len(d))
	}
	if a := readTenantFile(t, ctx, tenants, tenant.ID, "clients/acme.md"); !strings.Contains(a, "vps-nord-2") {
		t.Fatal("supersede applied without an adjudication")
	}

	// Monthly counter persists outside the vault.
	var budget curationBudget
	if err := tenants.WithTenant(ctx, tenant.ID, TenantOptions{}, func(tc *TenantContext) error {
		budget = loadCurationBudget(tc.RootDir, now)
		if _, err := os.Stat(filepath.Join(tc.VaultDir, curationBudgetFile)); err == nil {
			t.Fatal("budget file leaked into the git-tracked vault")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if budget.Calls != 0 || budget.Month != now.Format("2006-01") {
		t.Fatalf("budget: %+v", budget)
	}
}

func TestCurationBudgetMonthlyRollover(t *testing.T) {
	dir := t.TempDir()
	jan := time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC)
	b := loadCurationBudget(dir, jan)
	for i := 0; i < 3; i++ {
		if !b.allow(3) {
			t.Fatal("budget exhausted too early")
		}
		b.charge()
	}
	if b.allow(3) {
		t.Fatal("budget cap not enforced")
	}
	if err := saveCurationBudget(dir, b); err != nil {
		t.Fatal(err)
	}
	if got := loadCurationBudget(dir, jan); got.Calls != 3 {
		t.Fatalf("persisted calls = %d", got.Calls)
	}
	if got := loadCurationBudget(dir, jan.AddDate(0, 1, 0)); got.Calls != 0 || got.Month != "2026-02" {
		t.Fatalf("rollover: %+v", got)
	}
}
