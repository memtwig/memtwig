package rerank_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/rerank"
)

func TestNewDisabledAndGuards(t *testing.T) {
	for _, p := range []string{"", "none", " NONE "} {
		rr, err := rerank.New(config.RerankerConfig{Provider: p})
		if rr != nil || err != nil {
			t.Fatalf("provider %q: expected disabled reranker, got %v %v", p, rr, err)
		}
	}
	// EN+ZH-only bge-reranker-base is refused (it would degrade Italian recall).
	for _, m := range []string{"@cf/baai/bge-reranker-base", "BAAI/bge-reranker-base"} {
		_, err := rerank.New(config.RerankerConfig{Provider: "openai_compat", Endpoint: "http://x", Model: m})
		if !errors.Is(err, rerank.ErrMonolingualModel) {
			t.Fatalf("model %q: expected ErrMonolingualModel, got %v", m, err)
		}
	}
	if rerank.IsMonolingualModel("BAAI/bge-reranker-v2-m3") {
		t.Fatal("bge-reranker-v2-m3 is multilingual and must not be refused")
	}
	t.Setenv("MEMTWIG_TEST_NOKEY", "")
	if _, err := rerank.New(config.RerankerConfig{Provider: "deepinfra", APIKeyEnv: "MEMTWIG_TEST_NOKEY"}); !errors.Is(err, rerank.ErrMissingAPIKey) {
		t.Fatalf("expected ErrMissingAPIKey, got %v", err)
	}
	if _, err := rerank.New(config.RerankerConfig{Provider: "openai_compat"}); err == nil {
		t.Fatal("openai_compat without endpoint must error")
	}
	if _, err := rerank.New(config.RerankerConfig{Provider: "bogus", Endpoint: "http://x"}); err == nil {
		t.Fatal("unknown provider must error")
	}
}

func TestConfigDefaults(t *testing.T) {
	var c config.RerankerConfig
	if c.Enabled() || c.EffectiveModel() != "Qwen/Qwen3-Reranker-0.6B" || c.EffectiveTimeoutMS() != 1500 ||
		c.EffectiveTopN() != 20 || c.EffectiveMarginSkip() != 0.22 {
		t.Fatalf("unexpected reranker defaults: %+v", c)
	}
	var h config.HookConfig
	if !h.L0MapEnabled() || h.EffectiveMaxInjectTokens() != 450 || h.EffectiveDedupTurns() != 8 {
		t.Fatalf("unexpected hook defaults: %+v", h)
	}
}

func TestDeepInfraQwen3Client(t *testing.T) {
	var gotPath, gotAuth string
	var gotBody map[string]any
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &gotBody)
		_, _ = w.Write([]byte(`{"scores":[0.1,0.9,0.4]}`))
	}))
	defer ts.Close()
	t.Setenv("MEMTWIG_TEST_DI_KEY", "sk-test")
	rr, err := rerank.New(config.RerankerConfig{Provider: "deepinfra", Endpoint: ts.URL + "/v1/inference", APIKeyEnv: "MEMTWIG_TEST_DI_KEY"})
	if err != nil {
		t.Fatal(err)
	}
	scores, err := rr.Rerank(context.Background(), "dove gira il server?", []string{"a", "b", "c"})
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/v1/inference/Qwen/Qwen3-Reranker-0.6B" || gotAuth != "Bearer sk-test" {
		t.Fatalf("unexpected request path=%q auth=%q", gotPath, gotAuth)
	}
	if q, _ := gotBody["queries"].([]any); len(q) != 1 || q[0] != "dove gira il server?" {
		t.Fatalf("unexpected body %v", gotBody)
	}
	if len(scores) != 3 || scores[1] != 0.9 {
		t.Fatalf("unexpected scores %v", scores)
	}
	if !strings.Contains(rr.Name(), "Qwen3-Reranker-0.6B") {
		t.Fatalf("unexpected name %q", rr.Name())
	}
}

