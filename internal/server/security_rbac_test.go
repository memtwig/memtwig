package server_test

import (
	"bytes"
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
	"github.com/memtwig/memtwig/internal/proposal"
	"github.com/memtwig/memtwig/internal/server"
)

var fakeAWSKey = "AKIA" + "IOSFODNN7EXAMPLE"

type rbacEnv struct {
	ts                       *httptest.Server
	st                       *index.Store
	orgDir, directDir, roDir string
}

func newRBACEnv(t *testing.T) rbacEnv {
	t.Helper()
	tmp := t.TempDir()
	env := rbacEnv{orgDir: filepath.Join(tmp, "org"), directDir: filepath.Join(tmp, "direct"), roDir: filepath.Join(tmp, "ro")}
	for _, d := range []string{env.orgDir, env.directDir, env.roDir} {
		for _, sub := range []string{"projects", "persona"} {
			if err := os.MkdirAll(filepath.Join(d, sub), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		_ = os.WriteFile(filepath.Join(d, "projects", "api.md"), []byte("# API\nstatus: active\nAggiornato: 2026-12-01\n- zebra service runs on Fly.io\n"), 0o644)
		_ = os.WriteFile(filepath.Join(d, "persona", "style.md"), []byte("# Style\nAggiornato: 2026-12-01\n- zebra persona secret preference\n"), 0o644)
	}
	cfg := config.Default()
	cfg.Vaults["org"] = config.VaultConfig{Path: env.orgDir, Kind: "org", DefaultWrite: "propose"}
	cfg.Vaults["direct"] = config.VaultConfig{Path: env.directDir, Kind: "org", DefaultWrite: "direct"}
	cfg.Vaults["ro"] = config.VaultConfig{Path: env.roDir, Kind: "org", DefaultWrite: "readonly"}
	cfg.Server.Tokens = []config.TokenPolicy{
		{Name: "prop", Token: "tok-prop", Role: "proposer", Vaults: []string{"*"}},
		{Name: "reader", Token: "tok-read", Role: "reader", Vaults: []string{"*"}},
		{Name: "scoped", Token: "tok-scoped", Role: "writer", Vaults: []string{"*"}, PathGlobs: []string{"projects/**"}},
		{Name: "writer", Token: "tok-writer", Role: "writer", Vaults: []string{"*"}},
	}
	st, err := index.Open(filepath.Join(tmp, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.RebuildOrUpdate(context.Background(), cfg, true); err != nil {
		t.Fatal(err)
	}
	srv := &server.Server{Cfg: cfg, Store: st, Audit: audit.New(filepath.Join(tmp, "audit.jsonl")), Version: "test"}
	env.st = st
	env.ts = httptest.NewServer(srv.Handler())
	t.Cleanup(env.ts.Close)
	return env
}

func (e rbacEnv) do(t *testing.T, method, path, token string, body any) (int, string) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, e.ts.URL+path, rdr)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(out)
}

func (e rbacEnv) mcp(t *testing.T, token, method string, params any) string {
	t.Helper()
	_, body := e.do(t, http.MethodPost, "/mcp", token, map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	return body
}

func TestMCPProposerCannotSelfApproveOverHTTP(t *testing.T) {
	e := newRBACEnv(t)
	list := e.mcp(t, "tok-prop", "tools/list", map[string]any{})
	if strings.Contains(list, `"name":"memory_proposal_decide"`) || strings.Contains(list, `"name":"memory_write"`) || !strings.Contains(list, `"name":"memory_propose"`) {
		t.Fatalf("proposer tools/list must hide decide/write: %s", list)
	}
	out := e.mcp(t, "tok-prop", "tools/call", map[string]any{"name": "memory_propose", "arguments": map[string]any{
		"vault": "org", "path": "projects/api.md", "kind": "append", "content": "- [2026-12-08 · bot] new", "reason": "r"}})
	if strings.Contains(out, `"isError":true`) {
		t.Fatalf("propose failed: %s", out)
	}
	open, _ := proposal.List(e.orgDir, false)
	if len(open) != 1 {
		t.Fatalf("expected 1 open proposal, got %d", len(open))
	}
	out = e.mcp(t, "tok-prop", "tools/call", map[string]any{"name": "memory_proposal_decide", "arguments": map[string]any{"id": open[0].ID, "action": "approve", "reason": "self"}})
	if !strings.Contains(out, `"isError":true`) || !strings.Contains(out, "forbidden") {
		t.Fatalf("self-approval must be forbidden: %s", out)
	}
	if still, _ := proposal.List(e.orgDir, false); len(still) != 1 {
		t.Fatal("proposal must still be open")
	}
	if list := e.mcp(t, "tok-read", "tools/list", map[string]any{}); strings.Contains(list, `"name":"memory_propose"`) || strings.Contains(list, `"name":"memory_decide"`) {
		t.Fatalf("reader must not see mutating tools: %s", list)
	}
}

func TestMCPPathGlobsPreservedOverHTTP(t *testing.T) {
	e := newRBACEnv(t)
	out := e.mcp(t, "tok-scoped", "tools/call", map[string]any{"name": "memory_read", "arguments": map[string]any{"vault": "direct", "path": "persona/style.md"}})
	if !strings.Contains(out, "access denied") {
		t.Fatalf("read outside PathGlobs must be denied: %s", out)
	}
	out = e.mcp(t, "tok-scoped", "tools/call", map[string]any{"name": "memory_search", "arguments": map[string]any{"query": "zebra"}})
	if strings.Contains(out, "persona/style.md") || !strings.Contains(out, "projects/api.md") {
		t.Fatalf("search must stay inside PathGlobs: %s", out)
	}
	out = e.mcp(t, "tok-scoped", "tools/call", map[string]any{"name": "memory_propose", "arguments": map[string]any{
		"vault": "org", "path": "persona/style.md", "kind": "append", "content": "- injected", "reason": "r"}})
	if !strings.Contains(out, "access denied") {
		t.Fatalf("propose outside PathGlobs must be denied: %s", out)
	}
}

func TestRESTProposalsEnforceScopeReadonlyAndSecrets(t *testing.T) {
	e := newRBACEnv(t)
	code, body := e.do(t, http.MethodPost, "/api/v1/proposals", "tok-scoped", map[string]any{"vault": "org", "path": "persona/style.md", "kind": "append", "content": "- x", "reason": "r"})
	if code != http.StatusForbidden {
		t.Fatalf("propose outside PathGlobs: want 403, got %d %s", code, body)
	}
	code, body = e.do(t, http.MethodPost, "/api/v1/proposals", "tok-writer", map[string]any{"vault": "ro", "path": "projects/api.md", "kind": "append", "content": "- x", "reason": "r"})
	if code != http.StatusForbidden {
		t.Fatalf("propose on readonly vault: want 403, got %d %s", code, body)
	}
	code, body = e.do(t, http.MethodPost, "/api/v1/proposals", "tok-writer", map[string]any{"vault": "org", "path": "projects/api.md", "kind": "append", "content": "- key " + fakeAWSKey, "reason": "r"})
	if code != http.StatusBadRequest || !strings.Contains(body, "aws_access_key") || strings.Contains(body, fakeAWSKey) {
		t.Fatalf("secret proposal: want 400 naming kind without echo, got %d %s", code, body)
	}

	persona, _, err := proposal.Add(e.orgDir, proposal.Proposal{Kind: "append", Path: "persona/style.md", Content: "- y", Reason: "r", Author: "x"})
	if err != nil {
		t.Fatal(err)
	}
	code, body = e.do(t, http.MethodPost, "/api/v1/proposals/org/"+persona.ID+"/approve", "tok-scoped", nil)
	if code != http.StatusForbidden {
		t.Fatalf("approve outside PathGlobs: want 403, got %d %s", code, body)
	}
	roProp, _, err := proposal.Add(e.roDir, proposal.Proposal{Kind: "append", Path: "projects/api.md", Content: "- z", Reason: "r", Author: "x"})
	if err != nil {
		t.Fatal(err)
	}
	code, body = e.do(t, http.MethodPost, "/api/v1/proposals/ro/"+roProp.ID+"/approve", "tok-writer", nil)
	if code != http.StatusForbidden {
		t.Fatalf("approve on readonly vault: want 403, got %d %s", code, body)
	}
	code, body = e.do(t, http.MethodPost, "/api/v1/proposals/org/"+persona.ID+"/approve", "tok-writer", nil)
	if code != http.StatusOK {
		t.Fatalf("in-scope writer approve: want 200, got %d %s", code, body)
	}
}

func TestRESTNotePutRejectsSecrets(t *testing.T) {
	e := newRBACEnv(t)
	code, body := e.do(t, http.MethodPut, "/api/v1/note", "tok-writer", map[string]any{"vault": "direct", "path": "projects/leak.md", "content": "# Leak\n" + fakeAWSKey + "\n"})
	if code != http.StatusBadRequest || !strings.Contains(body, "aws_access_key") || strings.Contains(body, fakeAWSKey) {
		t.Fatalf("want 400 naming kind without echo, got %d %s", code, body)
	}
	if _, err := os.Stat(filepath.Join(e.directDir, "projects", "leak.md")); !os.IsNotExist(err) {
		t.Fatal("secret note must not be written")
	}
	code, body = e.do(t, http.MethodPut, "/api/v1/note", "tok-writer", map[string]any{"vault": "direct", "path": "projects/ok.md", "content": "# OK\n- clean\n"})
	if code != http.StatusOK {
		t.Fatalf("clean write: want 200, got %d %s", code, body)
	}
}
