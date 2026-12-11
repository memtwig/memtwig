package mcp

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/index"
	"github.com/memtwig/memtwig/internal/scope"
)

const progressiveNote = `---
status: active
updated: 2026-11-20
---
# Deploy Runbook

Intro paragraph about the deploy.

## Prerequisites

- Docker 27
- Tailscale up

## Deploy

1. git pull
2. docker compose up -d

### Rollback

Use the previous image tag.

<private>
root password hint: correct horse
</private>

## Changelog

- [2026-11-01 · tess] First version.
`

// newLocalServer builds a local-profile server with one direct and one propose vault.
func newLocalServer(t *testing.T) (*Server, string, string) {
	t.Helper()
	tmp := t.TempDir()
	direct := filepath.Join(tmp, "direct")
	prop := filepath.Join(tmp, "org")
	writeVaultFile(t, direct, "infra/deploy.md", progressiveNote)
	writeVaultFile(t, direct, "infra/locked.md", "---\nowner: vittorio\n---\n# Locked\n\n## Facts\n\n- fact\n")
	writeVaultFile(t, direct, "persona/prefs.md", "# Prefs\n\n## Style\n\n- terse\n")
	writeVaultFile(t, direct, "projects/memtwig.md", "---\nstatus: active\nupdated: 2026-12-01\n---\n# Memtwig\n\nMemtwig deploy uses Docker and Tailscale.\n")
	writeVaultFile(t, direct, "projects/old.md", "---\nstatus: superseded\nupdated: 2026-01-01\n---\n# Old\n\nOld deploy with Docker on Aruba.\n")
	writeVaultFile(t, prop, "infra/shared.md", "# Shared\n\n## Facts\n\n- shared fact\n")
	cfg := config.Default()
	cfg.Embeddings = config.EmbeddingsConfig{Provider: "none", CosineThreshold: cfg.Embeddings.CosineThreshold}
	cfg.Vaults = map[string]config.VaultConfig{
		"personal": {Path: direct, Kind: "personal", DefaultWrite: "direct", AlwaysInclude: []string{"**"}},
		"org":      {Path: prop, Kind: "personal", DefaultWrite: "propose", AlwaysInclude: []string{"**"}},
	}
	st, err := index.Open(filepath.Join(tmp, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.RebuildOrUpdate(context.Background(), cfg, true); err != nil {
		t.Fatal(err)
	}
	return &Server{Cfg: cfg, Store: st, Cwd: tmp, Version: "test"}, direct, prop
}

func TestLocalToolsListProgressiveSurface(t *testing.T) {
	s, _, _ := newLocalServer(t)
	tools, raw := listTools(t, s)
	names := map[string]bool{}
	for _, tl := range tools {
		names[tl.Name] = true
	}
	if !names["memory_edit"] || len(tools) > 15 {
		t.Fatalf("local writer must see memory_edit within the tool budget (incl. memory_episode_* tools): %v", names)
	}
	b, _ := json.Marshal(raw)
	for _, prop := range []string{`"mode"`, `"section"`, `"start_line"`, `"end_line"`, `"paths"`, `"compact"`, `"path_prefix"`, `"as_of"`} {
		if !strings.Contains(string(b), prop) {
			t.Fatalf("tools/list missing progressive property %s", prop)
		}
	}
	for _, role := range []string{RoleReader, RoleProposer} {
		s.PrincipalRole = role
		tools, _ = listTools(t, s)
		for _, tl := range tools {
			if tl.Name == "memory_edit" {
				t.Fatalf("role %s must not see memory_edit", role)
			}
		}
		if out := callTool(t, s, "memory_edit", map[string]any{"vault": "personal", "path": "infra/deploy.md", "op": "append_bullet", "bullet": "x"}); !out.IsError {
			t.Fatalf("role %s must not call memory_edit: %s", role, out.text())
		}
	}
	// Cloud profile never exposes memory_edit.
	c, _ := newCloudServer(t, false)
	ctools, _ := listTools(t, c)
	for _, tl := range ctools {
		if tl.Name == "memory_edit" {
			t.Fatal("cloud profile must not expose memory_edit")
		}
	}
}

func TestMemoryReadOutlineSectionRangeAndBatch(t *testing.T) {
	s, _, _ := newLocalServer(t)
	full := callTool(t, s, "memory_read", map[string]any{"vault": "personal", "path": "infra/deploy.md"}).text()
	if !strings.Contains(full, "git pull") || !strings.Contains(full, PrivatePlaceholder) || strings.Contains(full, "correct horse") {
		t.Fatalf("default full read must stay backward compatible (and mask private): %s", full)
	}

	outline := callTool(t, s, "memory_read", map[string]any{"vault": "personal", "path": "infra/deploy.md", "mode": "outline"}).text()
	for _, want := range []string{"status: active", "L1", "## Deploy", "### Rollback", "## Changelog", "L9-L12 45B ## Prerequisites", "L19-L23", "29 lines,"} {
		if !strings.Contains(outline, want) {
			t.Fatalf("outline missing %q:\n%s", want, outline)
		}
	}
	if strings.Contains(outline, "git pull") || len(outline) >= len(full) {
		t.Fatalf("outline must not include bodies:\n%s", outline)
	}

	sec := callTool(t, s, "memory_read", map[string]any{"vault": "personal", "path": "infra/deploy.md", "section": "deploy"}).text()
	if !strings.Contains(sec, "## Deploy") || !strings.Contains(sec, "docker compose") || !strings.Contains(sec, "### Rollback") ||
		strings.Contains(sec, "Docker 27") || !strings.Contains(sec, "updated: 2026-11-20") || strings.Contains(sec, "correct horse") {
		t.Fatalf("section read must return only ## Deploy (+ subsections, top headers, private masked):\n%s", sec)
	}
	if out := callTool(t, s, "memory_read", map[string]any{"vault": "personal", "path": "infra/deploy.md", "section": "nope"}); !out.IsError {
		t.Fatalf("missing section must error: %s", out.text())
	}

	rng := callTool(t, s, "memory_read", map[string]any{"vault": "personal", "path": "infra/deploy.md", "start_line": 14, "end_line": 16}).text()
	if !strings.Contains(rng, `lines="14-16"`) || !strings.Contains(rng, "## Deploy") || strings.Contains(rng, "Prerequisites") {
		t.Fatalf("line range must return exactly lines 14-16:\n%s", rng)
	}

	batch := callTool(t, s, "memory_read", map[string]any{"vault": "personal", "paths": []any{"infra/deploy.md", "projects/memtwig.md", "org:infra/shared.md", "../escape.md"}, "mode": "outline"})
	bt := batch.text()
	if batch.IsError || strings.Count(bt, "<memtwig_note_data") != 3 || !strings.Contains(bt, `path="projects/memtwig.md"`) || !strings.Contains(bt, `vault="org"`) || !strings.Contains(bt, "[error]") {
		t.Fatalf("batch read must return 3 notes and one scoped error:\n%s", bt)
	}
	many := make([]any, 11)
	for i := range many {
		many[i] = "infra/deploy.md"
	}
	if out := callTool(t, s, "memory_read", map[string]any{"vault": "personal", "paths": many}); !out.IsError {
		t.Fatal("more than 10 paths must be refused")
	}

	// AllowsPath is enforced per path in batch reads.
	s.ForcedActiveVaults = []scope.ActiveVault{{Name: "personal", Config: s.Cfg.Vaults["personal"], PathGlobs: []string{"projects/**"}}}
	scoped := callTool(t, s, "memory_read", map[string]any{"vault": "personal", "paths": []any{"projects/memtwig.md", "infra/deploy.md"}}).text()
	if !strings.Contains(scoped, "Memtwig deploy") || strings.Contains(scoped, "git pull") || !strings.Contains(scoped, "access denied") {
		t.Fatalf("path globs must apply per batch path:\n%s", scoped)
	}
}

func TestMemoryEditOpsAndGuards(t *testing.T) {
	s, direct, _ := newLocalServer(t)
	edit := func(args map[string]any) toolOut {
		t.Helper()
		return callTool(t, s, "memory_edit", args)
	}
	base := map[string]any{"vault": "personal", "path": "infra/deploy.md"}
	with := func(kv map[string]any) map[string]any {
		m := map[string]any{}
		for k, v := range base {
			m[k] = v
		}
		for k, v := range kv {
			m[k] = v
		}
		return m
	}

	if out := edit(with(map[string]any{"op": "str_replace", "old_str": "Docker 27", "new_str": "Docker 28"})); out.IsError {
		t.Fatalf("str_replace failed: %s", out.text())
	}
	if out := edit(with(map[string]any{"op": "str_replace", "old_str": "- ", "new_str": "* "})); !out.IsError || !strings.Contains(out.text(), "matches") {
		t.Fatalf("ambiguous str_replace must be refused: %s", out.text())
	}
	if out := edit(with(map[string]any{"op": "append_bullet", "section": "Changelog", "bullet": "Bumped Docker", "source": "test"})); out.IsError {
		t.Fatalf("append_bullet failed: %s", out.text())
	}
	if out := edit(with(map[string]any{"op": "replace_section", "section": "Prerequisites", "content": "- Docker 28\n- Tailscale up\n- Coolify 4"})); out.IsError {
		t.Fatalf("replace_section failed: %s", out.text())
	}
	got := readVaultFile(t, direct, "infra/deploy.md")
	for _, want := range []string{"- Docker 28\n- Tailscale up\n- Coolify 4\n\n## Deploy", "· test] Bumped Docker", "root password hint: correct horse", "<private>"} {
		if !strings.Contains(got, want) {
			t.Fatalf("edited note missing %q:\n%s", want, got)
		}
	}
	if strings.Index(got, "Bumped Docker") < strings.Index(got, "## Changelog") {
		t.Fatalf("bullet must land in the Changelog section:\n%s", got)
	}
	if strings.Contains(got, "updated: 2026-11-20") {
		t.Fatalf("updated header must be bumped on edit:\n%s", got)
	}

	// Secrets are refused without echo, nothing written.
	before := readVaultFile(t, direct, "infra/deploy.md")
	secret := "sk-proj-" + strings.Repeat("Ab3dE5gH7jK9", 4)
	if out := edit(with(map[string]any{"op": "append_bullet", "bullet": "api key " + secret})); !out.IsError || strings.Contains(out.text(), secret) {
		t.Fatalf("secret must be refused without echo: %s", out.text())
	}
	// Private blocks cannot be removed or forged.
	if out := edit(with(map[string]any{"op": "str_replace", "old_str": PrivatePlaceholder, "new_str": "gone"})); !out.IsError {
		t.Fatalf("removing a private block must fail: %s", out.text())
	}
	if out := edit(with(map[string]any{"op": "append_bullet", "bullet": "<private>x</private>"})); !out.IsError {
		t.Fatalf("adding private blocks via edit must fail: %s", out.text())
	}
	if readVaultFile(t, direct, "infra/deploy.md") != before {
		t.Fatal("refused edits must not touch the file")
	}

	// Owner lock, propose vault, RBAC path globs.
	if out := callTool(t, s, "memory_edit", map[string]any{"vault": "personal", "path": "infra/locked.md", "op": "append_bullet", "bullet": "x"}); !out.IsError || !strings.Contains(out.text(), "owner-locked") {
		t.Fatalf("owner lock must refuse: %s", out.text())
	}
	if out := callTool(t, s, "memory_edit", map[string]any{"vault": "org", "path": "infra/shared.md", "op": "append_bullet", "bullet": "x"}); !out.IsError || !strings.Contains(out.text(), "memory_propose") {
		t.Fatalf("propose vault must refuse: %s", out.text())
	}
	s.ForcedActiveVaults = []scope.ActiveVault{{Name: "personal", Config: s.Cfg.Vaults["personal"], PathGlobs: []string{"projects/**"}}}
	if out := callTool(t, s, "memory_edit", map[string]any{"vault": "personal", "path": "persona/prefs.md", "op": "append_bullet", "bullet": "x"}); !out.IsError || !strings.Contains(out.text(), "access denied") {
		t.Fatalf("path globs must refuse: %s", out.text())
	}
}

func TestMemorySearchCompactFiltersAndTelemetry(t *testing.T) {
	s, _, _ := newLocalServer(t)
	out := callTool(t, s, "memory_search", map[string]any{"query": "deploy docker", "compact": true, "folder": "projects", "status": "active"}).text()
	var payload struct {
		Results []compactRow `json:"results"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("compact payload must be JSON: %v\n%s", err, out)
	}
	if len(payload.Results) != 1 || payload.Results[0].Path != "projects/memtwig.md" || len(payload.Results[0].DocID) != 6 ||
		payload.Results[0].Status != "active" || payload.Results[0].UpdatedAt == "" || payload.Results[0].Lines == "" {
		t.Fatalf("expected one compact active row under projects/, got %+v", payload.Results)
	}
	if len(out) > 900 {
		t.Fatalf("compact row too large (%d bytes): %s", len(out), out)
	}
	// Default (non-compact) output is unchanged and untrusted-wrapped.
	if full := callTool(t, s, "memory_search", map[string]any{"query": "deploy docker"}).text(); !strings.Contains(full, `"results"`) || !strings.Contains(full, "memtwig_note_data") || !strings.Contains(full, `"notice"`) {
		t.Fatalf("legacy search payload changed: %s", full)
	}
	// search -> read conversion lands in memory_telemetry.cited_count.
	_ = callTool(t, s, "memory_read", map[string]any{"vault": "personal", "path": "projects/memtwig.md", "mode": "outline"})
	var retrieved, cited int
	if err := s.Store.DB.QueryRow(`SELECT COALESCE(SUM(retrieved_count),0), COALESCE(SUM(cited_count),0) FROM memory_telemetry WHERE rel_path = 'projects/memtwig.md'`).Scan(&retrieved, &cited); err != nil {
		t.Fatal(err)
	}
	if retrieved < 1 || cited != 1 {
		t.Fatalf("expected retrieval + one conversion, got retrieved=%d cited=%d", retrieved, cited)
	}
	// A second read without a new search is not a conversion.
	_ = callTool(t, s, "memory_read", map[string]any{"vault": "personal", "path": "projects/memtwig.md"})
	_ = s.Store.DB.QueryRow(`SELECT COALESCE(SUM(cited_count),0) FROM memory_telemetry WHERE rel_path = 'projects/memtwig.md'`).Scan(&cited)
	if cited != 1 {
		t.Fatalf("repeat read must not count again, cited=%d", cited)
	}
	// Curator note-level row: search hits are exposures, every memory_read is a read
	// conversion, memory_edit is an edit.
	var exposures, reads int
	if err := s.Store.DB.QueryRow(`SELECT exposures, reads FROM memory_telemetry WHERE vault_id = 'personal' AND chunk_sha256 = 'note:projects/memtwig.md'`).Scan(&exposures, &reads); err != nil {
		t.Fatal(err)
	}
	if exposures < 1 || reads != 2 {
		t.Fatalf("curator note row exposures=%d reads=%d", exposures, reads)
	}
}
