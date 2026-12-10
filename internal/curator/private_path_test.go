package curator

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIsPrivatePathCurator(t *testing.T) {
	cases := map[string]bool{
		"private/secret.md":     true,
		"Private/secret.md":     true,
		"PRIVATE/sub/x.md":      true,
		"private.md":            false,
		"projects/private/x.md": false, // top segment only
		"projects/alpha.md":     false,
		"":                      false,
	}
	for in, want := range cases {
		if got := IsPrivatePath(in); got != want {
			t.Errorf("IsPrivatePath(%q) = %v, want %v", in, got, want)
		}
	}
}

// Case-variant private notes slip past vault.WalkNotes (exact lowercase skip);
// the curator must still never propose on them or feed them to the profile.
func TestCuratorSkipsCaseVariantPrivateNotes(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) {
		abs := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("Private/stale.md", "---\nstatus: active\nupdated: 2020-01-01\n---\n# Stale\n\ncasevariantsecret77 stale body\n")
	write("projects/live.md", "---\nstatus: active\nupdated: 2026-12-01\n---\n# Live\n\nFresh public fact.\n")

	rep, err := CurateWithOptions("test", root, CurateOptions{
		MaxNoteBytes:       8192,
		StaleDays:          60,
		ProposalMaxAgeDays: 14,
		Now:                time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	if rep.StaleNotes != 0 || rep.ProposalsCreated != 0 {
		t.Fatalf("private stale note produced curator work: %+v", rep)
	}
	propsDir := filepath.Join(root, ".curator", "proposals")
	entries, _ := os.ReadDir(propsDir)
	for _, e := range entries {
		raw, _ := os.ReadFile(filepath.Join(propsDir, e.Name()))
		if strings.Contains(string(raw), "casevariantsecret77") || strings.Contains(string(raw), "Private/stale") {
			t.Fatalf("proposal %s references private note: %s", e.Name(), raw)
		}
	}

	_, recent, err := BuildProfileContext(root, time.Time{}, 100000)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(recent, "casevariantsecret77") || strings.Contains(recent, "Private/stale") {
		t.Fatalf("profile context leaked case-variant private note:\n%s", recent)
	}
}
