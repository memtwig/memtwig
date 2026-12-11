package curator_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/curator"
	"github.com/memtwig/memtwig/internal/episodic"
)

func fakeLLM(t *testing.T) (*httptest.Server, config.LLMConfig) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"summary\":\"curator pair summary\"}"}}]}`))
	}))
	t.Cleanup(srv.Close)
	return srv, config.LLMConfig{Provider: "openai", Endpoint: srv.URL, Model: "test-model", TimeoutMS: 5000}
}

func TestCompressEpisodesWithLLM(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 4; i++ {
		if _, err := episodic.Add(root, "default", "2026-01-01", "curator episode text"); err != nil {
			t.Fatal(err)
		}
	}
	_, llmCfg := fakeLLM(t)

	res, err := curator.CompressEpisodesWithLLM(context.Background(), root, "default", llmCfg, 2)
	if err != nil {
		t.Fatal(err)
	}
	if res.Compressed != 2 {
		t.Fatalf("compressed=%d want 2 (two raw pairs bottom-up)", res.Compressed)
	}
	for _, n := range res.Nodes {
		if n.Summary != "curator pair summary" {
			t.Fatalf("node summary=%q", n.Summary)
		}
	}
	st, err := episodic.LoadState(root, "default")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := st.SummaryFor(0, 2); !ok {
		t.Fatal("[0,2) summary not persisted")
	}
	if _, ok := st.SummaryFor(2, 4); !ok {
		t.Fatal("[2,4) summary not persisted")
	}
}

func TestCompressEpisodesAcrossScopesEmptyVault(t *testing.T) {
	// No scopes: zero compressed and no provider error even with none.
	rep, err := curator.CompressEpisodesAcrossScopes(context.Background(), t.TempDir(), config.LLMConfig{Provider: "none"}, 4)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Compressed != 0 || len(rep.Scopes) != 0 {
		t.Fatalf("rep=%+v", rep)
	}
}

func TestChatCompleteDisabledProvider(t *testing.T) {
	if _, err := curator.ChatComplete(context.Background(), config.LLMConfig{Provider: "none"}, "sys", "prompt"); err == nil {
		t.Fatal("disabled provider accepted")
	}
}
