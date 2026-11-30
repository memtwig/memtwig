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
)

type toolText struct {
	Result struct {
		IsError bool `json:"isError"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	} `json:"result"`
}

func callAll(t *testing.T, srv *mcp.Server, reqs ...string) []toolText {
	t.Helper()
	var out bytes.Buffer
	if err := srv.ServeStdio(context.Background(), strings.NewReader(strings.Join(reqs, "\n")+"\n"), &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	res := make([]toolText, len(lines))
	for i, l := range lines {
		if err := json.Unmarshal([]byte(l), &res[i]); err != nil {
			t.Fatalf("bad response %q: %v", l, err)
		}
	}
	return res
}

func TestMCPProposalsListDecideAndDuplicates(t *testing.T) {
	tmp := t.TempDir()
	vaultDir := filepath.Join(tmp, "vault")
	if err := os.MkdirAll(filepath.Join(vaultDir, "projects"), 0o755); err != nil {
		t.Fatal(err)
	}
	locked := "# Core\nowner: vittorio\nAggiornato: 2026-11-20\n- fact one\n"
	if err := os.WriteFile(filepath.Join(vaultDir, "projects", "core.md"), []byte(locked), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Vaults["personal"] = config.VaultConfig{Path: vaultDir, Kind: "personal", DefaultWrite: "direct", AlwaysInclude: []string{"projects/**"}}
	st, err := index.Open(filepath.Join(tmp, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv := &mcp.Server{Cfg: cfg, Store: st, Cwd: tmp, Version: "1.7.0-test"}

	res := callAll(t, srv,
		`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"memory_propose","arguments":{"vault":"personal","path":"projects/core.md","kind":"append","content":"- [2026-11-30 · agent] fact two","reason":"seen"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"memory_propose","arguments":{"vault":"personal","path":"projects/core.md","kind":"append","content":"- [2026-11-30 · agent] fact two, reworded","reason":"seen again"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"memory_proposals","arguments":{"vault":"personal"}}}`,
	)
	tools := res[0]
	_ = tools
	if res[1].Result.IsError {
		t.Fatalf("first propose failed: %+v", res[1])
	}
	open, _ := proposal.List(vaultDir, false)
	if len(open) != 1 {
		t.Fatalf("a second proposal on the same path must not be queued, open=%d", len(open))
	}
	first := open[0].ID
	if !res[2].Result.IsError || !strings.Contains(res[2].Result.Content[0].Text, first) {
		t.Fatalf("duplicate propose must answer with the open ID %s, got %+v", first, res[2])
	}
	list := res[3].Result.Content[0].Text
	if !strings.Contains(list, first) || !strings.Contains(list, "+ - [2026-11-30 · agent] fact two") || !strings.Contains(list, "projects/core.md") {
		t.Fatalf("memory_proposals must show id, path and diff:\n%s", list)
	}

	res = callAll(t, srv,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"memory_proposal_decide","arguments":{"vault":"personal","id":"`+first+`","action":"reject"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"memory_proposal_decide","arguments":{"vault":"personal","id":"`+first+`","action":"approve","reason":"still true"}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"memory_status","arguments":{}}}`,
	)
	if !res[0].Result.IsError || !strings.Contains(res[0].Result.Content[0].Text, "reason") {
		t.Fatalf("reject without reason must fail: %+v", res[0])
	}
	if res[1].Result.IsError || !strings.Contains(res[1].Result.Content[0].Text, "approved") {
		t.Fatalf("approve failed: %+v", res[1])
	}
	raw, _ := os.ReadFile(filepath.Join(vaultDir, "projects", "core.md"))
	if !strings.Contains(string(raw), "fact two") {
		t.Fatal("approved append not applied to owner-locked note")
	}
	if !strings.Contains(res[2].Result.Content[0].Text, `"open_proposals": 0`) {
		t.Fatalf("status must report zero open proposals: %s", res[2].Result.Content[0].Text)
	}

	// Stale: an update proposal on a note that changes afterwards cannot be approved.
	res = callAll(t, srv,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"memory_propose","arguments":{"vault":"personal","path":"projects/core.md","kind":"update","content":"# Core\nowner: vittorio\n- rewritten\n","reason":"rewrite"}}}`,
	)
	if res[0].Result.IsError {
		t.Fatalf("update propose failed: %+v", res[0])
	}
	open, _ = proposal.List(vaultDir, false)
	if err := os.WriteFile(filepath.Join(vaultDir, "projects", "core.md"), []byte(locked+"- fact three\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res = callAll(t, srv,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"memory_proposal_decide","arguments":{"vault":"personal","id":"`+open[0].ID+`","action":"approve","reason":"ok"}}}`,
	)
	if !res[0].Result.IsError || !strings.Contains(res[0].Result.Content[0].Text, "stale") {
		t.Fatalf("approve on changed note must answer stale: %+v", res[0])
	}
}
