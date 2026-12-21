package embed

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/memtwig/memtwig/internal/config"
)

func TestCloudProviderDoesNotLeakOllamaEndpoint(t *testing.T) {
	cfg := config.Default()
	cfg.Embeddings.Provider = "cloudflare"
	cfg.Embeddings.AccountID = "acct-123"
	t.Setenv("CLOUDFLARE_API_TOKEN", "tok-test")
	p := New(cfg.Embeddings)
	cp, ok := p.(*cloudflareProvider)
	if !ok {
		t.Fatalf("expected *cloudflareProvider, got %T", p)
	}
	if !strings.Contains(cp.endpoint, "api.cloudflare.com/client/v4/accounts/acct-123/ai/run/@cf/qwen/qwen3-embedding-0.6b") {
		t.Fatalf("unexpected cloudflare endpoint: %q", cp.endpoint)
	}
}

func TestOpenAIProviderRespectsDataIndexAndMRL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// Out-of-order indices with 4D vectors that should be MRL-truncated to 2D.
		_, _ = w.Write([]byte(`{"data":[{"index":1,"embedding":[0,1,0,0]},{"index":0,"embedding":[1,0,0,0]}]}`))
	}))
	defer srv.Close()

	t.Setenv("OPENAI_API_KEY", "test-key")
	p := New(config.EmbeddingsConfig{
		Provider:   "openai",
		Endpoint:   srv.URL,
		Model:      "Qwen/Qwen3-Embedding-0.6B",
		Dimensions: 2,
		TimeoutMS:  5000,
	})
	vecs, err := p.Embed(context.Background(), []string{"first", "second"})
	if err != nil {
		t.Fatalf("Embed failed: %v", err)
	}
	if len(vecs) != 2 || len(vecs[0]) != 2 || len(vecs[1]) != 2 {
		t.Fatalf("expected 2x2D vectors, got %+v", vecs)
	}
	if vecs[0][0] < 0.99 || vecs[1][1] < 0.99 {
		t.Fatalf("out-of-order index mapping failed: %+v", vecs)
	}
}
