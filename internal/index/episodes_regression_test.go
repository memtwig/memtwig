package index_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/episodic"
	"github.com/memtwig/memtwig/internal/index"
	"github.com/memtwig/memtwig/internal/vecindex"
)

// P1-6: SyncVaultEpisodes with embeddings disabled (Cloud "none" provider)
// must carry over existing vectors for unchanged episode chunks instead of
// zeroing them on every Add/Forget rewrite.
func TestSyncVaultEpisodesPreservesVectorsWithoutEmbedder(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "vault")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Embeddings.Provider = "none"
	cfg.Vaults["personal"] = config.VaultConfig{Path: root, Kind: "personal", DefaultWrite: "direct"}

	st, err := index.Open(filepath.Join(tmp, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	if _, err := episodic.Add(root, "default", "2026-01-01", "carryover probe episode alpha"); err != nil {
		t.Fatal(err)
	}
	if err := st.SyncVaultEpisodes(ctx, "personal", root, cfg); err != nil {
		t.Fatal(err)
	}

	// Simulate a vector a previous embed pass (or the Cloud worker) stored.
	vec := []float32{0.5, -0.25, 1, 0, 0.125, -1, 2, 0.75}
	codes, scale := vecindex.EncodeSQ8(vec)
	if _, err := st.DB.ExecContext(ctx, `UPDATE chunks SET emb_sq8 = ?, emb_sq8_scale = ? WHERE rel_path = '.episodes/default.jsonl' AND heading LIKE 'episode #0%'`,
		vecindex.CodesToBytes(codes), float64(scale)); err != nil {
		t.Fatal(err)
	}

	// Adding a second episode rewrites the synthetic document; the first
	// episode's chunk text is unchanged, so its vector must survive.
	if _, err := episodic.Add(root, "default", "2026-01-02", "carryover probe episode beta"); err != nil {
		t.Fatal(err)
	}
	if err := st.SyncVaultEpisodes(ctx, "personal", root, cfg); err != nil {
		t.Fatal(err)
	}

	var sq []byte
	var gotScale float64
	err = st.DB.QueryRowContext(ctx, `SELECT emb_sq8, emb_sq8_scale FROM chunks WHERE rel_path = '.episodes/default.jsonl' AND heading LIKE 'episode #0%'`).Scan(&sq, &gotScale)
	if err != nil {
		t.Fatalf("episode #0 chunk missing: %v", err)
	}
	if len(sq) == 0 {
		t.Fatalf("episode #0 vector was zeroed by SyncVaultEpisodes without an embedder")
	}
	if len(sq) != len(vec) {
		t.Fatalf("carried vector width=%d want %d", len(sq), len(vec))
	}

	// And a Forget of the second episode keeps it too.
	if _, err := episodic.Forget(root, "default", 1, 2); err != nil {
		t.Fatal(err)
	}
	if err := st.SyncVaultEpisodes(ctx, "personal", root, cfg); err != nil {
		t.Fatal(err)
	}
	err = st.DB.QueryRowContext(ctx, `SELECT emb_sq8 FROM chunks WHERE rel_path = '.episodes/default.jsonl' AND heading LIKE 'episode #0%'`).Scan(&sq)
	if err != nil {
		t.Fatalf("episode #0 chunk missing after forget: %v", err)
	}
	if len(sq) == 0 {
		t.Fatalf("episode #0 vector was zeroed after Forget sync")
	}
}
