package proposal

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeNote(t *testing.T, root, rel, content string) {
	t.Helper()
	abs := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readNote(t *testing.T, root, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func historyLines(t *testing.T, root string) []Proposal {
	t.Helper()
	b, err := os.ReadFile(historyPath(root))
	if err != nil {
		return nil
	}
	var out []Proposal
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if l == "" {
			continue
		}
		var p Proposal
		if err := json.Unmarshal([]byte(l), &p); err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

func TestAddRecordsBaseHash(t *testing.T) {
	root := t.TempDir()
	writeNote(t, root, "projects/a.md", "# A\nold\n")
	p, added, err := Add(root, Proposal{Kind: "update", Path: "projects/a.md", Content: "# A\nnew\n"})
	if err != nil || !added {
		t.Fatalf("Add: added=%v err=%v", added, err)
	}
	if !strings.HasPrefix(p.BaseHash, "sha256:") {
		t.Fatalf("expected sha256 base hash, got %q", p.BaseHash)
	}
	c, _, err := Add(root, Proposal{Kind: "create", Path: "projects/b.md", Content: "# B\n"})
	if err != nil {
		t.Fatal(err)
	}
	if c.BaseHash != BaseAbsent {
		t.Fatalf("expected %q for missing file, got %q", BaseAbsent, c.BaseHash)
	}
}

func TestApproveUpdateOnChangedNoteIsStale(t *testing.T) {
	root := t.TempDir()
	writeNote(t, root, "projects/a.md", "# A\nold\n")
	p, _, err := Add(root, Proposal{Kind: "update", Path: "projects/a.md", Content: "# A\nproposed\n"})
	if err != nil {
		t.Fatal(err)
	}
	writeNote(t, root, "projects/a.md", "# A\nold\n- [2026-11-30 · agent] newer fact\n")

	_, err = Approve(root, p.ID)
	if !errors.Is(err, ErrStale) {
		t.Fatalf("expected ErrStale, got %v", err)
	}
	if got := readNote(t, root, "projects/a.md"); !strings.Contains(got, "newer fact") {
		t.Fatalf("stale approve must not overwrite the note, got %q", got)
	}
	still, ok, _ := Get(root, p.ID)
	if !ok || still.Status != "open" {
		t.Fatalf("stale proposal must stay open for the caller to reject: %+v", still)
	}
}

func TestApproveUpdateOnUnchangedNoteApplies(t *testing.T) {
	root := t.TempDir()
	writeNote(t, root, "projects/a.md", "# A\nold\n")
	p, _, _ := Add(root, Proposal{Kind: "update", Path: "projects/a.md", Content: "# A\nproposed\n"})
	if _, err := Approve(root, p.ID); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if got := readNote(t, root, "projects/a.md"); got != "# A\nproposed\n" {
		t.Fatalf("unexpected content %q", got)
	}
}

func TestCreateOnNowExistingFileIsStale(t *testing.T) {
	root := t.TempDir()
	p, _, _ := Add(root, Proposal{Kind: "create", Path: "projects/new.md", Content: "# New\n"})
	writeNote(t, root, "projects/new.md", "# Someone else wrote it\n")
	if _, err := Approve(root, p.ID); !errors.Is(err, ErrStale) {
		t.Fatalf("expected ErrStale, got %v", err)
	}
}

func TestLegacyProposalsWithoutHash(t *testing.T) {
	root := t.TempDir()
	writeNote(t, root, "projects/a.md", "# A\nold\n")
	all := map[string]Proposal{
		"legacyupd001": {ID: "legacyupd001", Status: "open", Kind: "update", Path: "projects/a.md", Content: "# A\nold rewrite\n", CreatedAt: "2026-11-25"},
		"legacydel001": {ID: "legacydel001", Status: "open", Kind: "delete", Path: "projects/a.md", CreatedAt: "2026-11-25"},
		"legacyapp001": {ID: "legacyapp001", Status: "open", Kind: "append", Path: "projects/b.md", Content: "- [2026-11-25 · agent] fact", CreatedAt: "2026-11-25"},
	}
	if err := saveAll(root, all); err != nil {
		t.Fatal(err)
	}
	if _, err := Approve(root, "legacyupd001"); !errors.Is(err, ErrStale) {
		t.Fatalf("legacy update without hash must be stale, got %v", err)
	}
	if _, err := Approve(root, "legacydel001"); !errors.Is(err, ErrStale) {
		t.Fatalf("legacy delete without hash must be stale, got %v", err)
	}
	if _, err := Approve(root, "legacyapp001"); err != nil {
		t.Fatalf("legacy append must apply, got %v", err)
	}
	if got := readNote(t, root, "projects/b.md"); !strings.Contains(got, "fact") {
		t.Fatalf("append not applied: %q", got)
	}
}

func TestAddRefusesSecondOpenProposalOnSamePath(t *testing.T) {
	root := t.TempDir()
	writeNote(t, root, "projects/a.md", "# A\n")
	first, _, err := Add(root, Proposal{Kind: "append", Path: "projects/a.md", Content: "- one"})
	if err != nil {
		t.Fatal(err)
	}
	_, added, err := Add(root, Proposal{Kind: "update", Path: "/projects/a.md", Content: "# A\ntwo\n"})
	var open *OpenOnPathError
	if added || !errors.As(err, &open) {
		t.Fatalf("expected OpenOnPathError, added=%v err=%v", added, err)
	}
	if len(open.IDs) != 1 || open.IDs[0] != first.ID {
		t.Fatalf("expected existing id %s, got %+v", first.ID, open.IDs)
	}
	if !strings.Contains(err.Error(), first.ID) {
		t.Fatalf("error must name the existing proposal: %v", err)
	}
	list, _ := List(root, false)
	if len(list) != 1 {
		t.Fatalf("expected one open proposal, got %d", len(list))
	}
}

func TestAddSupersedesOpenProposal(t *testing.T) {
	root := t.TempDir()
	writeNote(t, root, "projects/a.md", "# A\n")
	first, _, _ := Add(root, Proposal{Kind: "append", Path: "projects/a.md", Content: "- one"})
	second, added, err := Add(root, Proposal{Kind: "append", Path: "projects/a.md", Content: "- one, corrected", Supersedes: []string{first.ID}})
	if err != nil || !added {
		t.Fatalf("supersede Add: added=%v err=%v", added, err)
	}
	old, _, _ := Get(root, first.ID)
	if old.Status != "rejected" || !strings.Contains(old.Outcome, second.ID) {
		t.Fatalf("superseded proposal must be rejected pointing to the new one: %+v", old)
	}
	list, _ := List(root, false)
	if len(list) != 1 || list[0].ID != second.ID {
		t.Fatalf("expected only the new proposal open, got %+v", list)
	}
}

func TestSupersedeMustCoverAllOpenOnPath(t *testing.T) {
	root := t.TempDir()
	all := map[string]Proposal{
		"aaaaaaaaaaaa": {ID: "aaaaaaaaaaaa", Status: "open", Kind: "append", Path: "projects/a.md", Content: "- x", CreatedAt: "2026-11-25"},
		"bbbbbbbbbbbb": {ID: "bbbbbbbbbbbb", Status: "open", Kind: "append", Path: "projects/a.md", Content: "- y", CreatedAt: "2026-11-27"},
	}
	if err := saveAll(root, all); err != nil {
		t.Fatal(err)
	}
	_, added, err := Add(root, Proposal{Kind: "append", Path: "projects/a.md", Content: "- z", Supersedes: []string{"aaaaaaaaaaaa"}})
	var open *OpenOnPathError
	if added || !errors.As(err, &open) || len(open.IDs) != 1 || open.IDs[0] != "bbbbbbbbbbbb" {
		t.Fatalf("expected refusal naming the uncovered proposal, added=%v err=%v", added, err)
	}
	if p, _, _ := Get(root, "aaaaaaaaaaaa"); p.Status != "open" {
		t.Fatalf("nothing may be closed when Add is refused: %+v", p)
	}
}

func TestStaleRejectionDoesNotBlockReproposal(t *testing.T) {
	root := t.TempDir()
	writeNote(t, root, "projects/a.md", "# A\nv1\n")
	p, _, _ := Add(root, Proposal{Kind: "update", Path: "projects/a.md", Content: "# A\nv2\n"})
	writeNote(t, root, "projects/a.md", "# A\nv1b\n")
	if _, err := Decide(root, p.ID, "approve", "looks right"); !errors.Is(err, ErrStale) {
		t.Fatalf("expected stale, got %v", err)
	}
	if _, err := Decide(root, p.ID, "reject", "stale: note changed"); err != nil {
		t.Fatal(err)
	}
	again, added, err := Add(root, Proposal{Kind: "update", Path: "projects/a.md", Content: "# A\nv2\n"})
	if err != nil || !added || again.Status != "open" {
		t.Fatalf("same content must be re-proposable on the new base: added=%v err=%v p=%+v", added, err, again)
	}
	if again.BaseHash == p.BaseHash {
		t.Fatalf("re-proposal must record the new base hash")
	}
}

func TestDecideValidatesActionAndReason(t *testing.T) {
	root := t.TempDir()
	p, _, _ := Add(root, Proposal{Kind: "append", Path: "projects/a.md", Content: "- x"})
	if _, err := Decide(root, p.ID, "maybe", "x"); err == nil {
		t.Fatal("expected error for unknown action")
	}
	if _, err := Decide(root, p.ID, "reject", "  "); err == nil {
		t.Fatal("expected error for reject without reason")
	}
	got, err := Decide(root, p.ID, "approve", "still true")
	if err != nil || got.Status != "approved" || got.DecisionReason != "still true" {
		t.Fatalf("approve: %+v err=%v", got, err)
	}
	hist := historyLines(t, root)
	if len(hist) != 1 || hist[0].DecisionReason != "still true" {
		t.Fatalf("history must record the decision reason: %+v", hist)
	}
}

func TestExpireClosesOldOpenProposals(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 11, 30, 3, 0, 0, 0, time.UTC)
	all := map[string]Proposal{
		"old000000001": {ID: "old000000001", Status: "open", Kind: "append", Path: "projects/a.md", Content: "- x", CreatedAt: "2026-11-22"},
		"new000000001": {ID: "new000000001", Status: "open", Kind: "append", Path: "projects/b.md", Content: "- y", CreatedAt: "2026-11-25"},
		"bad000000001": {ID: "bad000000001", Status: "open", Kind: "append", Path: "projects/c.md", Content: "- z", CreatedAt: ""},
		"cls000000001": {ID: "cls000000001", Status: "approved", Kind: "append", Path: "projects/d.md", CreatedAt: "2026-10-01"},
	}
	if err := saveAll(root, all); err != nil {
		t.Fatal(err)
	}
	expired, err := Expire(root, 7, now)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, p := range expired {
		ids[p.ID] = true
		if p.Status != StatusExpired || p.ClosedAt != "2026-11-30" {
			t.Fatalf("unexpected expired proposal %+v", p)
		}
	}
	if len(expired) != 2 || !ids["old000000001"] || !ids["bad000000001"] {
		t.Fatalf("expected old and undated proposals expired, got %+v", ids)
	}
	if p, _, _ := Get(root, "new000000001"); p.Status != "open" {
		t.Fatalf("5-day-old proposal must stay open: %+v", p)
	}
	if len(historyLines(t, root)) != 2 {
		t.Fatalf("expired proposals must be written to history")
	}
	if none, _ := Expire(root, 0, now); len(none) != 0 {
		t.Fatalf("maxAgeDays <= 0 disables expiry")
	}
	// An expired proposal can be proposed again later.
	if _, added, err := Add(root, Proposal{Kind: "append", Path: "projects/a.md", Content: "- x"}); err != nil || !added {
		t.Fatalf("expired content must be re-proposable: added=%v err=%v", added, err)
	}
}

func TestFormatDiffShowsOnlyChangedLinesForUpdate(t *testing.T) {
	root := t.TempDir()
	var sb strings.Builder
	sb.WriteString("# A\n")
	for i := 0; i < 40; i++ {
		sb.WriteString("- line " + string(rune('a'+i%26)) + "\n")
	}
	orig := sb.String()
	writeNote(t, root, "projects/a.md", orig)
	changed := strings.Replace(orig, "- line c\n", "- line C changed\n", 1)
	p := Proposal{Kind: "update", Path: "projects/a.md", Content: changed}
	diff := FormatDiff(root, p)
	if !strings.Contains(diff, "- - line c") || !strings.Contains(diff, "+ - line C changed") {
		t.Fatalf("diff must show the changed line:\n%s", diff)
	}
	if strings.Count(diff, "\n") > 15 {
		t.Fatalf("diff must not dump the whole file (%d lines):\n%s", strings.Count(diff, "\n"), diff)
	}
}
