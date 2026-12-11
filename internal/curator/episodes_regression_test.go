package curator_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/curator"
	"github.com/memtwig/memtwig/internal/episodic"
)

// P1-9: an over-280-byte LLM summary is truncated UTF-8-safely by the curator
// summarizer instead of failing episodic validation.
func TestCuratorCompressTruncatesLongLLMSummary(t *testing.T) {
	long := strings.Repeat("café summary word ", 60)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		content, _ := json.Marshal(map[string]string{"summary": long})
		resp, _ := json.Marshal(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"content": string(content)}}},
		})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(resp)
	}))
	t.Cleanup(srv.Close)
	llmCfg := config.LLMConfig{Provider: "openai", Endpoint: srv.URL, Model: "test-model", TimeoutMS: 5000}

	root := t.TempDir()
	for i := 0; i < 2; i++ {
		if _, err := episodic.Add(root, "default", "2026-01-01", "curator truncation probe episode"); err != nil {
			t.Fatal(err)
		}
	}
	res, err := curator.CompressEpisodesWithLLM(context.Background(), root, "default", llmCfg, 1)
	if err != nil {
		t.Fatalf("CompressEpisodesWithLLM: %v", err)
	}
	if res.Compressed != 1 || len(res.Nodes) != 1 {
		t.Fatalf("compressed=%d nodes=%v", res.Compressed, res.Nodes)
	}
	sum := res.Nodes[0].Summary
	if len(sum) > episodic.MaxEpisodeBytes || !utf8.ValidString(sum) {
		t.Fatalf("summary len=%d valid=%v %q", len(sum), utf8.ValidString(sum), sum)
	}
}
