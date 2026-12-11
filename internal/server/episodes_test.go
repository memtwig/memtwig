package server_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/memtwig/memtwig/internal/audit"
	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/index"
	"github.com/memtwig/memtwig/internal/server"
)

func newEpisodesTestServer(t *testing.T) (string, string, string) {
	t.Helper()
	tmp := t.TempDir()
	direct := filepath.Join(tmp, "direct")
	org := filepath.Join(tmp, "org")
	for _, d := range []string{direct, org} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Default()
	cfg.Vaults["direct"] = config.VaultConfig{Path: direct, Kind: "personal", DefaultWrite: "direct"}
	cfg.Vaults["org"] = config.VaultConfig{Path: org, Kind: "org", DefaultWrite: "propose"}
	cfg.Server.Tokens = []config.TokenPolicy{
		{Name: "reader", Token: "tok-read", Role: "reader", Vaults: []string{"direct"}},
		{Name: "writer", Token: "tok-write", Role: "writer", Vaults: []string{"direct", "org"}},
		{Name: "admin", Token: "tok-admin", Role: "admin", Vaults: []string{"*"}},
	}
	st, err := index.Open(filepath.Join(tmp, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.RebuildOrUpdate(context.Background(), cfg, true); err != nil {
		t.Fatal(err)
	}
	srv := &server.Server{Cfg: cfg, Store: st, Audit: audit.New(filepath.Join(tmp, "audit.jsonl")), Version: "test"}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts.URL, direct, org
}

func episodesDo(t *testing.T, method, url, token, body string) (int, []byte) {
	t.Helper()
	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}
	req, _ := http.NewRequest(method, url, rdr)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func episodesJSON(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("bad json %q: %v", b, err)
	}
	return m
}

func TestStudioEpisodesEndpointsAndRBAC(t *testing.T) {
	base, _, _ := newEpisodesTestServer(t)

	// Unauthenticated -> 401.
	if code, _ := episodesDo(t, http.MethodGet, base+"/api/v1/episodes", "", ""); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated episodes: got %d, want 401", code)
	}

	// Reader sees only its vault in the allowed list, empty timeline.
	code, b := episodesDo(t, http.MethodGet, base+"/api/v1/episodes?vault=direct", "tok-read", "")
	if code != http.StatusOK {
		t.Fatalf("reader timeline: %d %s", code, b)
	}
	m := episodesJSON(t, b)
	if m["total"] != float64(0) || m["vault"] != "direct" {
		t.Fatalf("empty timeline: %+v", m)
	}
	if vaults, _ := m["vaults"].([]any); len(vaults) != 1 || vaults[0] != "direct" {
		t.Fatalf("reader vaults must be scoped to direct: %+v", m["vaults"])
	}
	if spans, _ := m["spans"].([]any); len(spans) != 0 {
		t.Fatalf("empty spans expected: %+v", m["spans"])
	}

	// Reader cannot leave its vault scope, nor write.
	if code, _ := episodesDo(t, http.MethodGet, base+"/api/v1/episodes?vault=org", "tok-read", ""); code != http.StatusForbidden {
		t.Fatalf("reader cross-vault timeline: got %d, want 403", code)
	}
	if code, _ := episodesDo(t, http.MethodPost, base+"/api/v1/episodes", "tok-read", `{"vault":"direct","text":"reader must not write"}`); code != http.StatusForbidden {
		t.Fatalf("reader add: got %d, want 403", code)
	}
	if code, _ := episodesDo(t, http.MethodPost, base+"/api/v1/episodes/compress", "tok-read", `{"vault":"direct","start":0,"end":2,"summary":"x"}`); code != http.StatusForbidden {
		t.Fatalf("reader compress: got %d, want 403", code)
	}

	// Writer adds two episodes; the second closes pending block [0,2).
	code, b = episodesDo(t, http.MethodPost, base+"/api/v1/episodes", "tok-write", `{"vault":"direct","date":"2026-12-01","text":"Studio deploys on Friday"}`)
	if code != http.StatusCreated {
		t.Fatalf("writer add 1: %d %s", code, b)
	}
	m = episodesJSON(t, b)
	if ep, _ := m["episode"].(map[string]any); ep["idx"] != float64(0) || m["pending"] != nil {
		t.Fatalf("add 1 payload: %+v", m)
	}
	// No vault in body: primary allowed vault (direct, sorted first) wins.
	code, b = episodesDo(t, http.MethodPost, base+"/api/v1/episodes", "tok-write", `{"text":"Cache warmup restarted"}`)
	if code != http.StatusCreated {
		t.Fatalf("writer add 2: %d %s", code, b)
	}
	m = episodesJSON(t, b)
	pending, _ := m["pending"].(map[string]any)
	if pending == nil || pending["start"] != float64(0) || pending["end"] != float64(2) {
		t.Fatalf("add 2 pending block: %+v", m)
	}
	if inputs, _ := pending["inputs"].([]any); len(inputs) != 2 {
		t.Fatalf("pending inputs: %+v", pending)
	}
	if m["vault"] != "direct" {
		t.Fatalf("default vault must be direct: %+v", m)
	}

	// Reader timeline now shows both episodes and the pending block.
	code, b = episodesDo(t, http.MethodGet, base+"/api/v1/episodes?vault=direct&budget=20", "tok-read", "")
	if code != http.StatusOK {
		t.Fatalf("reader timeline 2: %d %s", code, b)
	}
	m = episodesJSON(t, b)
	if m["total"] != float64(2) || m["pending_count"] != float64(1) {
		t.Fatalf("timeline after adds: %+v", m)
	}
	if scopes, _ := m["scopes"].([]any); len(scopes) != 1 || scopes[0] != "default" {
		t.Fatalf("timeline scopes: %+v", m["scopes"])
	}

	// Zoom [0,2) -> two leaf spans.
	code, b = episodesDo(t, http.MethodGet, base+"/api/v1/episodes/zoom?vault=direct&start=0&end=2", "tok-read", "")
	if code != http.StatusOK {
		t.Fatalf("zoom: %d %s", code, b)
	}
	m = episodesJSON(t, b)
	spans, _ := m["spans"].([]any)
	if len(spans) != 2 {
		t.Fatalf("zoom spans: %+v", m["spans"])
	}
	if code, _ := episodesDo(t, http.MethodGet, base+"/api/v1/episodes/zoom?vault=direct&start=0", "tok-read", ""); code != http.StatusBadRequest {
		t.Fatalf("zoom without end: got %d, want 400", code)
	}

	// Writer compresses [0,2), then forgets it.
	code, b = episodesDo(t, http.MethodPost, base+"/api/v1/episodes/compress", "tok-write", `{"vault":"direct","start":0,"end":2,"summary":"Friday deploy and cache warmup"}`)
	if code != http.StatusOK {
		t.Fatalf("compress: %d %s", code, b)
	}
	m = episodesJSON(t, b)
	if node, _ := m["node"].(map[string]any); node["summary"] != "Friday deploy and cache warmup" {
		t.Fatalf("compress node: %+v", node)
	}
	code, b = episodesDo(t, http.MethodPost, base+"/api/v1/episodes/forget", "tok-write", `{"vault":"direct","start":0,"end":2}`)
	if code != http.StatusOK {
		t.Fatalf("forget: %d %s", code, b)
	}
	m = episodesJSON(t, b)
	if inv, _ := m["invalidated"].([]any); len(inv) != 1 {
		t.Fatalf("forget invalidated: %+v", m["invalidated"])
	}

	// Propose vault refuses writes with 409.
	if code, b := episodesDo(t, http.MethodPost, base+"/api/v1/episodes", "tok-write", `{"vault":"org","text":"propose vault episode"}`); code != http.StatusConflict {
		t.Fatalf("propose vault add: got %d, want 409 (%s)", code, b)
	}

	// Validation: bad scope, overlong text, non-dyadic range -> 400.
	if code, _ := episodesDo(t, http.MethodPost, base+"/api/v1/episodes", "tok-write", `{"vault":"direct","scope":"bad scope!","text":"x"}`); code != http.StatusBadRequest {
		t.Fatalf("bad scope: got %d, want 400", code)
	}
	long := strings.Repeat("x", 281)
	if code, _ := episodesDo(t, http.MethodPost, base+"/api/v1/episodes", "tok-write", `{"vault":"direct","text":"`+long+`"}`); code != http.StatusBadRequest {
		t.Fatalf("overlong text: got %d, want 400", code)
	}
	if code, _ := episodesDo(t, http.MethodPost, base+"/api/v1/episodes/compress", "tok-write", `{"vault":"direct","start":1,"end":3,"summary":"not dyadic"}`); code != http.StatusBadRequest {
		t.Fatalf("non-dyadic compress: got %d, want 400", code)
	}

	// Audit log records the three mutating episode actions.
	code, b = episodesDo(t, http.MethodGet, base+"/api/v1/audit?n=50", "tok-admin", "")
	if code != http.StatusOK {
		t.Fatalf("audit: %d %s", code, b)
	}
	var audResp struct {
		Events []audit.Event `json:"events"`
	}
	if err := json.Unmarshal(b, &audResp); err != nil {
		t.Fatal(err)
	}
	actions := map[string]bool{}
	for _, ev := range audResp.Events {
		actions[ev.Action] = true
	}
	for _, want := range []string{"episode_add", "episode_compress", "episode_forget"} {
		if !actions[want] {
			t.Fatalf("audit missing %s: %v", want, actions)
		}
	}
}
