package search_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/search"
)

// rerankServer is an OpenAI/Jina-compatible /rerank endpoint scoring each document
// by whether it contains favor (1.0) or not (0.0).
func rerankServer(t *testing.T, favor string, calls *atomic.Int32, status int) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if status != 0 {
			http.Error(w, "unavailable", status)
			return
		}
		var body struct {
			Documents []string `json:"documents"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		type res struct {
			Index int     `json:"index"`
			Score float64 `json:"relevance_score"`
		}
		var out []res
		for i, d := range body.Documents {
			s := 0.0
			if strings.Contains(d, favor) {
				s = 1.0
			}
			out = append(out, res{i, s})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": out})
	}))
	t.Cleanup(ts.Close)
	return ts
}

var tieNotes = map[string]string{
	"infra/alpha.md": "---\nstatus: active\nupdated: 2026-11-01\n---\n# Alpha\nIl cluster postgres replica i backup notturni.\n",
	"infra/beta.md":  "---\nstatus: active\nupdated: 2026-11-01\n---\n# Beta\nIl cluster postgres replica i backup notturni.\n",
	"infra/gamma.md": "---\nstatus: active\nupdated: 2026-11-01\n---\n# Gamma\nIl cluster postgres replica i backup notturni.\n",
}

func TestRerankBlendsAmbiguousQueries(t *testing.T) {
	f := setup(t, "none", tieNotes)
	base := f.q(t, "cluster postgres backup", search.Options{TopK: 3, NoRerank: true})
	if len(base) != 3 {
		t.Fatalf("expected 3 base results, got %v", paths(base))
	}
	favored := base[len(base)-1].Path // the reranker prefers the last one
	var calls atomic.Int32
	ts := rerankServer(t, strings.TrimSuffix(favored[len("infra/"):], ".md"), &calls, 0)
	f.cfg.Reranker = config.RerankerConfig{Provider: "openai_compat", Endpoint: ts.URL}
	res, warn, err := search.Query(context.Background(), f.st, f.cfg, f.active, "cluster postgres backup", search.Options{TopK: 3})
	if err != nil || warn != "" {
		t.Fatalf("query failed: %v warn=%q", err, warn)
	}
	if calls.Load() != 1 {
		t.Fatalf("near-tie must call the reranker once, got %d", calls.Load())
	}
	if res[0].Path != favored {
		t.Fatalf("position-aware blend must promote %s on a tie, got %v", favored, paths(res))
	}
}

func TestRerankSkippedOnConfidentMargin(t *testing.T) {
	notes := map[string]string{
		"infra/hetzner.md": "---\nstatus: active\nupdated: 2026-11-01\n---\n# Hetzner\nServer Hetzner AX52 a Falkenstein con Coolify e Tailscale.\n",
		"infra/misc.md":    "---\nstatus: active\nupdated: 2026-11-01\n---\n# Misc\nAppunti vari su Tailscale.\n",
	}
	f := setup(t, "none", notes)
	var calls atomic.Int32
	ts := rerankServer(t, "Misc", &calls, 0)
	f.cfg.Reranker = config.RerankerConfig{Provider: "openai_compat", Endpoint: ts.URL}
	res := f.q(t, "server hetzner falkenstein coolify", search.Options{TopK: 3})
	if calls.Load() != 0 {
		t.Fatalf("confident lexical top1 on a BM25-only install must skip the reranker, got %d calls", calls.Load())
	}
	if len(res) == 0 || res[0].Path != "infra/hetzner.md" {
		t.Fatalf("unexpected ranking %v", paths(res))
	}
}

func TestRerankFailureKeepsRetrievalRanking(t *testing.T) {
	f := setup(t, "none", tieNotes)
	base := f.q(t, "cluster postgres backup", search.Options{TopK: 3, NoRerank: true})
	var calls atomic.Int32
	ts := rerankServer(t, "", &calls, http.StatusServiceUnavailable)
	f.cfg.Reranker = config.RerankerConfig{Provider: "openai_compat", Endpoint: ts.URL}
	res, warn, err := search.Query(context.Background(), f.st, f.cfg, f.active, "cluster postgres backup", search.Options{TopK: 3})
	if err != nil {
		t.Fatalf("reranker failure must never fail search: %v", err)
	}
	if calls.Load() != 1 || !strings.Contains(warn, "reranker unavailable") {
		t.Fatalf("expected degradation warning, calls=%d warn=%q", calls.Load(), warn)
	}
	if strings.Join(paths(res), ",") != strings.Join(paths(base), ",") {
		t.Fatalf("ranking changed on failure: %v vs %v", paths(res), paths(base))
	}
	// Monolingual EN+ZH reranker is refused with a warning, search still works.
	f.cfg.Reranker = config.RerankerConfig{Provider: "openai_compat", Endpoint: ts.URL, Model: "@cf/baai/bge-reranker-base"}
	res, warn, err = search.Query(context.Background(), f.st, f.cfg, f.active, "cluster postgres backup", search.Options{TopK: 3})
	if err != nil || len(res) != 3 || !strings.Contains(warn, "EN+ZH") {
		t.Fatalf("expected bge-reranker-base guard warning, got err=%v warn=%q", err, warn)
	}
}
