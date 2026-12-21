package hook

import (
	"strings"
	"testing"
)

func TestBatch5HookExcludesParkedNotesAndHandlesZeroTopK(t *testing.T) {
	cfg, st, root := sessionVault(t, map[string]string{
		"projects/parked-idea.md": "---\nstatus: parked\nupdated: 2026-12-20\n---\n# Parked Idea\n\nQuantum toaster blueprint parked indefinitely.\n",
		"projects/active-app.md":  "---\nstatus: active\nupdated: 2026-12-20\n---\n# Active App\n\nActive toaster telemetry pipeline running daily.\n",
	})

	// Even when DefaultTopK is explicitly 0 in config, hook must default to 5 (never silently drop all hits).
	cfg.Retrieval.DefaultTopK = 0

	out := runTurn(t, cfg, st, root, "conv-batch5", "toaster pipeline blueprint")
	if !strings.Contains(out, "projects/active-app.md") {
		t.Fatalf("expected active-app.md to be recalled when DefaultTopK=0, got %q", out)
	}
	if strings.Contains(out, "projects/parked-idea.md") || strings.Contains(out, "Quantum toaster") {
		t.Fatalf("hook must exclude parked notes from automatic injection, got %q", out)
	}
}
