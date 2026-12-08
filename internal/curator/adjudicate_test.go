package curator_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/memtwig/memtwig/internal/curator"
)

func TestAutoApplyGuardProvenanceAndLocks(t *testing.T) {
	root := t.TempDir()
	writeV3(t, root, "clients/acme.md", "---\nstatus: active\n---\n# Acme\n\nIl sito gira sul VPS `vps-nord-2`.\nReferente: Mario.\n")
	writeV3(t, root, "infra/servers.md", "---\nstatus: active\n---\n# Server\n\nIl VPS `vps-nord-2` è dismesso, Acme ora su `orione`.\n")
	writeV3(t, root, "imported/chatgpt/a.md", "---\nstatus: active\n---\n# Chat\n\nAcme gira su Vercel.\n")
	writeV3(t, root, "clients/locked.md", "---\nowner: vittorio\nstatus: active\n---\n# Locked\n\nIl sito gira sul VPS `vps-nord-2`.\n")
	writeV3(t, root, "persona/profile.md", "# P\n\nIl sito gira sul VPS `vps-nord-2`.\n")

	ok := curator.Adjudication{NoteA: "clients/acme.md", NoteB: "infra/servers.md", Verdict: curator.VerdictSupersede, StaleNote: "clients/acme.md", Needle: "gira sul VPS `vps-nord-2`"}
	if why := curator.AutoApplyGuard(root, ok); why != "" {
		t.Fatalf("valid supersede refused: %s", why)
	}
	cases := map[string]curator.Adjudication{
		"noop":       {NoteA: ok.NoteA, NoteB: ok.NoteB, Verdict: curator.VerdictNoop},
		"flag":       {NoteA: ok.NoteA, NoteB: ok.NoteB, Verdict: curator.VerdictFlagConflict, StaleNote: ok.StaleNote, Needle: ok.Needle},
		"foreign":    {NoteA: ok.NoteA, NoteB: ok.NoteB, Verdict: curator.VerdictSupersede, StaleNote: "clients/other.md", Needle: ok.Needle},
		"short":      {NoteA: ok.NoteA, NoteB: ok.NoteB, Verdict: curator.VerdictSupersede, StaleNote: ok.StaleNote, Needle: "VPS"},
		"owner":      {NoteA: "clients/locked.md", NoteB: "infra/servers.md", Verdict: curator.VerdictSupersede, StaleNote: "clients/locked.md", Needle: ok.Needle},
		"persona":    {NoteA: "persona/profile.md", NoteB: "infra/servers.md", Verdict: curator.VerdictSupersede, StaleNote: "persona/profile.md", Needle: ok.Needle},
		"imported":   {NoteA: "clients/acme.md", NoteB: "imported/chatgpt/a.md", Verdict: curator.VerdictSupersede, StaleNote: "clients/acme.md", Needle: ok.Needle},
		"no-match":   {NoteA: ok.NoteA, NoteB: ok.NoteB, Verdict: curator.VerdictSupersede, StaleNote: ok.StaleNote, Needle: "testo che non esiste"},
		"header-hit": {NoteA: ok.NoteA, NoteB: ok.NoteB, Verdict: curator.VerdictSupersede, StaleNote: ok.StaleNote, Needle: "status: active"},
	}
	for name, adj := range cases {
		if why := curator.AutoApplyGuard(root, adj); why == "" {
			t.Errorf("%s: guard allowed %+v", name, adj)
		}
	}
	n, err := curator.ApplyAdjudication(root, ok)
	if err != nil || n != 1 {
		t.Fatalf("apply: %d %v", n, err)
	}
	live, _ := os.ReadFile(filepath.Join(root, "clients", "acme.md"))
	arch, _ := os.ReadFile(filepath.Join(root, "clients", "archive", "acme.md"))
	if strings.Contains(string(live), "vps-nord-2") || !strings.Contains(string(live), "Referente: Mario.") || !strings.Contains(string(arch), "Il sito gira sul VPS `vps-nord-2`.") {
		t.Fatalf("lossless move failed:\nlive=%s\narch=%s", live, arch)
	}
}
