package server_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/memtwig/memtwig/internal/audit"
	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/episodic"
	"github.com/memtwig/memtwig/internal/index"
	"github.com/memtwig/memtwig/internal/server"
)

// newEpisodesScopedTestServer builds a Studio server whose writer token is
// restricted to persona/** (no .episodes/ access) for P0-1.
func newEpisodesScopedTestServer(t *testing.T) (string, string) {
	t.Helper()
	tmp := t.TempDir()
	direct := filepath.Join(tmp, "direct")
	if err := os.MkdirAll(direct, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Vaults["direct"] = config.VaultConfig{Path: direct, Kind: "personal", DefaultWrite: "direct"}
	cfg.Server.Tokens = []config.TokenPolicy{
		{Name: "scoped", Token: "tok-scoped", Role: "writer", Vaults: []string{"direct"}, PathGlobs: []string{"persona/**"}},
		{Name: "writer", Token: "tok-write", Role: "writer", Vaults: []string{"direct"}},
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
	return ts.URL, direct
}

// P0-1 (REST): a PathGlobs-restricted token can neither name a vault for
// episodes nor win automatic resolution.
func TestStudioEpisodesPathGlobsRBAC(t *testing.T) {
	base, direct := newEpisodesScopedTestServer(t)

	if code, b := episodesDo(t, http.MethodGet, base+"/api/v1/episodes?vault=direct", "tok-scoped", ""); code != http.StatusForbidden || !strings.Contains(string(b), ".episodes") {
		t.Fatalf("scoped explicit timeline: got %d %s, want 403 .episodes", code, b)
	}
	if code, b := episodesDo(t, http.MethodGet, base+"/api/v1/episodes", "tok-scoped", ""); code != http.StatusForbidden {
		t.Fatalf("scoped unnamed timeline: got %d %s, want 403", code, b)
	}
	if code, _ := episodesDo(t, http.MethodPost, base+"/api/v1/episodes", "tok-scoped", `{"vault":"direct","text":"must not land"}`); code != http.StatusForbidden {
		t.Fatalf("scoped add: got %d, want 403", code)
	}
	if _, err := os.Stat(filepath.Join(direct, ".episodes", "default.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("scoped token wrote episodes (stat err=%v)", err)
	}

}

// P0-2 (REST): secret scan on add/compress. P0-4: MaxBytesReader on POSTs.
// P2-13: budget cap. P0-3: note GET/PUT refuse dot paths.
func TestStudioEpisodesSecretScanMaxBytesBudgetAndDotPaths(t *testing.T) {
	base, direct, _ := newEpisodesTestServer(t)
	secret := "ghp_123456789012345678901234567890123456"

	// Secret scan: add refused, nothing stored.
	code, b := episodesDo(t, http.MethodPost, base+"/api/v1/episodes", "tok-write", `{"vault":"direct","text":"deploy token `+secret+`"}`)
	if code != http.StatusBadRequest || !strings.Contains(string(b), "secret") {
		t.Fatalf("add with secret: got %d %s, want 400 secret", code, b)
	}
	if strings.Contains(string(b), secret) {
		t.Fatalf("secret rejection echoed the value: %s", b)
	}
	if _, err := os.Stat(filepath.Join(direct, ".episodes", "default.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("secret episode was stored (stat err=%v)", err)
	}

	// Two clean episodes, secret compress refused.
	for _, txt := range []string{"clean studio episode one", "clean studio episode two"} {
		if code, b := episodesDo(t, http.MethodPost, base+"/api/v1/episodes", "tok-write", `{"vault":"direct","text":"`+txt+`"}`); code != http.StatusCreated {
			t.Fatalf("clean add: %d %s", code, b)
		}
	}
	code, b = episodesDo(t, http.MethodPost, base+"/api/v1/episodes/compress", "tok-write", `{"vault":"direct","start":0,"end":2,"summary":"pair sk-ant-abcdefghijklmnopqrstuv"}`)
	if code != http.StatusBadRequest || !strings.Contains(string(b), "secret") {
		t.Fatalf("compress with secret: got %d %s, want 400 secret", code, b)
	}

	// MaxBytesReader: a body padded past 16 KiB with an ignored field is
	// rejected at decode time and stores nothing (total stays 2).
	padded := `{"vault":"direct","text":"padded episode must not land","pad":"` + strings.Repeat("x", 20*1024) + `"}`
	if code, b := episodesDo(t, http.MethodPost, base+"/api/v1/episodes", "tok-write", padded); code == http.StatusCreated {
		t.Fatalf("oversized padded body must not succeed: %d %s", code, b)
	}
	code, b = episodesDo(t, http.MethodGet, base+"/api/v1/episodes?vault=direct", "tok-read", "")
	if code != http.StatusOK {
		t.Fatalf("timeline after padded post: %d %s", code, b)
	}
	if m := episodesJSON(t, b); m["total"] != float64(2) {
		t.Fatalf("padded body stored an episode: %+v", m)
	}

	// Budget cap (P2-13).
	code, b = episodesDo(t, http.MethodGet, base+"/api/v1/episodes?vault=direct&budget=99999", "tok-read", "")
	if code != http.StatusOK {
		t.Fatalf("budget timeline: %d %s", code, b)
	}
	if m := episodesJSON(t, b); m["budget"] != float64(episodic.MaxBudget) {
		t.Fatalf("budget=%v want %d", m["budget"], episodic.MaxBudget)
	}

	// Dot-path note endpoints refuse .episodes/ (GET + PUT) with a redirect
	// to the episodic endpoints, and the log stays intact.
	epRel := ".episodes/default.jsonl"
	code, b = episodesDo(t, http.MethodGet, base+"/api/v1/note?vault=direct&path="+epRel, "tok-write", "")
	if code != http.StatusBadRequest || !strings.Contains(string(b), "episodes") {
		t.Fatalf("GET note .episodes: got %d %s, want 400 redirect", code, b)
	}
	before, err := os.ReadFile(filepath.Join(direct, ".episodes", "default.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	code, b = episodesDo(t, http.MethodPut, base+"/api/v1/note", "tok-write", `{"vault":"direct","path":".episodes/default.jsonl","content":"corrupted"}`)
	if code != http.StatusBadRequest || !strings.Contains(string(b), "episodes") {
		t.Fatalf("PUT note .episodes: got %d %s, want 400 redirect", code, b)
	}
	after, err := os.ReadFile(filepath.Join(direct, ".episodes", "default.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatalf("episode log corrupted via PUT /api/v1/note")
	}
	// Nested dot segment is refused too.
	if code, _ := episodesDo(t, http.MethodPut, base+"/api/v1/note", "tok-write", `{"vault":"direct","path":"projects/.hidden/evil.md","content":"x"}`); code != http.StatusBadRequest {
		t.Fatalf("PUT nested dot path: got %d, want 400", code)
	}
}
