package proposal

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProposalRejectsTraversalAndHiddenPaths(t *testing.T) {
	root := t.TempDir()
	for _, bad := range []string{"../../.bashrc", "persona/../../etc/passwd", ".git/hooks/pre-commit", ".episodes/default.jsonl", ".curator/proposals.json"} {
		if _, _, err := Add(root, Proposal{Kind: "create", Path: bad, Content: "x"}); err == nil {
			t.Errorf("Add(%q) should fail", bad)
		}
	}
}

func TestProposalApproveRestoresPrivateBlocksAndMasksDiff(t *testing.T) {
	root := t.TempDir()
	notePath := filepath.Join(root, "persona", "bio.md")
	if err := os.MkdirAll(filepath.Dir(notePath), 0o755); err != nil {
		t.Fatal(err)
	}
	orig := "# Bio\n\nPublic line\n<private>\nline1\nline2\nline3\nSUPER_SECRET_PRIVATE\n</private>\nTail\n"
	if err := os.WriteFile(notePath, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}

	// Store proposal with placeholder (no raw private content in proposals.json).
	maskedUpdate := "# Bio\n\nUpdated public line\n[memtwig:private-block-hidden]\nTail\n"
	p, created, err := Add(root, Proposal{Kind: "update", Path: "persona/bio.md", Content: maskedUpdate, Reason: "update public line"})
	if err != nil || !created {
		t.Fatalf("Add failed: created=%v err=%v", created, err)
	}
	rawJSON, _ := os.ReadFile(filepath.Join(root, ".curator", "proposals.json"))
	if strings.Contains(string(rawJSON), "SUPER_SECRET_PRIVATE") {
		t.Fatal("proposals.json must not contain raw <private> content")
	}
	diff := FormatDiff(root, p)
	if strings.Contains(diff, "SUPER_SECRET_PRIVATE") {
		t.Fatalf("FormatDiff leaked private block content: %s", diff)
	}
	if _, err := Approve(root, p.ID); err != nil {
		t.Fatalf("Approve failed: %v", err)
	}
	after, _ := os.ReadFile(notePath)
	if !strings.Contains(string(after), "SUPER_SECRET_PRIVATE") || !strings.Contains(string(after), "Updated public line") {
		t.Fatalf("Approve must restore private block and apply edit, got:\n%s", string(after))
	}
}

func TestInvalidateProposalDistinctNeedlesDoNotCollide(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "projects", "a.md")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	_ = os.WriteFile(p, []byte("# A\n- old fact one\n- old fact two\n"), 0o644)

	p1, c1, err := Add(root, Proposal{Kind: "invalidate", Path: "projects/a.md", Needle: "old fact one", Content: "superseded"})
	if err != nil || !c1 {
		t.Fatalf("Add p1 failed: %v", err)
	}
	if _, err := Reject(root, p1.ID, "keep for now"); err != nil {
		t.Fatal(err)
	}
	p2, c2, err := Add(root, Proposal{Kind: "invalidate", Path: "projects/a.md", Needle: "old fact two", Content: "superseded"})
	if err != nil || !c2 || p2.ID == p1.ID {
		t.Fatalf("distinct invalidate needle collided: p1=%s p2=%s created=%v err=%v", p1.ID, p2.ID, c2, err)
	}
}
