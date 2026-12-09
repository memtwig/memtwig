package curator

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/memtwig/memtwig/internal/config"
)

type llmCaptureTransport struct {
	url    string
	header http.Header
	body   []byte
	reply  string
}

func (c *llmCaptureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	raw, _ := io.ReadAll(req.Body)
	c.url = req.URL.String()
	c.header = req.Header.Clone()
	c.body = raw
	payload, _ := json.Marshal(map[string]any{
		"choices": []map[string]any{
			{"message": map[string]string{"content": c.reply}},
		},
	})
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(string(payload))),
		Request:    req,
	}, nil
}

func TestChatJSONGeminiDefaults(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "gemini-test-key")
	for _, provider := range []string{"gemini", "google"} {
		t.Run(provider, func(t *testing.T) {
			capture := &llmCaptureTransport{reply: `{"ok":true}`}
			client := &http.Client{Transport: capture}
			// No Endpoint, Model or APIKeyEnv: all three must resolve to the
			// Gemini defaults (endpoint, gemini-2.5-flash-lite, GEMINI_API_KEY).
			cfg := config.LLMConfig{Provider: provider}
			got, err := chatJSON(context.Background(), client, cfg, "system", "prompt")
			if err != nil {
				t.Fatal(err)
			}
			if got != `{"ok":true}` {
				t.Fatalf("content = %q", got)
			}
			wantURL := "https://generativelanguage.googleapis.com/v1beta/openai/chat/completions"
			if capture.url != wantURL {
				t.Fatalf("endpoint = %q, want %q", capture.url, wantURL)
			}
			if auth := capture.header.Get("Authorization"); auth != "Bearer gemini-test-key" {
				t.Fatalf("Authorization = %q, want Bearer from GEMINI_API_KEY", auth)
			}
			var body map[string]any
			if err := json.Unmarshal(capture.body, &body); err != nil {
				t.Fatalf("decode captured request: %v", err)
			}
			if body["model"] != "gemini-2.5-flash-lite" {
				t.Fatalf("model = %v, want gemini-2.5-flash-lite", body["model"])
			}
			rf, _ := body["response_format"].(map[string]any)
			if rf["type"] != "json_object" {
				t.Fatalf("response_format = %v, want json_object", body["response_format"])
			}
			if body["temperature"] != float64(0) {
				t.Fatalf("temperature = %v, want 0", body["temperature"])
			}
		})
	}
}

func TestChatJSONStripsFencesAndProse(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply string
		want  string
	}{
		{name: "plain", reply: `{"a":1}`, want: `{"a":1}`},
		{name: "fenced", reply: "```json\n{\"a\":1}\n```", want: `{"a":1}`},
		{name: "prose", reply: `Sure, here it is: {"a":1} -- done`, want: `{"a":1}`},
		{name: "prose and fenced", reply: "Result:\n```json\n{\"a\":1}\n```\nDone.", want: `{"a":1}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			capture := &llmCaptureTransport{reply: tc.reply}
			client := &http.Client{Transport: capture}
			cfg := config.LLMConfig{Provider: "openai", Endpoint: "http://llm.invalid/chat", Model: "m"}
			got, err := chatJSON(context.Background(), client, cfg, "system", "prompt")
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want || !json.Valid([]byte(got)) {
				t.Fatalf("content = %q, want valid JSON %q", got, tc.want)
			}
		})
	}
}

func TestChatJSONOllamaOmitsResponseFormat(t *testing.T) {
	capture := &llmCaptureTransport{reply: `{"ok":true}`}
	client := &http.Client{Transport: capture}
	cfg := config.LLMConfig{Provider: "ollama", Endpoint: "http://llm.invalid/chat", Model: "llama3.2"}
	if _, err := chatJSON(context.Background(), client, cfg, "system", "prompt"); err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err := json.Unmarshal(capture.body, &body); err != nil {
		t.Fatal(err)
	}
	if _, ok := body["response_format"]; ok {
		t.Fatalf("ollama request must not carry response_format: %s", capture.body)
	}
}
