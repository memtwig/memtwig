package index_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/episodic"
	"github.com/memtwig/memtwig/internal/index"
	"github.com/memtwig/memtwig/internal/scope"
	"github.com/memtwig/memtwig/internal/search"
)

func TestEpisodesRebuildTablesAndFTS(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "vault")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	// One ordinary note so the vault is a normal vault too.
	if err := os.WriteFile(filepath.Join(root, "note.md"), []byte("# Note\n\nordinary content\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Old episode with a rare term, plus one that will be forgotten.
	if _, err := episodic.Add(root, "default", "2025-01-01", "the zephyrfield deployment target was mars"); err != nil {
		t.Fatal(err)
	}
	if _, err := episodic.Add(root, "default", "2025-01-02", "the quixotepivot secret phrase was forgottenone"); err != nil {
		t.Fatal(err)
	}
	if _, err := episodic.Compress(root, "default", 0, 2, "zephyrfield and quixotepivot pair"); err != nil {
		t.Fatal(err)
	}
	if _, err := episodic.Forget(root, "default", 1, 2); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	cfg.Vaults["personal"] = config.VaultConfig{Path: root, Kind: "personal", DefaultWrite: "direct"}

	st, err := index.Open(filepath.Join(tmp, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx := context.Background()
	if _, err := st.RebuildOrUpdate(ctx, cfg, false); err != nil {
		t.Fatalf("rebuild: %v", err)
	}

	// episodes / episode_nodes tables.
	var nForgotten int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM episodes WHERE vault_id='personal' AND scope='default' AND forgotten=1`).Scan(&nForgotten); err != nil {
		t.Fatal(err)
	}
	if nForgotten != 1 {
		t.Fatalf("forgotten rows=%d want 1", nForgotten)
	}
	var activeText string
	if err := st.DB.QueryRow(`SELECT text FROM episodes WHERE vault_id='personal' AND idx=0`).Scan(&activeText); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(activeText, "zephyrfield") {
		t.Fatalf("episode row text=%q", activeText)
	}
	// Leaf forget invalidated the [0,2) summary, so no node rows for it.
	var nodes int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM episode_nodes WHERE vault_id='personal'`).Scan(&nodes); err != nil {
		t.Fatal(err)
	}
	if nodes != 0 {
		t.Fatalf("episode_nodes=%d want 0 after ancestor invalidation", nodes)
	}

	// Synthetic document + episode chunks.
	var docRel, docTitle string
	err = st.DB.QueryRow(`SELECT rel_path, title FROM documents WHERE vault_id='personal' AND rel_path='.episodes/default.jsonl'`).Scan(&docRel, &docTitle)
	if err != nil {
		t.Fatalf("synthetic document missing: %v", err)
	}
	var epChunks int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM chunks WHERE vault_id='personal' AND source_kind='episode'`).Scan(&epChunks); err != nil {
		t.Fatal(err)
	}
	if epChunks != 1 {
		t.Fatalf("episode chunks=%d want 1 (forgotten excluded)", epChunks)
	}
	var heading, eventDate string
	if err := st.DB.QueryRow(`SELECT heading, event_date FROM chunks WHERE vault_id='personal' AND source_kind='episode'`).Scan(&heading, &eventDate); err != nil {
		t.Fatal(err)
	}
	if heading != "episode #0 (2025-01-01)" || eventDate != "2025-01-01" {
		t.Fatalf("chunk heading/date = %q / %q", heading, eventDate)
	}

	// BM25 (FTS5) finds the old active episode and not the forgotten one.
	countFTS := func(term string) int {
		var c int
		err := st.DB.QueryRow(`SELECT COUNT(*) FROM chunks_fts WHERE chunks_fts MATCH ? AND rel_path = '.episodes/default.jsonl'`, term).Scan(&c)
		if err != nil {
			t.Fatalf("FTS query %q: %v", term, err)
		}
		return c
	}
	if got := countFTS("zephyrfield"); got != 1 {
		t.Fatalf("FTS zephyrfield=%d want 1", got)
	}
	if got := countFTS("quixotepivot"); got != 0 {
		t.Fatalf("FTS forgotten term=%d want 0", got)
	}
	if got := countFTS("forgottenone"); got != 0 {
		t.Fatalf("FTS forgotten term=%d want 0", got)
	}

	// Hybrid search entry point (BM25 channel, embeddings disabled in cfg)
	// also surfaces the old episode.
	active := []scope.ActiveVault{{Name: "personal", Config: cfg.Vaults["personal"], FullAccess: true}}
	results, _, err := search.Query(ctx, st, cfg, active, "zephyrfield deployment", search.Options{TopK: 5, NoVectors: true})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range results {
		if r.Path == ".episodes/default.jsonl" {
			found = true
		}
	}
	if !found {
		t.Fatalf("hybrid search did not return the episode document: %+v", results)
	}

	// Second rebuild is incremental and stable.
	stats2, err := st.RebuildOrUpdate(ctx, cfg, false)
	if err != nil {
		t.Fatal(err)
	}
	if stats2.Indexed != 0 {
		t.Fatalf("second rebuild indexed=%d want 0", stats2.Indexed)
	}
}

func TestSyncVaultEpisodesWithoutRebuild(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "vault")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Vaults["personal"] = config.VaultConfig{Path: root, Kind: "personal", DefaultWrite: "direct"}

	st, err := index.Open(filepath.Join(tmp, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	if _, err := st.RebuildOrUpdate(ctx, cfg, false); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 4; i++ {
		if _, err := episodic.Add(root, "default", "2026-02-01", fmt.Sprintf("syncprobe item %d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := episodic.Compress(root, "default", 0, 4, "syncprobe summary"); err != nil {
		t.Fatal(err)
	}
	if err := st.SyncVaultEpisodes(ctx, "personal", root, cfg); err != nil {
		t.Fatalf("SyncVaultEpisodes: %v", err)
	}

	var summary string
	err = st.DB.QueryRow(`SELECT summary FROM episode_nodes WHERE vault_id='personal' AND scope='default' AND start_idx=0 AND end_idx=4`).Scan(&summary)
	if err != nil {
		t.Fatalf("episode_nodes row missing after sync: %v", err)
	}
	if summary != "syncprobe summary" {
		t.Fatalf("summary=%q", summary)
	}
	var c int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM chunks_fts WHERE chunks_fts MATCH 'syncprobe' AND rel_path='.episodes/default.jsonl'`).Scan(&c); err != nil {
		t.Fatal(err)
	}
	if c != 4 {
		t.Fatalf("FTS episode chunks after sync=%d want 4", c)
	}

	// Forgetting an already-indexed episode must drop its chunk on the next
	// sync (the synthetic doc SHA covers only active episodes).
	if _, err := episodic.Forget(root, "default", 0, 1); err != nil {
		t.Fatal(err)
	}
	if err := st.SyncVaultEpisodes(ctx, "personal", root, cfg); err != nil {
		t.Fatal(err)
	}
	c = 0
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM chunks_fts WHERE chunks_fts MATCH 'syncprobe' AND rel_path='.episodes/default.jsonl'`).Scan(&c); err != nil {
		t.Fatal(err)
	}
	if c != 3 {
		t.Fatalf("FTS episode chunks after forget+sync=%d want 3", c)
	}
	// Same via the rebuild path.
	if _, err := episodic.Forget(root, "default", 1, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RebuildOrUpdate(ctx, cfg, false); err != nil {
		t.Fatal(err)
	}
	c = 0
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM chunks_fts WHERE chunks_fts MATCH 'syncprobe' AND rel_path='.episodes/default.jsonl'`).Scan(&c); err != nil {
		t.Fatal(err)
	}
	if c != 2 {
		t.Fatalf("FTS episode chunks after second forget+rebuild=%d want 2", c)
	}
}
