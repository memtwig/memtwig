package split

import (
	"errors"
	"fmt"
	"github.com/memtwig/memtwig/internal/vault"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/memtwig/memtwig/internal/proposal"
)

const today = "2026-11-30"

func write(t *testing.T, root, rel, content string) {
	t.Helper()
	abs := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, root, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// bullets returns n dated bullet lines of roughly width bytes each.
func bullets(prefix string, n, width int) string {
	var sb strings.Builder
	for i := 0; i < n; i++ {
		line := fmt.Sprintf("- [2026-11-%02d · agent] %s fact %d ", 1+i%28, prefix, i)
		for len(line) < width {
			line += "x"
		}
		sb.WriteString(line + "\n")
	}
	return sb.String()
}

// allFiles returns every .md file under root (relative, slash) with its content.
func allFiles(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".md") {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		out[filepath.ToSlash(rel)] = read(t, root, filepath.ToSlash(rel))
		return nil
	})
	return out
}

// assertConserved checks that every non-empty line of original appears in the
// union of files at least as many times as in the original.
func assertConserved(t *testing.T, original string, files map[string]string, skip func(string) bool) {
	t.Helper()
	have := map[string]int{}
	for _, c := range files {
		for _, l := range strings.Split(c, "\n") {
			have[l]++
		}
	}
	want := map[string]int{}
	for _, l := range strings.Split(original, "\n") {
		if strings.TrimSpace(l) == "" || (skip != nil && skip(l)) {
			continue
		}
		want[l]++
	}
	var missing []string
	for l, n := range want {
		if have[l] < n {
			missing = append(missing, l)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("%d original line(s) lost, first: %q", len(missing), missing[0])
	}
}

func isHeaderDate(l string) bool { return strings.HasPrefix(l, "Aggiornato:") }

func TestSplitByH2SectionsConservesText(t *testing.T) {
	root := t.TempDir()
	note := "# Progetto Alfa\nstato: attivo\nvalido dal: 2026-11-01\n\nAggiornato: 2026-11-20\n\nBreve contesto del progetto.\n\n" +
		"## Stato\n" + bullets("stato", 30, 100) +
		"\n## Decisioni\n" + bullets("decisioni", 30, 100) +
		"\n## Aperti\n" + bullets("aperti", 30, 100) +
		"\n## Fonti\n" + bullets("fonti", 10, 100)
	write(t, root, "progetti/alfa.md", note)

	res, err := Note(root, "progetti/alfa.md", Options{MaxBytes: 4096, Today: today})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.SubNotes) < 4 {
		t.Fatalf("expected one sub-note per section, got %+v", res.SubNotes)
	}
	files := allFiles(t, root)
	for rel, c := range files {
		if len(c) > 4096 {
			t.Fatalf("%s is %d bytes, over the cap", rel, len(c))
		}
		if !strings.Contains(c, "Aggiornato: "+today) {
			t.Fatalf("%s must carry Aggiornato: %s:\n%s", rel, today, c)
		}
	}
	hub := files["progetti/alfa.md"]
	for _, want := range []string{"# Progetto Alfa", "stato: attivo", "Breve contesto del progetto.", "](alfa/stato.md)", "](alfa/decisioni.md)", "## Sezioni"} {
		if !strings.Contains(hub, want) {
			t.Fatalf("hub missing %q:\n%s", want, hub)
		}
	}
	sub := files["progetti/alfa/stato.md"]
	for _, want := range []string{"# Progetto Alfa · Stato", "stato: attivo", "Parte di: [Progetto Alfa](../alfa.md)", "## Stato"} {
		if !strings.Contains(sub, want) {
			t.Fatalf("sub-note missing %q:\n%s", want, sub)
		}
	}
	assertConserved(t, note, files, isHeaderDate)
	if res.BytesBefore != len(note) {
		t.Fatalf("BytesBefore=%d want %d", res.BytesBefore, len(note))
	}
}

func TestSplitWithoutH2ChunksByBlocks(t *testing.T) {
	root := t.TempDir()
	note := "# Server\nstato: attivo\nAggiornato: 2026-11-25\n\n" + bullets("server", 120, 110)
	write(t, root, "infra/server.md", note)
	res, err := Note(root, "infra/server.md", Options{MaxBytes: 4096, Today: today})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.SubNotes) < 3 || len(res.StillOversize) > 0 {
		t.Fatalf("expected several parts all under cap, got %+v", res)
	}
	files := allFiles(t, root)
	for rel, c := range files {
		if len(c) > 4096 {
			t.Fatalf("%s over cap (%d)", rel, len(c))
		}
	}
	assertConserved(t, note, files, isHeaderDate)
}

