package server

import "testing"

// P0-3: dot-prefixed segments (.episodes/ included) never become graph nodes.
func TestHiddenGraphDirDotSegments(t *testing.T) {
	for _, rel := range []string{
		".episodes/default.jsonl",
		".episodes/work.jsonl",
		"projects/.hidden/note.md",
		".git/config.md",
		"projects/.cache/x.md",
	} {
		if !hiddenGraphDir(rel) {
			t.Fatalf("hiddenGraphDir(%q) = false, want true", rel)
		}
	}
	for _, rel := range []string{
		"projects/visible.md",
		"index.md",
		"persona/profile.md",
		"decisions/2026-01.md",
	} {
		if hiddenGraphDir(rel) {
			t.Fatalf("hiddenGraphDir(%q) = true, want false", rel)
		}
	}
}
