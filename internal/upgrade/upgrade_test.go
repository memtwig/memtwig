package upgrade_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/curator"
	"github.com/memtwig/memtwig/internal/proposal"
	"github.com/memtwig/memtwig/internal/scope"
	"github.com/memtwig/memtwig/internal/upgrade"
)

func testVault(t *testing.T) (*config.Config, []scope.ActiveVault, string) {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "projects"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Vaults["personal"] = config.VaultConfig{Path: root, Kind: "personal", DefaultWrite: "direct"}
	targets := []scope.ActiveVault{{Name: "personal", Config: cfg.Vaults["personal"], FullAccess: true}}
	return cfg, targets, root
}

func TestDocsAreCompiledAndInSync(t *testing.T) {
	want, err := os.ReadFile("../../docs/upgrade.md")
	if err != nil {
		t.Fatal(err)
	}
	if upgrade.Docs != string(want) {
		t.Fatalf("internal/upgrade/notes.go is stale: run go generate ./internal/upgrade")
	}
}

func TestDocActions(t *testing.T) {
	actions := upgrade.DocActions()
	if len(actions) == 0 {
		t.Fatal("no actions parsed from docs")
	}
	var routine *upgrade.DocAction
	for i := range actions {
		if actions[i].Check == "routine" {
			routine = &actions[i]
		}
	}
	if routine == nil {
		t.Fatal("no routine action")
	}
	if routine.Revision != upgrade.RoutineRevision {
		t.Fatalf("routine revision in docs = %q, binary = %q", routine.Revision, upgrade.RoutineRevision)
	}
	if !strings.Contains(routine.Command, "curate --print-routine") {
		t.Fatalf("routine command = %q", routine.Command)
	}
	if !strings.HasPrefix(curator.NightlyRoutinePrompt(), "<!-- memtwig-routine: "+upgrade.RoutineRevision+" -->") {
		t.Fatalf("nightly routine does not start with the %s marker", upgrade.RoutineRevision)
	}
}

func TestDocActionsForVersion(t *testing.T) {
	if got := upgrade.DocActionsFor("1.6.9"); len(got) != 0 {
		t.Fatalf("actions before 1.7.0 = %d, want 0", len(got))
	}
	all := upgrade.DocActions()
	if len(all) == 0 {
		t.Fatal("expected documented actions")
	}
	// The newest documented version sees every action.
	newest := all[0].Since
	for _, a := range all {
		if compareVersions(a.Since, newest) > 0 {
			newest = a.Since
		}
	}
	if got := upgrade.DocActionsFor(newest); len(got) != len(all) {
		t.Fatalf("actions for %s = %d, want %d", newest, len(got), len(all))
	}
	// An older version never sees an action introduced later.
	for _, a := range upgrade.DocActionsFor("1.7.1") {
		if compareVersions(a.Since, "1.7.1") > 0 {
			t.Fatalf("1.7.1 sees newer action %s (since %s)", a.ID, a.Since)
		}
	}
}

