package episodic

import (
	"fmt"
	"testing"
)

func TestMergeBlockDoesNotDeadlockWhenLeftHalfAllForgotten(t *testing.T) {
	root := t.TempDir()
	// Add 32 episodes so [0, 32) is a merge block with [0, 16) and [16, 32) children.
	for i := 0; i < 32; i++ {
		if _, err := Add(root, "default", "2026-12-21", fmt.Sprintf("episode %d", i)); err != nil {
			t.Fatal(err)
		}
	}
	// Summarize the right half [16, 32).
	if _, err := Compress(root, "default", 16, 32, "summary of right half"); err != nil {
		t.Fatal(err)
	}
	// Forget every episode in the left half [0, 16).
	for i := 0; i < 16; i++ {
		if _, err := Forget(root, "default", i, i+1); err != nil {
			t.Fatal(err)
		}
	}
	st, err := LoadState(root, "default")
	if err != nil {
		t.Fatal(err)
	}
	var found *PendingBlock
	for _, b := range PendingNodes(st) {
		if b.Start == 0 && b.End == 32 {
			cp := b
			found = &cp
			break
		}
	}
	if found == nil || !found.Ready {
		t.Fatalf("expected [0, 32) to be Ready despite all-forgotten left half, got %+v", found)
	}
	if len(found.Inputs) != 1 || found.Inputs[0] != "summary of right half" {
		t.Fatalf("unexpected inputs for [0, 32): %+v", found.Inputs)
	}
}

func TestDuplicateIdxOnGitMergeAppendsInsteadOfOverwriting(t *testing.T) {
	st := &State{}
	idx0 := 0
	applyRecord(st, rawRecord{Type: RecordEpisode, Idx: &idx0, Date: "2026-12-21", Text: "machine A", CreatedAt: "2026-12-21T10:00:00Z"})
	applyRecord(st, rawRecord{Type: RecordEpisode, Idx: &idx0, Date: "2026-12-21", Text: "machine B", CreatedAt: "2026-12-21T10:01:00Z"})
	if len(st.Episodes) != 2 {
		t.Fatalf("expected 2 preserved episodes on duplicate idx merge, got %d", len(st.Episodes))
	}
	if st.Episodes[0].Text != "machine A" || st.Episodes[1].Text != "machine B" {
		t.Fatalf("unexpected episode texts: %+v", st.Episodes)
	}
}
