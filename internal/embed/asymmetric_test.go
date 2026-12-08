package embed

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/memtwig/memtwig/internal/config"
)

func b64f32(v []float32) string {
	b := make([]byte, len(v)*4)
	for i, x := range v {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(x))
	}
	return base64.StdEncoding.EncodeToString(b)
}

func TestCloudflareQwen3AsymmetricAndBatch32(t *testing.T) {
	t.Setenv("TEST_CF_TOKEN", "x")
	var docCalls, queryCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		var n int
		if d, ok := req["documents"].([]any); ok {
			docCalls++
			n = len(d)
			if n > 32 {
				t.Errorf("qwen3 batch of %d > 32", n)
			}
		} else if q, ok := req["queries"].([]any); ok {
			queryCalls++
			n = len(q)
			if s, _ := req["instruction"].(string); s == "" {
				t.Error("missing instruction on query")
			}
		} else {
			t.Errorf("unexpected payload %v", req)
		}
		if req["dimensions"] != float64(512) {
			t.Errorf("dimensions = %v, want 512 (MRL)", req["dimensions"])
		}
		data := make([][]float32, n)
		for i := range data {
			data[i] = []float32{0, 5}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"data": data}})
	}))
	defer srv.Close()
	p := New(config.EmbeddingsConfig{Provider: "cloudflare", Model: "@cf/qwen/qwen3-embedding-0.6b", Dimensions: 512, Endpoint: srv.URL, APIKeyEnv: "TEST_CF_TOKEN", TimeoutMS: 2000})
	docs := make([]EmbedDoc, 70)
	for i := range docs {
		docs[i] = EmbedDoc{Title: "T", Text: "body"}
	}
	vecs, err := EmbedDocuments(context.Background(), p, docs)
	if err != nil || len(vecs) != 70 || docCalls != 3 {
		t.Fatalf("docs: err=%v len=%d calls=%d", err, len(vecs), docCalls)
	}
	q, err := EmbedQuery(context.Background(), p, "dove gira il deploy?")
	if err != nil || len(q) != 2 || q[1] != 1 || queryCalls != 1 {
		t.Fatalf("query: %v %v %d", q, err, queryCalls)
	}
}

func TestCloudflareEmbeddingGemmaBase64Prompts(t *testing.T) {
	t.Setenv("TEST_CF_TOKEN", "x")
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Text       []string `json:"text"`
			Dimensions int      `json:"dimensions"`
			Encoding   string   `json:"encoding_format"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Encoding != "base64" || req.Dimensions != 256 {
			t.Errorf("payload %+v", req)
		}
		seen = append(seen, req.Text...)
		data := make([]string, len(req.Text))
		long := make([]float32, 768)
		long[0], long[1], long[300] = 3, 4, 100 // index 300 must be cut by MRL truncation
		for i := range data {
			data[i] = b64f32(long)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"data": data}})
	}))
	defer srv.Close()
	p := New(config.EmbeddingsConfig{Provider: "cloudflare", Model: "@cf/google/embeddinggemma-2", Dimensions: 256, Endpoint: srv.URL, APIKeyEnv: "TEST_CF_TOKEN", TimeoutMS: 2000})
	vecs, err := EmbedDocuments(context.Background(), p, []EmbedDoc{{Title: "Infra", Text: "deploy su fly"}})
	if err != nil || len(vecs[0]) != 256 || math.Abs(float64(vecs[0][0]-0.6)) > 1e-5 {
		t.Fatalf("doc vec err=%v len=%d", err, len(vecs[0]))
	}
	if _, err := EmbedQuery(context.Background(), p, "deploy"); err != nil {
		t.Fatal(err)
	}
	if seen[0] != "title: Infra | text: deploy su fly" || !strings.HasPrefix(seen[1], "task: search result | query: ") {
		t.Fatalf("prompts = %q", seen)
	}
}

func TestSymmetricFallbackAndSignature(t *testing.T) {
	p := New(config.EmbeddingsConfig{Provider: "stub"})
	v, err := EmbedQuery(context.Background(), p, "hello")
	if err != nil || len(v) == 0 {
		t.Fatal(err)
	}
	if Signature("Cloudflare", "@cf/baai/bge-m3", 1024) != "cloudflare|@cf/baai/bge-m3|1024" {
		t.Fatal(Signature("Cloudflare", "@cf/baai/bge-m3", 1024))
	}
	if got := truncateMRL([]float32{1, 2, 3}, 2, "bge-m3"); len(got) != 3 {
		t.Fatal("bge-m3 must never be truncated")
	}
}
