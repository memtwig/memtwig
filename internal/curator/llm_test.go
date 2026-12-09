package curator_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/curator"
	"github.com/memtwig/memtwig/internal/proposal"
)

func TestCurateSemanticMockLLM(t *testing.T) {
	tmp := t.TempDir()
	_ = os.MkdirAll(filepath.Join(tmp, "projects"), 0o755)
	_ = os.WriteFile(filepath.Join(tmp, "projects", "acme-deploy.md"), []byte("---\nstatus: active\nupdated: 2026-11-20\n---\n# Acme Deploy\nRuns on Heroku dynos in the EU region.\n"), 0o644)
	_ = os.WriteFile(filepath.Join(tmp, "projects", "acme-infra.md"), []byte("---\nstatus: active\nupdated: 2026-11-23\n---\n# Acme Infra\nThe Acme deploy migrated from Heroku dynos to Fly.io in the EU region.\n"), 0o644)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := map[string]any{
			"choices": []map[string]any{
				{
					"message": map[string]string{
						"content": `{"has_issue": true, "issue": "Heroku vs Fly.io conflict", "suggestion": "Invalidate Heroku in acme-deploy.md"}`,
					},
				},
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer ts.Close()

	rep, err := curator.CurateSemantic(context.Background(), "acme", tmp, config.LLMConfig{
		Provider:  "openai",
		Endpoint:  ts.URL,
		Model:     "test-model",
		TimeoutMS: 5000,
	}, 4)
	if err != nil {
		t.Fatal(err)
	}
	if rep.PairsExamined != 1 || len(rep.Findings) != 1 || rep.ProposalsCreated != 1 {
		t.Fatalf("unexpected semantic report: %+v", rep)
	}
	props, err := proposal.List(tmp, false)
	if err != nil || len(props) != 1 {
		t.Fatalf("expected 1 review proposal, got %d (err=%v)", len(props), err)
	}
}

func writeSemanticLLMVault(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	_ = os.MkdirAll(filepath.Join(tmp, "projects"), 0o755)
	_ = os.WriteFile(filepath.Join(tmp, "projects", "acme-deploy.md"), []byte("---\nstatus: active\nupdated: 2026-11-20\n---\n# Acme Deploy\nRuns on Heroku dynos in the EU region.\n"), 0o644)
	_ = os.WriteFile(filepath.Join(tmp, "projects", "acme-infra.md"), []byte("---\nstatus: active\nupdated: 2026-11-23\n---\n# Acme Infra\nThe Acme deploy migrated from Heroku dynos to Fly.io in the EU region.\n"), 0o644)
	return tmp
}

func semanticLLMResponse(content string) map[string]any {
	return map[string]any{
		"choices": []map[string]any{
			{"message": map[string]string{"content": content}},
		},
	}
}

const semanticIssueJSON = `{"has_issue": true, "issue": "Heroku vs Fly.io conflict", "suggestion": "Invalidate Heroku in acme-deploy.md"}`

func TestCurateSemanticOpenRouterZDRReasoning(t *testing.T) {
	t.Setenv("MEMTWIG_TEST_OPENROUTER_KEY", "sk-or-test")
	tmp := writeSemanticLLMVault(t)

	var mu sync.Mutex
	var gotHeader http.Header
	var gotBody []byte
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		gotHeader = r.Header.Clone()
		gotBody = raw
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(semanticLLMResponse(semanticIssueJSON))
	}))
	defer ts.Close()

	rep, err := curator.CurateSemantic(context.Background(), "acme", tmp, config.LLMConfig{
		Provider:          "openrouter",
		Endpoint:          ts.URL,
		Model:             "meta/muse-ember-1.1:free",
		APIKeyEnv:         "MEMTWIG_TEST_OPENROUTER_KEY",
		TimeoutMS:         5000,
		ReasoningEffort:   "minimal",
		ZeroDataRetention: true,
	}, 4)
	if err != nil {
		t.Fatal(err)
	}
	if rep.PairsExamined != 1 || len(rep.Findings) != 1 {
		t.Fatalf("unexpected semantic report: %+v", rep)
	}

	mu.Lock()
	header, body := gotHeader, gotBody
	mu.Unlock()
	if got := header.Get("HTTP-Referer"); got != "https://memtwig.com" {
		t.Fatalf("HTTP-Referer = %q, want https://memtwig.com", got)
	}
	if got := header.Get("X-Title"); got != "memtwig" {
		t.Fatalf("X-Title = %q, want memtwig", got)
	}
	var req map[string]any
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatalf("decode captured request: %v (%s)", err, body)
	}
	if req["model"] != "meta/muse-ember-1.1:free" {
		t.Fatalf("model = %v", req["model"])
	}
	if req["temperature"] != float64(0) {
		t.Fatalf("temperature = %v, want 0", req["temperature"])
	}
	rf, _ := req["response_format"].(map[string]any)
	if rf["type"] != "json_object" {
		t.Fatalf("response_format = %v, want json_object", req["response_format"])
	}
	prov, _ := req["provider"].(map[string]any)
	if prov["data_collection"] != "deny" || prov["zdr"] != true {
		t.Fatalf("provider = %v, want data_collection=deny zdr=true", req["provider"])
	}
	reasoning, _ := req["reasoning"].(map[string]any)
	if reasoning["effort"] != "minimal" {
		t.Fatalf("reasoning = %v, want effort=minimal", req["reasoning"])
	}
}

func TestCurateSemanticHandlesProseAndFencedJSON(t *testing.T) {
	cases := []struct {
		name    string
		content string
	}{
		{name: "prose around JSON", content: "Here is the result: " + semanticIssueJSON + " Hope that helps."},
		{name: "fenced JSON", content: "```json\n" + semanticIssueJSON + "\n```"},
		{name: "prose around fenced JSON", content: "Result:\n```json\n" + semanticIssueJSON + "\n```\nDone."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := writeSemanticLLMVault(t)
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				_ = json.NewEncoder(w).Encode(semanticLLMResponse(tc.content))
			}))
			defer ts.Close()

			rep, err := curator.CurateSemantic(context.Background(), "acme", tmp, config.LLMConfig{
				Provider:  "openai",
				Endpoint:  ts.URL,
				Model:     "test-model",
				TimeoutMS: 5000,
			}, 4)
			if err != nil {
				t.Fatal(err)
			}
			if rep.PairsExamined != 1 || len(rep.Findings) != 1 {
				t.Fatalf("wrapped JSON was not parsed: %+v", rep)
			}
			if !strings.Contains(rep.Findings[0].Issue, "Heroku vs Fly.io") {
				t.Fatalf("unexpected finding: %+v", rep.Findings[0])
			}
		})
	}
}
