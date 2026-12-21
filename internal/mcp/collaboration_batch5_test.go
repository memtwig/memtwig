package mcp

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/index"
)

func setupBatch5MCP(t *testing.T, notes map[string]string) (*Server, string) {
	t.Helper()
	tmp := t.TempDir()
	vaultDir := filepath.Join(tmp, "vault")
	for rel, body := range notes {
		abs := filepath.Join(vaultDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Default()
	cfg.Embeddings.Provider = "none"
	cfg.Vaults = map[string]config.VaultConfig{
		"personal": {Path: vaultDir, Kind: "personal", DefaultWrite: "direct"},
	}
	st, err := index.Open(filepath.Join(tmp, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	srv := &Server{Cfg: cfg, Store: st, Cwd: tmp}
	return srv, vaultDir
}

var reETagAttr = regexp.MustCompile(`etag="([0-9a-f]+)"`)

func TestBatch5ETagAndIfMatchOptimisticConcurrency(t *testing.T) {
	srv, vaultDir := setupBatch5MCP(t, map[string]string{
		"projects/app.md": "# App\nAggiornato: 2026-12-20\n\n## Notes\n- initial fact\n",
	})
	ctx := context.Background()

	// 1. memory_read emits etag attribute.
	out, isErr := srv.callTool(ctx, "memory_read", map[string]any{"vault": "personal", "path": "projects/app.md"})
	if isErr {
		t.Fatalf("memory_read failed: %s", out)
	}
	m := reETagAttr.FindStringSubmatch(out)
	if len(m) < 2 || len(m[1]) < 8 {
		t.Fatalf("expected etag attribute in memory_read output, got:\n%s", out)
	}
	etag1 := m[1]

	// 2. memory_edit succeeds with matching if_match and returns new etag=.
	editOut, isErr := srv.callTool(ctx, "memory_edit", map[string]any{
		"vault":    "personal",
		"path":     "projects/app.md",
		"op":       "append_bullet",
		"section":  "Notes",
		"bullet":   "second fact",
		"if_match": etag1,
	})
	if isErr || !strings.Contains(editOut, "etag=") {
		t.Fatalf("memory_edit with matching if_match failed: isErr=%v out=%q", isErr, editOut)
	}

	// 3. Reusing the stale etag1 must fail with conflict.
	staleOut, isErr := srv.callTool(ctx, "memory_edit", map[string]any{
		"vault":    "personal",
		"path":     "projects/app.md",
		"op":       "append_bullet",
		"section":  "Notes",
		"bullet":   "clobber attempt",
		"if_match": etag1,
	})
	if !isErr || !strings.Contains(strings.ToLower(staleOut), "conflict") {
		t.Fatalf("expected conflict on stale if_match, got isErr=%v out=%q", isErr, staleOut)
	}

	// 4. memory_write with if_match="none" succeeds for a new file, then fails once it exists.
	w1, isErr := srv.callTool(ctx, "memory_write", map[string]any{
		"vault":    "personal",
		"path":     "projects/new.md",
		"content":  "# New\n- created\n",
		"if_match": "none",
	})
	if isErr || !strings.Contains(w1, "etag=") {
		t.Fatalf("memory_write if_match=none on new file failed: isErr=%v out=%q", isErr, w1)
	}
	w2, isErr := srv.callTool(ctx, "memory_write", map[string]any{
		"vault":    "personal",
		"path":     "projects/new.md",
		"content":  "# New\n- overwrite\n",
		"if_match": "none",
	})
	if !isErr || !strings.Contains(strings.ToLower(w2), "conflict") {
		t.Fatalf("expected conflict on second if_match=none, got isErr=%v out=%q", isErr, w2)
	}
	_ = vaultDir
}

func TestBatch5HierarchicalSectionSelector(t *testing.T) {
	srv, vaultDir := setupBatch5MCP(t, map[string]string{
		"infra/env.md": "# Environments\n\n## Staging\n### Deploy\n- staging-v1\n\n## Production\n### Deploy\n- prod-v1\n",
	})
	ctx := context.Background()

	// Ambiguous bare "Deploy" must fail on edit and hint Parent > Child paths.
	ambOut, isErr := srv.callTool(ctx, "memory_edit", map[string]any{
		"vault":   "personal",
		"path":    "infra/env.md",
		"op":      "append_bullet",
		"section": "Deploy",
		"bullet":  "should fail",
	})
	if !isErr || !strings.Contains(ambOut, "Staging > Deploy") || !strings.Contains(ambOut, "Production > Deploy") {
		t.Fatalf("expected ambiguity error listing hierarchical paths, got isErr=%v out=%q", isErr, ambOut)
	}

	// Hierarchical "Production > Deploy" reads and edits ONLY the Production subsection.
	readOut, isErr := srv.callTool(ctx, "memory_read", map[string]any{
		"vault":   "personal",
		"path":    "infra/env.md",
		"section": "Production > Deploy",
	})
	if isErr || !strings.Contains(readOut, "prod-v1") || strings.Contains(readOut, "staging-v1") {
		t.Fatalf("hierarchical memory_read failed: isErr=%v out=%q", isErr, readOut)
	}

	editOut, isErr := srv.callTool(ctx, "memory_edit", map[string]any{
		"vault":   "personal",
		"path":    "infra/env.md",
		"op":      "replace_section",
		"section": "Production > Deploy",
		"content": "- prod-v2",
	})
	if isErr {
		t.Fatalf("hierarchical memory_edit failed: %s", editOut)
	}
	raw, err := os.ReadFile(filepath.Join(vaultDir, "infra", "env.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.Contains(text, "staging-v1") || !strings.Contains(text, "prod-v2") || strings.Contains(text, "prod-v1") {
		t.Fatalf("unexpected note content after hierarchical replace:\n%s", text)
	}
}

func TestBatch6MCPSurgicalEditProposalAutoRebase(t *testing.T) {
	srv, vaultDir := setupBatch5MCP(t, map[string]string{
		"projects/core.md": "# Core\nowner: vittorio\nAggiornato: 2026-12-20\n\n## Staging\n- staging-old\n\n## Prod\n- prod-old\n",
	})
	ctx := context.Background()

	// Propose surgical edit on Prod section of owner-locked note.
	pOut, isErr := srv.callTool(ctx, "memory_propose", map[string]any{
		"vault":   "personal",
		"path":    "projects/core.md",
		"kind":    "edit",
		"edit_op": "replace_section",
		"section": "Prod",
		"content": "- prod-new",
		"reason":  "updated prod",
	})
	if isErr || !strings.Contains(pOut, "queued") {
		t.Fatalf("memory_propose kind=edit failed: isErr=%v out=%q", isErr, pOut)
	}

	// Human concurrently edits Staging section.
	notePath := filepath.Join(vaultDir, "projects", "core.md")
	cur, _ := os.ReadFile(notePath)
	if err := os.WriteFile(notePath, []byte(strings.Replace(string(cur), "- staging-old", "- staging-human", 1)), 0o644); err != nil {
		t.Fatal(err)
	}

	// List proposals: must NOT be marked STALE.
	listOut, isErr := srv.callTool(ctx, "memory_proposals", map[string]any{"vault": "personal"})
	if isErr {
		t.Fatalf("memory_proposals failed: %s", listOut)
	}
	if strings.Contains(listOut, "STALE") {
		t.Fatalf("surgical edit proposal unexpectedly marked STALE:\n%s", listOut)
	}

	// Extract proposal ID and approve.
	fields := strings.Fields(pOut)
	propID := fields[1]
	decOut, isErr := srv.callTool(ctx, "memory_proposal_decide", map[string]any{
		"vault":  "personal",
		"id":     propID,
		"action": "approve",
		"reason": "verified",
	})
	if isErr {
		t.Fatalf("memory_proposal_decide approve failed: %s", decOut)
	}
	final, _ := os.ReadFile(notePath)
	if !strings.Contains(string(final), "- staging-human") || !strings.Contains(string(final), "- prod-new") {
		t.Fatalf("auto-rebased surgical proposal lost edits:\n%s", string(final))
	}
}