func TestSplitUsesH3WhenASectionIsTooBig(t *testing.T) {
	root := t.TempDir()
	note := "# Piano\nAggiornato: 2026-11-01\n\n## Parte unica\n\n### Uno\n" + bullets("uno", 25, 100) + "\n### Due\n" + bullets("due", 25, 100) + "\n### Tre\n" + bullets("tre", 25, 100)
	write(t, root, "progetti/piano.md", note)
	res, err := Note(root, "progetti/piano.md", Options{MaxBytes: 4096, Today: today})
	if err != nil {
		t.Fatal(err)
	}
	files := allFiles(t, root)
	for _, s := range res.SubNotes {
		c := files[s.Path]
		if strings.Count(c, "### ") != 1 {
			t.Fatalf("expected each part to hold exactly one H3 group, %s:\n%s", s.Path, c)
		}
	}
	assertConserved(t, note, files, isHeaderDate)
}

func TestSplitKeepsCodeFencesTogether(t *testing.T) {
	root := t.TempDir()
	fence := "```\n" + strings.Repeat("echo line\n\n", 60) + "```\n"
	note := "# Doc\nAggiornato: 2026-11-01\n\n" + bullets("a", 20, 100) + "\n" + fence + "\n" + bullets("b", 20, 100)
	write(t, root, "infra/doc.md", note)
	if _, err := Note(root, "infra/doc.md", Options{MaxBytes: 4096, Today: today}); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range allFiles(t, root) {
		if strings.Contains(c, fence) {
			found = true
		}
	}
	if !found {
		t.Fatal("code fence was cut in two")
	}
}

func TestSplitArchivesSupersededLinesFirst(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "progetti", "archivio"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := "- [2026-10-01 · agent] SUPERATO: prezzo 29 €, ora vale la riga del 2026-10-08.\n  dettaglio della riga vecchia\n" +
		"- [2026-10-02 · agent] Prezzi 29/19 € superati dal 49/19 del 2026-10-08.\n" +
		"- ~~[2026-10-03 · agent] vecchio endpoint~~\n"
	keep := "- [2026-10-08 · agent] Prezzo attuale 49 €.\n- [2026-10-09 · agent] Identificare duplicati e materiali obsoleti.\n"
	note := "# Shop\nAggiornato: 2026-11-01\n\n" + old + keep + bullets("pad", 40, 100)
	write(t, root, "progetti/shop.md", note)

	// The note is just over the cap and archiving the superseded lines is enough.
	res, err := Note(root, "progetti/shop.md", Options{MaxBytes: len(note) - 100, Today: today})
	if err != nil {
		t.Fatal(err)
	}
	if res.ArchivedLines != 4 || res.ArchivePath != "progetti/archivio/shop.md" {
		t.Fatalf("unexpected archive result: %+v", res)
	}
	if len(res.SubNotes) != 0 {
		t.Fatalf("archiving alone was enough, no split expected: %+v", res.SubNotes)
	}
	live := read(t, root, "progetti/shop.md")
	arch := read(t, root, "progetti/archivio/shop.md")
	if strings.Contains(live, "SUPERATO") || strings.Contains(live, "superati dal") || strings.Contains(live, "~~") {
		t.Fatalf("superseded lines left in live note:\n%s", live)
	}
	if !strings.Contains(live, "Prezzo attuale 49") || !strings.Contains(live, "materiali obsoleti") {
		t.Fatalf("current lines must stay:\n%s", live)
	}
	if !strings.Contains(live, "progetti/archivio/shop.md") || !strings.Contains(live, "Aggiornato: "+today) {
		t.Fatalf("live note needs a dated pointer and fresh date:\n%s", live)
	}
	if !strings.Contains(arch, "  dettaglio della riga vecchia") {
		t.Fatalf("continuation lines must move with their bullet:\n%s", arch)
	}
	assertConserved(t, note, allFiles(t, root), isHeaderDate)
}

