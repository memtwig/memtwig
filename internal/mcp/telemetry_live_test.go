package mcp

import (
	"testing"
)

func noteRow(t *testing.T, s *Server, rel string) (exposures, reads, edits, corrections int) {
	t.Helper()
	_ = s.Store.DB.QueryRow(`SELECT exposures, reads, edits, corrections_after FROM memory_telemetry WHERE vault_id = 'personal' AND chunk_sha256 = ?`, "note:"+rel).
		Scan(&exposures, &reads, &edits, &corrections)
	return
}

// Cloud consumer tools feed the curator: fetch/get_context are read conversions,
// remember is an edit, forget a correction penalty.
func TestCloudToolsFeedLiveTelemetry(t *testing.T) {
	s, root := newCloudServer(t, false)
	writeVaultFile(t, root, "projects/kayak.md", "# Kayak trip\nPaddling the Dolomites lakes in June.\n")
	writeVaultFile(t, root, "notes/other.md", "# Other\nNothing relevant.\n")

	if out := callTool(t, s, "fetch", map[string]any{"id": "projects/kayak.md"}); out.IsError {
		t.Fatalf("fetch: %s", out.text())
	}
	if _, reads, _, _ := noteRow(t, s, "projects/kayak.md"); reads != 1 {
		t.Fatalf("fetch must record one read conversion, got %d", reads)
	}
	_ = callTool(t, s, "get_context", map[string]any{"focus": "dolomites paddling"})
	if _, reads, _, _ := noteRow(t, s, "projects/kayak.md"); reads != 2 {
		t.Fatalf("get_context focus hit must record a read conversion, got %d", reads)
	}
	if out := callTool(t, s, "forget", map[string]any{"id": "notes/other.md", "reason": "obsolete"}); out.IsError {
		t.Fatalf("forget: %s", out.text())
	}
	if _, _, _, corr := noteRow(t, s, "notes/other.md"); corr != 1 {
		t.Fatalf("forget must record a correction penalty, got %d", corr)
	}
}

// A read-only memory connection still serves reads (telemetry is best-effort).
func TestReadOnlyCloudFetchUnaffectedByTelemetry(t *testing.T) {
	s, root := newCloudServer(t, true)
	writeVaultFile(t, root, "projects/kayak.md", "# Kayak trip\nPaddling.\n")
	if out := callTool(t, s, "fetch", map[string]any{"id": "projects/kayak.md"}); out.IsError {
		t.Fatalf("fetch on read-only connection: %s", out.text())
	}
}

// Local writers: memory_edit / memory_write are curator edits, memory_delete a correction.
func TestLocalWritesFeedLiveTelemetry(t *testing.T) {
	s, _, _ := newLocalServer(t)
	if out := callTool(t, s, "memory_edit", map[string]any{"vault": "personal", "path": "infra/deploy.md", "op": "str_replace", "old_str": "Docker 27", "new_str": "Docker 28"}); out.IsError {
		t.Fatalf("memory_edit: %s", out.text())
	}
	if _, _, edits, _ := noteRow(t, s, "infra/deploy.md"); edits != 1 {
		t.Fatalf("memory_edit must record one edit, got %d", edits)
	}
	if out := callTool(t, s, "memory_write", map[string]any{"vault": "personal", "path": "notes/new.md", "content": "# New\n\n- fact\n"}); out.IsError {
		t.Fatalf("memory_write: %s", out.text())
	}
	if _, _, edits, _ := noteRow(t, s, "notes/new.md"); edits != 1 {
		t.Fatalf("memory_write must record one edit, got %d", edits)
	}
	if out := callTool(t, s, "memory_delete", map[string]any{"vault": "personal", "path": "notes/new.md"}); out.IsError {
		t.Fatalf("memory_delete: %s", out.text())
	}
	if _, _, _, corr := noteRow(t, s, "notes/new.md"); corr != 1 {
		t.Fatalf("memory_delete must record a correction penalty, got %d", corr)
	}
}
