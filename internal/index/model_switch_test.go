package index

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/embed"
	"github.com/memtwig/memtwig/internal/vecindex"
)

// fakeOllama is a deterministic /api/embed server whose vector width and failure mode
// the test flips at will (stands in for "provider A (dim 16)" and "provider B (dim 8)").
type fakeOllama struct {
	srv       *httptest.Server
	dim       atomic.Int64
	okBatches atomic.Int64 // batches still served before failing; < 0 = never fail
	calls     atomic.Int64
}

func newFakeOllama(t *testing.T) *fakeOllama {
	t.Helper()
	f := &fakeOllama{}
	f.okBatches.Store(-1)
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.calls.Add(1)
		if left := f.okBatches.Load(); left >= 0 {
			if left == 0 {
				http.Error(w, "simulated provider outage", http.StatusInternalServerError)
				return
			}
			f.okBatches.Add(-1)
		}
		dim := int(f.dim.Load())
		out := make([][]float32, len(req.Input))
		for i, text := range req.Input {
			h := fnv.New64a()
			_, _ = h.Write([]byte(text))
			seed := h.Sum64()
			v := make([]float32, dim)
			for j := range v {
				seed = seed*6364136223846793005 + 1442695040888963407
				v[j] = float32(int64(seed>>40)%2001-1000)/1000 + 0.01
			}
			out[i] = v
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"embeddings": out})
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeOllama) cfg(root, model string, dim int) *config.Config {
	f.dim.Store(int64(dim))
	cfg := config.Default()
	cfg.Vaults = map[string]config.VaultConfig{"v": {Path: root}}
	cfg.Embeddings = config.EmbeddingsConfig{Provider: "ollama", Model: model, Endpoint: f.srv.URL, Dimensions: dim, TimeoutMS: 5000}
	return cfg
}

func seedSwitchVault(t *testing.T, root string) {
	t.Helper()
	// > 2 embed batches of distinct chunks so a mid-run failure leaves some embedded.
	for i := 0; i < 80; i++ {
		writeNote(t, root, fmt.Sprintf("n/note%02d.md", i), fmt.Sprintf("# Nota %d\n\nContenuto univoco numero %d con testo diverso %d.\n", i, i*7919, i*104729))
	}
}

type dimReport struct {
	chunks, noVec int
	dims          map[int]int
	cacheBadDim   int
	cacheRows     int
	quantDim      int
}

func inspectDims(t *testing.T, st *Store, sig string) dimReport {
	t.Helper()
	r := dimReport{dims: map[int]int{}}
	rows, err := st.DB.Query(`SELECT COALESCE(LENGTH(c.emb_sq8), LENGTH(c.embedding)/4, 0) FROM chunks c JOIN documents d ON d.id = c.doc_id WHERE d.is_archived = 0`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var d int
		if err := rows.Scan(&d); err != nil {
			t.Fatal(err)
		}
		r.chunks++
		if d == 0 {
			r.noVec++
		} else {
			r.dims[d]++
		}
	}
	rows.Close()
	_ = st.DB.QueryRow(`SELECT COUNT(*) FROM embedding_cache WHERE embed_sig = ?`, sig).Scan(&r.cacheRows)
	_ = st.DB.QueryRow(`SELECT COUNT(*) FROM embedding_cache WHERE embed_sig = ? AND (dim != ? OR LENGTH(emb_sq8) != dim)`, sig, dimOfSig(sig)).Scan(&r.cacheBadDim)
	if q := st.loadQuantizer(); q != nil {
		r.quantDim = q.Dim
	}
	return r
}

func dimOfSig(sig string) int {
	var d int
	for i := len(sig) - 1; i >= 0; i-- {
		if sig[i] == '|' {
			_, _ = fmt.Sscanf(sig[i+1:], "%d", &d)
			break
		}
	}
	return d
}