func TestJinaCompatClientAlignsShuffledResults(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model     string   `json:"model"`
			Query     string   `json:"query"`
			Documents []string `json:"documents"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Model != "jina-reranker-v2-base-multilingual" || len(body.Documents) != 3 {
			http.Error(w, "bad", 400)
			return
		}
		// Sorted by relevance, document 1 omitted (top_n truncation).
		_, _ = w.Write([]byte(`{"results":[{"index":2,"relevance_score":0.8},{"index":0,"relevance_score":0.3}]}`))
	}))
	defer ts.Close()
	t.Setenv("MEMTWIG_TEST_JINA", "jk")
	rr, err := rerank.New(config.RerankerConfig{Provider: "jina", Endpoint: ts.URL, APIKeyEnv: "MEMTWIG_TEST_JINA"})
	if err != nil {
		t.Fatal(err)
	}
	scores, err := rr.Rerank(context.Background(), "q", []string{"a", "b", "c"})
	if err != nil {
		t.Fatal(err)
	}
	if scores[0] != 0.3 || scores[1] != 0.3 || scores[2] != 0.8 {
		t.Fatalf("misaligned scores %v", scores)
	}
}

func TestHTTPErrorAndTimeoutAreErrorsNotPanics(t *testing.T) {
	fail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer fail.Close()
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(300 * time.Millisecond):
		case <-r.Context().Done():
		}
	}))
	defer slow.Close()
	rr, _ := rerank.New(config.RerankerConfig{Provider: "openai_compat", Endpoint: fail.URL})
	if _, err := rr.Rerank(context.Background(), "q", []string{"a"}); err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("expected http 500 error, got %v", err)
	}
	rr, _ = rerank.New(config.RerankerConfig{Provider: "openai_compat", Endpoint: slow.URL, TimeoutMS: 50})
	start := time.Now()
	_, err := rr.Rerank(context.Background(), "q", []string{"a"})
	if err == nil || time.Since(start) > 250*time.Millisecond {
		t.Fatalf("expected fast timeout error, got %v after %s", err, time.Since(start))
	}
	if strings.Contains(err.Error(), slow.URL) {
		t.Fatalf("endpoint leaked in error: %v", err)
	}
}

func TestBlendPositionAwareWeights(t *testing.T) {
	for rank, want := range map[int]float64{0: 0.75, 2: 0.75, 3: 0.60, 9: 0.60, 10: 0.40, 19: 0.40} {
		if got := rerank.RetrievalWeight(rank); got != want {
			t.Fatalf("rank %d: weight %v, want %v", rank, got, want)
		}
	}
	retr := []float64{1, 0.98, 0.5, 0.4}
	rr := []float64{0, 1, 0, 1}
	b := rerank.Blend(retr, rr)
	if math.Abs(b[0]-0.75) > 1e-9 || math.Abs(b[1]-(0.75*0.98+0.25)) > 1e-9 || math.Abs(b[3]-(0.6*0.4+0.4)) > 1e-9 {
		t.Fatalf("unexpected blend %v", b)
	}
	if !(b[1] > b[0]) {
		t.Fatal("a confident reranker must be able to swap a near-tie at the top")
	}
	n := rerank.Normalize([]float64{-2, 0, 3})
	if !(n[0] < n[1] && n[1] < n[2]) || n[1] != 0.5 {
		t.Fatalf("logits must be squashed monotonically: %v", n)
	}
	p := rerank.Normalize([]float64{0.2, 0.9})
	if p[0] != 0.2 || p[1] != 0.9 {
		t.Fatalf("probabilities must pass through: %v", p)
	}
}

func TestGateFastPathSkip(t *testing.T) {
	cases := []struct {
		name string
		g    rerank.Gate
		skip bool
	}{
		{"single candidate", rerank.Gate{Candidates: 1}, true},
		{"confident hybrid", rerank.Gate{Candidates: 5, Top1: 1, Top2: 0.7, Top1Lexical: true, Top1Dense: true, MarginSkip: 0.22}, true},
		{"confident lexical-only but dense available", rerank.Gate{Candidates: 5, Top1: 1, Top2: 0.7, Top1Lexical: true, MarginSkip: 0.22}, false},
		{"confident bm25-only install", rerank.Gate{Candidates: 5, Top1: 1, Top2: 0.7, Top1Lexical: true, NoDense: true, MarginSkip: 0.22}, true},
		{"ambiguous near-tie", rerank.Gate{Candidates: 5, Top1: 1, Top2: 0.95, Top1Lexical: true, Top1Dense: true, MarginSkip: 0.22}, false},
	}
	for _, c := range cases {
		if got := c.g.ShouldSkip(); got != c.skip {
			t.Fatalf("%s: ShouldSkip=%v want %v", c.name, got, c.skip)
		}
	}
}