// compareVersions orders dotted numeric versions.
func compareVersions(a, b string) int {
	pa, pb := strings.SplitN(a, ".", 3), strings.SplitN(b, ".", 3)
	for i := 0; i < 3; i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

func TestCheckReadsLiveState(t *testing.T) {
	cfg, targets, root := testVault(t)

	small := "# Small\nstato: attivo\n\nAggiornato: 2026-11-30\n\n- fact\n"
	if err := os.WriteFile(filepath.Join(root, "projects", "small.md"), []byte(small), 0o644); err != nil {
		t.Fatal(err)
	}
	big := "# Big\nstato: attivo\n\nAggiornato: 2026-11-30\n\n" + strings.Repeat("- long line of text\n", 600)
	if err := os.WriteFile(filepath.Join(root, "projects", "big.md"), []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, _, err := proposal.Add(root, proposal.Proposal{
		Kind: "append", Path: "projects/small.md", Content: "- [2026-11-30 · agent] recent",
		Reason: "recent", Author: "test", CreatedAt: time.Now().Format("2006-01-02"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := proposal.Add(root, proposal.Proposal{
		Kind: "append", Path: "projects/big.md", Content: "- [2026-11-30 · agent] old",
		Reason: "old", Author: "test", CreatedAt: "2020-01-01",
	}); err != nil {
		t.Fatal(err)
	}

	db := filepath.Join(t.TempDir(), "index.db")
	rep, err := upgrade.Check(cfg, targets, db, "1.7.1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if rep.OpenProposals != 2 || rep.ExpirableProposals != 1 {
		t.Fatalf("proposals: open=%d expirable=%d", rep.OpenProposals, rep.ExpirableProposals)
	}
	if rep.OversizeNotes != 1 || len(rep.Vaults[0].OversizeNotes) != 1 {
		t.Fatalf("oversize=%d %v", rep.OversizeNotes, rep.Vaults[0].OversizeNotes)
	}
	if !rep.Vaults[0].IndexStale || rep.StaleIndexes != 1 {
		t.Fatalf("missing index must be stale: %+v", rep.Vaults[0])
	}
	if rep.Pending != 3 {
		t.Fatalf("pending=%d, want 3 (proposals, oversize, index)", rep.Pending)
	}
	text := upgrade.FormatText(rep)
	for _, needle := range []string{"[ ] Decide open proposals", "[ ] Split notes", "[ ] Refresh the search index", "1 expire"} {
		if !strings.Contains(text, needle) {
			t.Errorf("text missing %q:\n%s", needle, text)
		}
	}
}

func TestCheckCleanVault(t *testing.T) {
	cfg, targets, root := testVault(t)
	note := "# Clean\nstato: attivo\n\nAggiornato: 2026-11-30\n\n- fact\n"
	if err := os.WriteFile(filepath.Join(root, "projects", "clean.md"), []byte(note), 0o644); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(t.TempDir(), "index.db")
	if err := os.WriteFile(db, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Minute)
	if err := os.Chtimes(db, future, future); err != nil {
		t.Fatal(err)
	}
	rep, err := upgrade.Check(cfg, targets, db, "1.7.1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if rep.Pending != 0 {
		t.Fatalf("clean vault pending=%d: %s", rep.Pending, upgrade.FormatText(rep))
	}
	if summary := upgrade.PendingSummary(cfg, targets, db, "1.7.1", time.Now()); summary != "" {
		t.Fatalf("clean vault summary = %q", summary)
	}
}

func TestNoticeOnceAndEnvSilence(t *testing.T) {
	t.Setenv("MEMTWIG_CACHE_DIR", t.TempDir())
	var out bytes.Buffer
	upgrade.MaybeNotice(&out, "1.7.1")
	first := out.String()
	if !strings.Contains(first, "1.7.1") || !strings.Contains(first, "memtwig upgrade") {
		t.Fatalf("first notice = %q", first)
	}
	if strings.Count(strings.TrimRight(first, "\n"), "\n") > 2 {
		t.Fatalf("notice must be at most 3 lines: %q", first)
	}
	out.Reset()
	upgrade.MaybeNotice(&out, "1.7.1")
	if out.Len() != 0 {
		t.Fatalf("second notice = %q, want silence", out.String())
	}
	out.Reset()
	upgrade.MaybeNotice(&out, "1.7.2")
	if !strings.Contains(out.String(), "previous run: 1.7.1") {
		t.Fatalf("changed version notice = %q", out.String())
	}

	t.Setenv("MEMTWIG_CACHE_DIR", t.TempDir())
	t.Setenv("MEMTWIG_NO_NOTICE", "1")
	out.Reset()
	upgrade.MaybeNotice(&out, "1.8.0")
	if out.Len() != 0 {
		t.Fatalf("MEMTWIG_NO_NOTICE notice = %q", out.String())
	}
}

func TestNoticeSurvivesUnwritableCacheDir(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "cache")
	if err := os.WriteFile(blocker, []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MEMTWIG_CACHE_DIR", blocker)
	var out bytes.Buffer
	upgrade.MaybeNotice(&out, "9.9.9")
	if !strings.Contains(out.String(), "9.9.9") {
		t.Fatalf("unwritable cache dir suppressed the notice: %q", out.String())
	}
}
