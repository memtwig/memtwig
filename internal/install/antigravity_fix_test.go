package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallAntigravityDetectsMissingPreInvocationWhenSessionStartExists(t *testing.T) {
	home := t.TempDir()
	agDir := filepath.Join(home, ".gemini", "antigravity")
	if err := os.MkdirAll(agDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Only SessionStart is present — previously "hook antigravity " false-matched it.
	onlySession := `{"memtwig":{"SessionStart":[{"type":"command","command":"/usr/local/bin/memtwig hook antigravity --event session-start","timeout":5}]}}`
	if err := os.WriteFile(filepath.Join(agDir, "hooks.json"), []byte(onlySession), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Install("antigravity", "/usr/local/bin/memtwig", home, false)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed {
		t.Fatal("expected Changed=true when PreInvocation is missing")
	}
	got, _ := os.ReadFile(filepath.Join(agDir, "hooks.json"))
	if !strings.Contains(string(got), "PreInvocation") {
		t.Fatalf("expected PreInvocation hook to be installed, got:\n%s", string(got))
	}
}
