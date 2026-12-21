package search

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/episodic"
	"github.com/memtwig/memtwig/internal/index"
	"github.com/memtwig/memtwig/internal/scope"
)

func setupBatch5Vault(t *testing.T, notes map[string]string) (*config.Config, *index.Store, []scope.ActiveVault, string) {
	t.Helper()
	tmp := t.TempDir()
	root := filepath.Join(tmp, "vault")
	for rel, body := range notes {
		abs := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Default()
	cfg.Embeddings.Provider = "none"
	cfg.Vaults = map[string]config.VaultConfig{
		"personal": {Path: root, Kind: "personal", DefaultWrite: "direct"},
	}
	st, err := index.Open(filepath.Join(tmp, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.RebuildOrUpdate(context.Background(), cfg, true); err != nil {
		t.Fatal(err)
	}
	active := []scope.ActiveVault{{Name: "personal", Config: cfg.Vaults["personal"], FullAccess: true}}
	return cfg, st, active, root
}

func TestBatch5ExcludeStatusesSkipsParkedInLiveButKeepsHistorical(t *testing.T) {
	cfg, st, active, _ := setupBatch5Vault(t, map[string]string{
		"projects/live-db.md":   "---\nstatus: active\nupdated: 2026-12-20\n---\n# Live DB\n\nPostgres cluster running on watchtower.\n",
		"projects/parked-db.md": "---\nstatus: parked\nupdated: 2026-12-20\n---\n# Parked DB\n\nOld Postgres experiment parked forever.\n",
	})

	// Live query with ExcludeStatuses=["parked","closed"] skips parked notes.
	res, _, err := Query(context.Background(), st, cfg, active, "Postgres", Options{
		TopK:            5,
		NoVectors:       true,
		ExcludeStatuses: []string{"parked", "closed"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].Path != "projects/live-db.md" {
		t.Fatalf("expected only live-db.md when parked excluded, got %+v", res)
	}

	// Historical query (IncludeArchive=true) still surfaces parked notes.
	hist, _, err := Query(context.Background(), st, cfg, active, "Postgres", Options{
		TopK:            5,
		NoVectors:       true,
		IncludeArchive:  true,
		ExcludeStatuses: []string{"parked", "closed"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(hist) < 2 {
		t.Fatalf("expected historical search to include parked note, got %+v", hist)
	}
}

func TestBatch5ContextTermsDoNotBreakStrictMatchAndRescueAnaphora(t *testing.T) {
	cfg, st, active, _ := setupBatch5Vault(t, map[string]string{
		"infra/watchtower.md": "---\nstatus: active\nupdated: 2026-12-20\n---\n# Watchtower\n\nWatchtower deploy uses docker compose up -d on port 8787.\n",
		"infra/vuli.md":       "---\nstatus: active\nupdated: 2026-12-20\n---\n# Vuli\n\nVuli runs Navidrome and Yubal for music streaming.\n",
	})

	// 1. Primary prompt mentions "Navidrome" directly while prior turn had ContextTerms=["watchtower"]:
	// must NOT break strict match on vuli.md!
	res, _, err := Query(context.Background(), st, cfg, active, "Navidrome music streaming", Options{
		TopK:         5,
		NoVectors:    true,
		ContextTerms: []string{"watchtower"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) == 0 || res[0].Path != "infra/vuli.md" {
		t.Fatalf("ContextTerms broke strict primary match: got %+v", res)
	}

	// 2. Anaphoric follow-up ("come si fa il deploy lì?") with ContextTerms=["watchtower"]
	// rescues watchtower.md cleanly.
	res2, _, err := Query(context.Background(), st, cfg, active, "come si fa il deploy lì?", Options{
		TopK:         5,
		NoVectors:    true,
		ContextTerms: []string{"watchtower"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res2) == 0 || res2[0].Path != "infra/watchtower.md" {
		t.Fatalf("ContextTerms failed to rescue anaphoric query: got %+v", res2)
	}
}

func TestBatch5TelemetryFeedbackPenalizesCorrectedAndBoostsCited(t *testing.T) {
	cfg, st, active, _ := setupBatch5Vault(t, map[string]string{
		"projects/alpha.md": "---\nstatus: active\nupdated: 2026-12-20\n---\n# Alpha\n\nDeployment uses Kubernetes Helm charts.\n",
		"projects/beta.md":  "---\nstatus: active\nupdated: 2026-12-20\n---\n# Beta\n\nDeployment uses Kubernetes Helm charts.\n",
	})

	// Record repeated user corrections against alpha.md and repeated citations/reads on beta.md.
	if _, err := st.DB.Exec(`INSERT INTO memory_telemetry (vault_id, chunk_sha256, rel_path, correction_count, corrections_after, exposures)
		VALUES ('personal', 'note:projects/alpha.md', 'projects/alpha.md', 2, 1, 10)`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO memory_telemetry (vault_id, chunk_sha256, rel_path, cited_count, reads, q_utility, q_evidence)
		VALUES ('personal', 'note:projects/beta.md', 'projects/beta.md', 4, 4, 0.8, 5)`); err != nil {
		t.Fatal(err)
	}

	res, _, err := Query(context.Background(), st, cfg, active, "Kubernetes Helm charts", Options{
		TopK:      5,
		NoVectors: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 2 {
		t.Fatalf("expected 2 results, got %d", len(res))
	}
	if res[0].Path != "projects/beta.md" || res[0].Score <= res[1].Score {
		t.Fatalf("expected cited beta.md to outrank corrected alpha.md, got: %+v", res)
	}
}

func TestBatch5EpisodePursuitNotCappedAtTwoPerDoc(t *testing.T) {
	cfg, st, active, root := setupBatch5Vault(t, nil)
	for i := 0; i < 4; i++ {
		if _, err := episodic.Add(root, "default", "2026-12-20", "Kubernetes cluster incident milestone "+string(rune('A'+i))); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SyncVaultEpisodes(context.Background(), "personal", root, cfg); err != nil {
		t.Fatal(err)
	}

	res, _, err := Query(context.Background(), st, cfg, active, "Kubernetes cluster incident milestone", Options{
		TopK:      4,
		NoVectors: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) < 3 {
		t.Fatalf("expected >= 3 episode spans (not capped at maxPerDoc=2), got %d: %+v", len(res), res)
	}
}
