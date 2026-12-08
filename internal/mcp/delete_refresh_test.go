package mcp

import (
	"strings"
	"testing"
)

// After memory_delete the index is refreshed immediately: the deleted note is gone
// and a direct file edit made in the meantime is already searchable, without
// depending on the next search to walk the vault.
func TestLocalMemoryDeleteRefreshesIndex(t *testing.T) {
	s, direct, _ := newLocalServer(t)
	s.SkipEnsureFresh = true // searches below must rely on the index as left by the writers
	writeVaultFile(t, direct, "notes/doomed.md", "# Doomed\n\nquokkaflux old fact.\n")
	if _, err := s.Store.EnsureFresh(t.Context(), s.Cfg); err != nil {
		t.Fatal(err)
	}
	search := func(q string) string {
		out := callTool(t, s, "memory_search", map[string]any{"query": q})
		return out.text() + string(out.StructuredContent)
	}
	if !strings.Contains(search("quokkaflux"), "doomed.md") {
		t.Fatal("precondition: doomed note must be indexed")
	}

	// direct edit on another note, then a delete: the delete must pick the edit up.
	writeVaultFile(t, direct, "projects/memtwig.md", "---\nstatus: active\nupdated: 2026-12-08\n---\n# Memtwig\n\nMemtwig now ships narwhalbeacon sync.\n")
	if out := callTool(t, s, "memory_delete", map[string]any{"vault": "personal", "path": "notes/doomed.md"}); out.IsError {
		t.Fatalf("memory_delete: %s", out.text())
	}
	if got := search("quokkaflux"); strings.Contains(got, "doomed.md") || strings.Contains(got, "quokkaflux old") {
		t.Fatalf("deleted note still returned: %s", got)
	}
	if !strings.Contains(search("narwhalbeacon"), "projects/memtwig.md") {
		t.Fatal("direct edit must be indexed right after the delete")
	}
}

// forget archives the note: the old path must not be searchable afterwards.
func TestCloudForgetRefreshesIndex(t *testing.T) {
	s, root := newCloudServer(t, false)
	s.SkipEnsureFresh = true
	writeVaultFile(t, root, "notes/gone.md", "# Gone\nzebrafennel obsolete fact\n")
	if _, err := s.Store.EnsureFresh(t.Context(), s.Cfg); err != nil {
		t.Fatal(err)
	}
	if out := callTool(t, s, "forget", map[string]any{"id": "notes/gone.md", "reason": "obsolete"}); out.IsError {
		t.Fatalf("forget: %s", out.text())
	}
	out := callTool(t, s, "search", map[string]any{"query": "zebrafennel"})
	if strings.Contains(string(out.StructuredContent), `"notes/gone.md"`) {
		t.Fatalf("forgotten note still returned at old path: %s", out.StructuredContent)
	}
}
