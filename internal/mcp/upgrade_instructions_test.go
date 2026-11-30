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
	"github.com/memtwig/memtwig/internal/mcp"
)

func initializeInstructions(t *testing.T, srv *mcp.Server) string {
	t.Helper()
	var out bytes.Buffer
	req := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}` + "\n"
	if err := srv.ServeStdio(context.Background(), strings.NewReader(req), &out); err != nil {
		t.Fatal(err)
	}
	var resp struct {
		Result struct {
			Instructions string `json:"instructions"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("bad initialize response %q: %v", out.String(), err)
	}
	return resp.Result.Instructions
}

func TestMCPInitializeInstructionsWithoutPendingWork(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "note.md"), []byte("# Note\nstato: attivo\n\nAggiornato: 2026-11-30\n\n- fact\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Vaults["personal"] = config.VaultConfig{Path: root, Kind: "personal", DefaultWrite: "direct"}
	srv := &mcp.Server{Cfg: cfg, Cwd: root, Version: "1.7.1-test"}
	if got := initializeInstructions(t, srv); got != mcp.ServerInstructions {
		t.Fatalf("instructions changed without pending work:\n%s", got)
	}
}

func TestMCPInitializeInstructionsWithPendingWork(t *testing.T) {
	root := t.TempDir()
	big := "# Big\nstato: attivo\n\nAggiornato: 2026-11-30\n\n" + strings.Repeat("- line\n", 2000)
	if err := os.WriteFile(filepath.Join(root, "big.md"), []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Vaults["personal"] = config.VaultConfig{Path: root, Kind: "personal", DefaultWrite: "direct"}
	srv := &mcp.Server{Cfg: cfg, Cwd: root, Version: "1.7.1-test"}
	got := initializeInstructions(t, srv)
	for _, needle := range []string{"Pending maintenance", "memtwig upgrade --json", "memtwig curate --print-routine", "oversize note"} {
		if !strings.Contains(got, needle) {
			t.Fatalf("instructions missing %q:\n%s", needle, got)
		}
	}
}