// assertConsistent checks every live chunk, cache row, the quantizer and the hot plane
// agree on one width, and that the vector channel accepts a query of that width
// (search.go prints the "vector channel skipped" warning exactly when it does not).
func assertConsistent(t *testing.T, st *Store, sig string, dim int) {
	t.Helper()
	r := inspectDims(t, st, sig)
	if r.chunks == 0 || r.noVec != 0 || len(r.dims) != 1 || r.dims[dim] != r.chunks {
		t.Fatalf("chunks not all %dd: %+v", dim, r)
	}
	if r.cacheRows == 0 || r.cacheBadDim != 0 {
		t.Fatalf("embedding_cache under %s: %+v", sig, r)
	}
	if r.quantDim != dim {
		t.Fatalf("rabitq_quantizer dim = %d, want %d", r.quantDim, dim)
	}
	st.InvalidateHot()
	plane := st.Hot(context.Background()).Plane
	if plane == nil || plane.Dim != dim {
		t.Fatalf("hot plane = %+v, want dim %d (query would warn dim mismatch)", plane, dim)
	}
	q := make([]float32, dim)
	for i := range q {
		q[i] = 1
	}
	if len(plane.Rescore(q, plane.Search(q, 5, &vecindex.Filter{}))) == 0 {
		t.Fatal("vector search returned nothing")
	}
}

