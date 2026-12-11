package vault

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// P1-7: freshly scaffolded vaults ignore the episodic flock file.
func TestInitGitignoreCoversEpisodesLock(t *testing.T) {
	root := filepath.Join(t.TempDir(), "vault")
	if err := InitWithOptions(root, InitOptions{NoScaffold: true}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(root, ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), ".episodes/.lock") {
		t.Fatalf("generated .gitignore missing .episodes/.lock:\n%s", b)
	}
}
