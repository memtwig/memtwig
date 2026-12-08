package mcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/index"
	"github.com/memtwig/memtwig/internal/mcp"
	"github.com/memtwig/memtwig/internal/proposal"
	"github.com/memtwig/memtwig/internal/scope"
)

// Fake credentials assembled at runtime so the repository itself never trips secret scanners.
var (
	fakeAWS    = "AKIA" + "IOSFODNN7EXAMPLE"
	fakeGitHub = "ghp_" + strings.Repeat("a1B2", 9)
	fakeStripe = "sk_live_" + strings.Repeat("x9Y8", 6)
)

type secFixture struct {
	dir string
	cfg *config.Config
	st  *index.Store
}

func newSecFixture(t *testing.T, defaultWrite string) secFixture {
	t.Helper()
	tmp := t.TempDir()
	dir := filepath.Join(tmp, "vault")
	for _, d := range []string{"projects", "persona", "decisions"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite(t, filepath.Join(dir, "projects", "alpha.md"), "# Alpha\nstatus: active\nAggiornato: 2026-12-01\n- [2026-12-01 · test] Alpha runs on Fly.io.\n")
	mustWrite(t, filepath.Join(dir, "persona", "style.md"), "# Style\nAggiornato: 2026-12-01\n- terse replies\n")
	cfg := config.Default()
	cfg.Vaults["org"] = config.VaultConfig{Path: dir, Kind: "org", DefaultWrite: defaultWrite, MatchPaths: []string{dir}}
	st, err := index.Open(filepath.Join(tmp, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return secFixture{dir: dir, cfg: cfg, st: st}
}

func (f secFixture) server(role string, globs ...string) *mcp.Server {
	srv := &mcp.Server{Cfg: f.cfg, Store: f.st, Cwd: f.dir, Version: "test", PrincipalRole: role}
	if role != "" {
		srv.ForcedActiveVaults = []scope.ActiveVault{{
			Name: "org", Config: f.cfg.Vaults["org"], FullAccess: len(globs) == 0, PathGlobs: globs, MatchReason: "rbac:" + role,
		}}
	}
	return srv
}

func mustWrite(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func toolCall(id int, name string, args map[string]any) string {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": "tools/call",
		"params": map[string]any{"name": name, "arguments": args}})
	return string(b)
}

func listTools(t *testing.T, srv *mcp.Server) map[string]bool {
	t.Helper()
	var out bytes.Buffer
	if err := srv.ServeStdio(context.Background(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`+"\n"), &out); err != nil {
		t.Fatal(err)
	}
	var resp struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tl := range resp.Result.Tools {
		names[tl.Name] = true
	}
	return names
}

func TestToolsListHiddenByRole(t *testing.T) {
	f := newSecFixture(t, "propose")
	mutating := []string{"memory_write", "memory_delete", "memory_propose", "memory_proposal_decide", "memory_decide"}

	local := listTools(t, f.server(""))
	for _, n := range append(mutating, "memory_search", "memory_read") {
		if !local[n] {
			t.Fatalf("local stdio must expose %s", n)
		}
	}
	reader := listTools(t, f.server("reader"))
	for _, n := range mutating {
		if reader[n] {
			t.Fatalf("reader must not see %s", n)
		}
	}
	if !reader["memory_search"] || !reader["memory_read"] || !reader["memory_proposals"] {
		t.Fatalf("reader must keep read tools: %v", reader)
	}
	proposer := listTools(t, f.server("proposer"))
	for _, n := range []string{"memory_write", "memory_delete", "memory_proposal_decide"} {
		if proposer[n] {
			t.Fatalf("proposer must not see %s", n)
		}
	}
	if !proposer["memory_propose"] || !proposer["memory_decide"] {
		t.Fatalf("proposer must keep propose/decide: %v", proposer)
	}
	if bogus := listTools(t, f.server("superuser")); bogus["memory_write"] {
		t.Fatal("unknown roles must fail closed to reader")
	}
}

func TestProposerCannotSelfApprove(t *testing.T) {
	f := newSecFixture(t, "propose")
	srv := f.server("proposer")
	res := callAll(t, srv, toolCall(1, "memory_propose", map[string]any{
		"vault": "org", "path": "projects/alpha.md", "kind": "append", "content": "- [2026-12-08 · bot] escalate", "reason": "test",
	}))
	if res[0].Result.IsError {
		t.Fatalf("propose failed: %+v", res[0])
	}
	open, _ := proposal.List(f.dir, false)
	if len(open) != 1 {
		t.Fatalf("expected 1 open proposal, got %d", len(open))
	}
	res = callAll(t, srv,
		toolCall(2, "memory_proposal_decide", map[string]any{"id": open[0].ID, "action": "approve", "reason": "self"}),
		toolCall(3, "memory_write", map[string]any{"vault": "org", "path": "projects/alpha.md", "content": "# pwned\n"}),
	)
	for i, r := range res {
		if !r.Result.IsError || !strings.Contains(r.Result.Content[0].Text, "forbidden") {
			t.Fatalf("call %d must be forbidden for proposer: %+v", i, r)
		}
	}
	if still, _ := proposal.List(f.dir, false); len(still) != 1 {
		t.Fatal("proposal must remain open after a forbidden self-approval")
	}
	// A writer may decide it.
	res = callAll(t, f.server("writer"), toolCall(4, "memory_proposal_decide", map[string]any{"id": open[0].ID, "action": "approve", "reason": "ok"}))
	if res[0].Result.IsError {
		t.Fatalf("writer approval failed: %+v", res[0])
	}
}

func TestForcedActiveVaultsEnforcePathGlobs(t *testing.T) {
	f := newSecFixture(t, "direct")
	p, _, err := proposal.Add(f.dir, proposal.Proposal{Kind: "append", Path: "persona/style.md", Content: "- [2026-12-08 · x] new style", Reason: "r", Author: "x"})
	if err != nil {
		t.Fatal(err)
	}
	srv := f.server("writer", "projects/**")
	res := callAll(t, srv,
		toolCall(1, "memory_read", map[string]any{"vault": "org", "path": "persona/style.md"}),
		toolCall(2, "memory_propose", map[string]any{"vault": "org", "path": "persona/style.md", "kind": "append", "content": "- injected", "reason": "r"}),
		toolCall(3, "memory_proposal_decide", map[string]any{"id": p.ID, "action": "approve", "reason": "r"}),
		toolCall(4, "memory_decide", map[string]any{"vault": "org", "summary": "Use Fly.io", "note_path": "projects/alpha.md"}),
		toolCall(5, "memory_write", map[string]any{"vault": "org", "path": "persona/style.md", "content": "# overwritten\n"}),
	)
	for i, r := range res {
		if !r.Result.IsError || !strings.Contains(r.Result.Content[0].Text, "access denied") {
			t.Fatalf("call %d must be denied outside PathGlobs: %+v", i+1, r)
		}
	}
	if still, _ := proposal.List(f.dir, false); len(still) != 1 {
		t.Fatal("out-of-scope proposal must not be decided")
	}
	if _, err := os.Stat(filepath.Join(f.dir, "decisions")); err == nil {
		entries, _ := os.ReadDir(filepath.Join(f.dir, "decisions"))
		if len(entries) != 0 {
			t.Fatal("memory_decide must not write decisions/ outside PathGlobs")
		}
	}
	// Inside the globs everything still works.
	res = callAll(t, srv, toolCall(6, "memory_read", map[string]any{"vault": "org", "path": "projects/alpha.md"}))
	if res[0].Result.IsError {
		t.Fatalf("in-scope read failed: %+v", res[0])
	}
}

func TestForcedActiveVaultsEmptyListDeniesEverything(t *testing.T) {
	f := newSecFixture(t, "direct")
	srv := &mcp.Server{Cfg: f.cfg, Store: f.st, Cwd: f.dir, PrincipalRole: "admin", ForcedActiveVaults: []scope.ActiveVault{}}
	res := callAll(t, srv, toolCall(1, "memory_read", map[string]any{"vault": "org", "path": "projects/alpha.md"}))
	if !res[0].Result.IsError {
		t.Fatal("an empty forced scope must not fall back to scope.Resolve")
	}
}

func TestWriteTimeSecretScanRejectsWithoutEcho(t *testing.T) {
	f := newSecFixture(t, "direct")
	srv := f.server("")
	cases := []struct {
		name, kind, secret string
		args               map[string]any
	}{
		{"memory_write", "aws_access_key", fakeAWS, map[string]any{"vault": "org", "path": "projects/leak.md", "content": "# Leak\nkey " + fakeAWS + "\n"}},
		{"memory_propose", "github_token", fakeGitHub, map[string]any{"vault": "org", "path": "projects/alpha.md", "kind": "append", "content": "- token " + fakeGitHub, "reason": "r"}},
		{"memory_decide", "stripe_key", fakeStripe, map[string]any{"vault": "org", "summary": "Use key " + fakeStripe, "note_path": "projects/alpha.md"}},
	}
	for i, c := range cases {
		res := callAll(t, srv, toolCall(i+1, c.name, c.args))
		text := res[0].Result.Content[0].Text
		if !res[0].Result.IsError || !strings.Contains(text, c.kind) {
			t.Fatalf("%s must be rejected naming %s: %s", c.name, c.kind, text)
		}
		if strings.Contains(text, c.secret) {
			t.Fatalf("%s rejection echoed the secret value", c.name)
		}
	}
	if _, err := os.Stat(filepath.Join(f.dir, "projects", "leak.md")); !os.IsNotExist(err) {
		t.Fatal("secret note must not be written")
	}
	if open, _ := proposal.List(f.dir, false); len(open) != 0 {
		t.Fatalf("no proposal may be queued with a secret, got %d", len(open))
	}
	entries, _ := os.ReadDir(filepath.Join(f.dir, "decisions"))
	if len(entries) != 0 {
		t.Fatal("decision with a secret must not be logged")
	}
}