func TestModelSwitchSurvivesInterruptedRebuild(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "vault")
	seedSwitchVault(t, root)
	st, err := Open(filepath.Join(tmp, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	f := newFakeOllama(t)

	// Provider A, 16 dims.
	cfgA := f.cfg(root, "model-a", 16)
	sigA := embed.Signature("ollama", "model-a", 16)
	if s, err := st.RebuildOrUpdate(ctx, cfgA, false); err != nil || s.EmbedErrors != 0 {
		t.Fatalf("initial build: %+v %v", s, err)
	}
	assertConsistent(t, st, sigA, 16)
	if got := st.Meta("embed_signature"); got != sigA {
		t.Fatalf("embed_signature = %q, want %q", got, sigA)
	}

	// Switch to provider B (8 dims) with an outage after the first batch.
	cfgB := f.cfg(root, "model-b", 8)
	sigB := embed.Signature("ollama", "model-b", 8)
	f.okBatches.Store(1)
	s2, err := st.RebuildOrUpdate(ctx, cfgB, false)
	if err != nil {
		t.Fatal(err)
	}
	if s2.EmbedErrors == 0 || s2.Embeds == 0 {
		t.Fatalf("expected a half-embedded pass, got %+v", s2)
	}
	if got := st.Meta("embed_signature"); got != sigA {
		t.Fatalf("embed_signature advanced prematurely to %q (want %q)", got, sigA)
	}
	if r := inspectDims(t, st, sigB); r.cacheBadDim != 0 {
		t.Fatalf("poisoned cache after interrupted pass: %+v", r)
	}

	// Provider B recovers: the next plain pass finishes the switch from the still-previous signature.
	f.okBatches.Store(-1)
	s3, err := st.RebuildOrUpdate(ctx, cfgB, false)
	if err != nil || s3.EmbedErrors != 0 {
		t.Fatalf("second pass: %+v %v", s3, err)
	}
	if got := st.Meta("embed_signature"); got != sigB {
		t.Fatalf("embed_signature = %q, want %q after a clean pass", got, sigB)
	}
	assertConsistent(t, st, sigB, 8)
	// Pass 2 should have reused what pass 1 already embedded.
	if s3.CacheHits == 0 {
		t.Fatalf("expected cache hits from the interrupted pass: %+v", s3)
	}
}

func TestModelSwitchCancelledContextKeepsPreviousSignature(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "vault")
	seedSwitchVault(t, root)
	st, err := Open(filepath.Join(tmp, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	f := newFakeOllama(t)
	sigA := embed.Signature("ollama", "model-a", 16)
	if _, err := st.RebuildOrUpdate(context.Background(), f.cfg(root, "model-a", 16), false); err != nil {
		t.Fatal(err)
	}
	cctx, cancel := context.WithCancel(context.Background())
	cancel() // a hook killed by its short timeout
	_, _ = st.RebuildOrUpdate(cctx, f.cfg(root, "model-b", 8), false)
	if got := st.Meta("embed_signature"); got != sigA {
		t.Fatalf("cancelled pass committed embed_signature %q", got)
	}
	if _, err := st.RebuildOrUpdate(context.Background(), f.cfg(root, "model-b", 8), false); err != nil {
		t.Fatal(err)
	}
	assertConsistent(t, st, embed.Signature("ollama", "model-b", 8), 8)
}

// An index already poisoned by the old premature-commit bug (signature says B, data is a
// mix of A and B widths, cache and quantizer carry the wrong width) heals on the next pass.
func TestSelfHealsMixedDimIndexAlreadyCommitted(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "vault")
	seedSwitchVault(t, root)
	st, err := Open(filepath.Join(tmp, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	f := newFakeOllama(t)

	// Everything 16d under A, then the signature is forced to B's like the buggy build did.
	if _, err := st.RebuildOrUpdate(ctx, f.cfg(root, "model-a", 16), false); err != nil {
		t.Fatal(err)
	}
	cfgB := f.cfg(root, "model-b", 8)
	sigB := embed.Signature("ollama", "model-b", 8)
	if err := st.setMeta(st.DB, "embed_signature", sigB); err != nil {
		t.Fatal(err)
	}
	// Poisoned cache row under B's signature (wrong width) plus a few correct 8d chunks.
	if _, err := st.DB.Exec(`INSERT INTO embedding_cache(embed_sig, chunk_sha256, dim, emb_sq8, emb_sq8_scale, first_seen_at, last_used_at)
		SELECT ?, chunk_sha256, 16, emb_sq8, emb_sq8_scale, 'x', 'x' FROM chunks`, sigB); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`UPDATE chunks SET emb_sq8 = zeroblob(8), rabitq_code = NULL WHERE id % 5 = 0`); err != nil {
		t.Fatal(err)
	}
	if r := inspectDims(t, st, sigB); len(r.dims) < 2 || r.cacheBadDim == 0 || r.quantDim != 16 {
		t.Fatalf("test setup is not poisoned: %+v", r)
	}

	if s, err := st.RebuildOrUpdate(ctx, cfgB, true); err != nil || s.EmbedErrors != 0 {
		t.Fatalf("heal pass: %+v %v", s, err)
	}
	assertConsistent(t, st, sigB, 8)

	// Same poison again, healed by a plain incremental pass (no --full): a mismatch is detected on its own.
	if _, err := st.DB.Exec(`UPDATE chunks SET emb_sq8 = zeroblob(16), rabitq_code = NULL WHERE id % 7 = 0`); err != nil {
		t.Fatal(err)
	}
	cent := base64.StdEncoding.EncodeToString(EncodeFloat32s(make([]float32, 16)))
	meta, _ := json.Marshal(quantMeta{Dim: 16, Seed: quantizerSeed, N: 1, Centroid: cent})
	if err := st.setMeta(st.DB, "rabitq_quantizer", string(meta)); err != nil {
		t.Fatal(err)
	}
	if s, err := st.RebuildOrUpdate(ctx, cfgB, false); err != nil || s.EmbedErrors != 0 {
		t.Fatalf("incremental heal pass: %+v %v", s, err)
	}
	assertConsistent(t, st, sigB, 8)
}

// carryOver, cacheLookup and writeVault never reuse or persist a vector of the wrong width.
func TestDimGuardsRejectWrongWidthVectors(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "vault")
	seedSwitchVault(t, root)
	st, err := Open(filepath.Join(tmp, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	f := newFakeOllama(t)
	// Provider answers 16 dims while the config says 8: rejected, never stored or cached.
	cfg := f.cfg(root, "model-b", 8)
	f.dim.Store(16)
	s, err := st.RebuildOrUpdate(context.Background(), cfg, false)
	if err != nil {
		t.Fatal(err)
	}
	if s.EmbedErrors == 0 {
		t.Fatalf("wrong-width vectors must count as embed errors: %+v", s)
	}
	var n int
	_ = st.DB.QueryRow(`SELECT COUNT(*) FROM chunks WHERE emb_sq8 IS NOT NULL`).Scan(&n)
	var c int
	_ = st.DB.QueryRow(`SELECT COUNT(*) FROM embedding_cache`).Scan(&c)
	if n != 0 || c != 0 {
		t.Fatalf("wrong-width vectors persisted: chunks=%d cache=%d", n, c)
	}
	if got := st.Meta("embed_signature"); got != "" {
		t.Fatalf("signature committed despite failures: %q", got)
	}
}