func TestUppercaseSuperatoMidSentenceStaysLive(t *testing.T) {
	root := t.TempDir()
	live := "- [2026-11-20 · agent] Limite API SUPERATO ieri, da alzare.\n"
	note := "# Budget\nAggiornato: 2026-11-01\n\n" + live + bullets("pad", 40, 100)
	write(t, root, "progetti/budget.md", note)
	res, err := Note(root, "progetti/budget.md", Options{MaxBytes: len(note) - 100, Today: today})
	if err != nil {
		t.Fatal(err)
	}
	if res.ArchivedLines != 0 {
		t.Fatalf("mid-sentence SUPERATO means exceeded, nothing to archive: %+v", res)
	}
	assertConserved(t, note, allFiles(t, root), isHeaderDate)
}

func TestArchiveDirFollowsVaultConvention(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "infra", "archivio"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := archiveRel(root, "clienti/x.md"); got != "clienti/archivio/x.md" {
		t.Fatalf("vault uses archivio elsewhere, got %s", got)
	}
	if err := os.MkdirAll(filepath.Join(root, "clienti", "archive"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := archiveRel(root, "clienti/x.md"); got != "clienti/archive/x.md" {
		t.Fatalf("existing sibling archive/ wins, got %s", got)
	}
	empty := t.TempDir()
	if got := archiveRel(empty, "x.md"); got != "archive/x.md" {
		t.Fatalf("default is archive/, got %s", got)
	}
}

func TestSplitRewritesRelativeLinks(t *testing.T) {
	root := t.TempDir()
	note := "# Roadmap\nAggiornato: 2026-11-01\n\n## Temi\n- vedi [backend](aevel-backend.md) e [cliente](../clienti/rossi.md#stato), [web](https://example.com/a.md), [qui](#temi)\n" + bullets("temi", 40, 100) + "\n## Altro\n" + bullets("altro", 40, 100)
	write(t, root, "progetti/roadmap.md", note)
	if _, err := Note(root, "progetti/roadmap.md", Options{MaxBytes: 4096, Today: today}); err != nil {
		t.Fatal(err)
	}
	var sub string
	for rel, c := range allFiles(t, root) {
		if strings.HasPrefix(rel, "progetti/roadmap/") && strings.Contains(c, "[backend]") {
			sub = c
		}
	}
	for _, want := range []string{"[backend](../aevel-backend.md)", "[cliente](../../clienti/rossi.md#stato)", "[web](https://example.com/a.md)", "[qui](#temi)"} {
		if !strings.Contains(sub, want) {
			t.Fatalf("missing rewritten link %q in:\n%s", want, sub)
		}
	}
}

func TestSplitDryRunWritesNothing(t *testing.T) {
	root := t.TempDir()
	note := "# N\nAggiornato: 2026-11-01\n\n## A\n" + bullets("a", 50, 100) + "\n## B\n" + bullets("b", 50, 100)
	write(t, root, "progetti/n.md", note)
	before := allFiles(t, root)
	res, err := Note(root, "progetti/n.md", Options{MaxBytes: 4096, Today: today, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.DryRun || len(res.SubNotes) == 0 {
		t.Fatalf("dry run must still report the plan: %+v", res)
	}
	after := allFiles(t, root)
	if len(after) != len(before) || after["progetti/n.md"] != note {
		t.Fatal("dry run changed files")
	}
}

func TestSplitUnderCapIsNoop(t *testing.T) {
	root := t.TempDir()
	write(t, root, "progetti/small.md", "# S\nAggiornato: 2026-11-01\n\n- fact\n")
	res, err := Note(root, "progetti/small.md", Options{MaxBytes: 8192, Today: today})
	if err != nil || res.Skipped == "" {
		t.Fatalf("expected skip for small note, got %+v err=%v", res, err)
	}
}

func TestSplitOwnerLockedNeedsApproval(t *testing.T) {
	root := t.TempDir()
	note := "# Persona\nproprietario: vittorio\nAggiornato: 2026-11-01\n\n## A\n" + bullets("a", 50, 100) + "\n## B\n" + bullets("b", 50, 100)
	write(t, root, "persona/p.md", note)
	if _, err := Note(root, "persona/p.md", Options{MaxBytes: 4096, Today: today}); !errors.Is(err, ErrOwnerLocked) {
		t.Fatalf("expected ErrOwnerLocked, got %v", err)
	}
	if read(t, root, "persona/p.md") != note {
		t.Fatal("owner-locked note was modified")
	}

	// The vault-wide pass turns it into a split proposal that approval applies.
	rep, err := All(root, AllOptions{Options: Options{MaxBytes: 4096, Today: today}, DirectWrite: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Proposed) != 1 || rep.Proposed[0].ProposalID == "" {
		t.Fatalf("expected one split proposal, got %+v", rep)
	}
	id := rep.Proposed[0].ProposalID
	if _, err := proposal.Decide(root, id, "approve", "split keeps all text"); err != nil {
		t.Fatalf("approve split: %v", err)
	}
	if hub := read(t, root, "persona/p.md"); len(hub) > 4096 || !strings.Contains(hub, "proprietario: vittorio") {
		t.Fatalf("approved split must shrink the hub and keep the owner line:\n%s", hub)
	}
	assertConserved(t, note, allFiles(t, root), isHeaderDate)
}

func TestSplitProposalGoesStaleWhenNoteChanges(t *testing.T) {
	root := t.TempDir()
	note := "# P\nproprietario: vittorio\nAggiornato: 2026-11-01\n\n## A\n" + bullets("a", 50, 100) + "\n## B\n" + bullets("b", 50, 100)
	write(t, root, "persona/p.md", note)
	rep, err := All(root, AllOptions{Options: Options{MaxBytes: 4096, Today: today}, DirectWrite: true})
	if err != nil || len(rep.Proposed) != 1 {
		t.Fatalf("rep=%+v err=%v", rep, err)
	}
	write(t, root, "persona/p.md", note+"- [2026-11-30 · vittorio] new line\n")
	if _, err := proposal.Decide(root, rep.Proposed[0].ProposalID, "approve", "x"); !errors.Is(err, proposal.ErrStale) {
		t.Fatalf("expected stale, got %v", err)
	}
}

func TestAllSplitsOversizeAndRespectsExemptions(t *testing.T) {
	root := t.TempDir()
	big := func(title string) string {
		return "# " + title + "\nAggiornato: 2026-11-01\n\n## A\n" + bullets("a", 50, 100) + "\n## B\n" + bullets("b", 50, 100)
	}
	write(t, root, "progetti/big.md", big("Big"))
	write(t, root, "decisions/2026-11.md", big("Decisions"))
	write(t, root, "riferimenti/manuale.md", big("Manuale"))
	write(t, root, "progetti/small.md", "# Small\nAggiornato: 2026-11-01\n\n- ok\n")
	write(t, root, "progetti/archivio/vecchio.md", big("Vecchio"))

	rep, err := All(root, AllOptions{Options: Options{MaxBytes: 4096, Today: today}, DirectWrite: true, Exempt: []string{"riferimenti/**"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Split) != 1 || rep.Split[0].Path != "progetti/big.md" {
		t.Fatalf("expected only progetti/big.md split, got %+v", rep)
	}
	if read(t, root, "riferimenti/manuale.md") != big("Manuale") || read(t, root, "decisions/2026-11.md") != big("Decisions") {
		t.Fatal("exempt notes were modified")
	}
	left, err := Oversize(root, 4096, []string{"riferimenti/**"})
	if err != nil || len(left) != 0 {
		t.Fatalf("expected no oversize notes left, got %v err=%v", left, err)
	}
}

func TestAllInProposeVaultOnlyProposes(t *testing.T) {
	root := t.TempDir()
	note := "# Big\nAggiornato: 2026-11-01\n\n## A\n" + bullets("a", 50, 100) + "\n## B\n" + bullets("b", 50, 100)
	write(t, root, "progetti/big.md", note)
	rep, err := All(root, AllOptions{Options: Options{MaxBytes: 4096, Today: today}, DirectWrite: false})
	if err != nil || len(rep.Proposed) != 1 || len(rep.Split) != 0 {
		t.Fatalf("rep=%+v err=%v", rep, err)
	}
	if read(t, root, "progetti/big.md") != note {
		t.Fatal("propose-mode vault must not be written")
	}
	// A second pass does not open a duplicate proposal.
	rep2, err := All(root, AllOptions{Options: Options{MaxBytes: 4096, Today: today}, DirectWrite: false})
	if err != nil || len(rep2.Proposed) != 1 || rep2.Proposed[0].ProposalID != rep.Proposed[0].ProposalID {
		t.Fatalf("second pass must reuse the open proposal: %+v err=%v", rep2, err)
	}
	open, _ := proposal.List(root, false)
	if len(open) != 1 {
		t.Fatalf("expected exactly one open proposal, got %d", len(open))
	}
}

func TestIsExempt(t *testing.T) {
	cases := map[string]bool{
		"decisions/2026-11.md":         true,
		"decisioni/2026-11.md":         true,
		"progetti/archivio/x.md":       true,
		"progetti/archive/x.md":        true,
		"private/x.md":                 true,
		"index.md":                     true,
		"progetti/talia/plan.md":       true,
		"progetti/talia.md":            false,
		"progetti/x.md":                false,
		"persona/preferenze-lavoro.md": false,
	}
	for rel, want := range cases {
		if got := IsExempt(rel, []string{"progetti/talia/**"}); got != want {
			t.Errorf("IsExempt(%q)=%v want %v", rel, got, want)
		}
	}
}

func TestSplitRegeneratesManagedIndex(t *testing.T) {
	root := t.TempDir()
	if err := vault.Init(root); err != nil {
		t.Fatal(err)
	}
	note := "# Big\nAggiornato: 2026-11-20\n\n## Uno\n" + bullets("- [2026-11-01 · a] uno", 60, 120) + "\n## Due\n" + bullets("- [2026-11-02 · a] due", 60, 120)
	write(t, root, "progetti/big.md", note)
	if _, err := Note(root, "progetti/big.md", Options{MaxBytes: 8192, Today: "2026-11-30"}); err != nil {
		t.Fatal(err)
	}
	idx := read(t, root, "index.md")
	if !strings.Contains(idx, "progetti/big/uno.md") || !strings.Contains(idx, "progetti/big/due.md") {
		t.Fatalf("index.md (managed by memtwig) must list the new sub-notes:\n%s", idx)
	}
}

func TestSplitLeavesHandKeptIndexAlone(t *testing.T) {
	root := t.TempDir()
	write(t, root, "index.md", "# Indice a mano\n- [big](progetti/big.md)\n")
	note := "# Big\nAggiornato: 2026-11-20\n\n## Uno\n" + bullets("- [2026-11-01 · a] uno", 60, 120) + "\n## Due\n" + bullets("- [2026-11-02 · a] due", 60, 120)
	write(t, root, "progetti/big.md", note)
	if _, err := Note(root, "progetti/big.md", Options{MaxBytes: 8192, Today: "2026-11-30"}); err != nil {
		t.Fatal(err)
	}
	if got := read(t, root, "index.md"); got != "# Indice a mano\n- [big](progetti/big.md)\n" {
		t.Fatalf("hand-kept index.md must not be rewritten (the hub keeps the old path):\n%s", got)
	}
}

func TestSubNoteCarriesDescriptionBeforeBackLink(t *testing.T) {
	root := t.TempDir()
	note := "# Preferenze\nstato: attivo\ndescrizione: come vuole le cose fatte\nAggiornato: 2026-11-20\n\n## Formato risposte\n" + bullets("- [2026-11-01 · a] formato", 60, 120) + "\n## Strumenti\n" + bullets("- [2026-11-02 · a] strumenti", 60, 120)
	write(t, root, "persona/preferenze.md", note)
	res, err := Note(root, "persona/preferenze.md", Options{MaxBytes: 8192, Today: "2026-11-30"})
	if err != nil || len(res.SubNotes) == 0 {
		t.Fatalf("split failed: %v %+v", err, res)
	}
	sub := read(t, root, res.SubNotes[0].Path)
	desc := strings.Index(sub, "descrizione: Formato risposte (parte di Preferenze)")
	back := strings.Index(sub, "Parte di: [Preferenze](../preferenze.md)")
	if strings.Contains(sub, "come vuole le cose fatte") {
		t.Fatalf("the parent's own description must stay on the hub only:\n%s", sub[:300])
	}
	if desc < 0 || back < 0 || desc > back {
		t.Fatalf("sub-note needs a descrizione: line before the back-link:\n%s", sub[:300])
	}
	en := "# Prefs\nstatus: active\nupdated: 2026-11-20\n\n## Format\n" + bullets("- [2026-11-01 · a] format", 60, 120) + "\n## Tools\n" + bullets("- [2026-11-02 · a] tools", 60, 120)
	write(t, root, "persona/prefs.md", en)
	res, err = Note(root, "persona/prefs.md", Options{MaxBytes: 8192, Today: "2026-11-30"})
	if err != nil || len(res.SubNotes) == 0 {
		t.Fatalf("split failed: %v", err)
	}
	if sub := read(t, root, res.SubNotes[0].Path); !strings.Contains(sub, "description: Format (part of Prefs)") {
		t.Fatalf("English note needs description: line:\n%s", sub[:300])
	}
}
