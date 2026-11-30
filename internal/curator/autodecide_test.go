package curator_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/curator"
	"github.com/memtwig/memtwig/internal/proposal"
	"github.com/memtwig/memtwig/internal/vault"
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

func TestCurateExpiresOldProposalsAndSkipsArchiveProposals(t *testing.T) {
	tmp := t.TempDir()
	if err := vault.Init(tmp); err != nil {
		t.Fatal(err)
	}
	writeNote(t, tmp, "projects/a.md", "---\nstatus: active\nupdated: 2026-11-20\n---\n# A\n- fact\n")
	writeNote(t, tmp, "projects/big.md", "---\nstatus: active\nupdated: 2026-11-20\n---\n# Big\n"+strings.Repeat("- fact line\n", 900))
	old, _, err := proposal.Add(tmp, proposal.Proposal{Kind: "append", Path: "projects/a.md", Content: "- old", CreatedAt: "2026-11-01"})
	if err != nil {
		t.Fatal(err)
	}

	rep, err := curator.CurateWithOptions("test", tmp, curator.CurateOptions{
		MaxNoteBytes: 8192, StaleDays: 90, ProposalMaxAgeDays: 7,
		Now: time.Date(2026, 11, 30, 3, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	if rep.ProposalsExpired != 1 || rep.OversizeNotes != 1 {
		t.Fatalf("unexpected report: %+v", rep)
	}
	if len(rep.OversizePaths) != 1 || rep.OversizePaths[0] != "projects/big.md" {
		t.Fatalf("expected oversize path listed, got %+v", rep.OversizePaths)
	}
	got, _, _ := proposal.Get(tmp, old.ID)
	if got.Status != proposal.StatusExpired {
		t.Fatalf("old proposal not expired: %+v", got)
	}
	open, _ := proposal.List(tmp, false)
	for _, p := range open {
		if p.Kind == "archive" {
			t.Fatalf("curate must not queue archive proposals any more (split replaces them): %+v", p)
		}
	}
	if rep.ProposalsOpen != len(open) {
		t.Fatalf("ProposalsOpen=%d, list=%d", rep.ProposalsOpen, len(open))
	}
}

func TestDecideProposalsWithMockLLM(t *testing.T) {
	tmp := t.TempDir()
	writeNote(t, tmp, "projects/keep.md", "# Keep\nAggiornato: 2026-11-20\n- prezzo 49\n")
	writeNote(t, tmp, "projects/drop.md", "# Drop\nAggiornato: 2026-11-20\n- prezzo 49\n")
	writeNote(t, tmp, "projects/moved.md", "# Moved\nAggiornato: 2026-11-20\n- x\n")

	pKeep, _, _ := proposal.Add(tmp, proposal.Proposal{Kind: "append", Path: "projects/keep.md", Content: "- [2026-11-29 · agent] nuovo fatto vero", Reason: "observed"})
	pDrop, _, _ := proposal.Add(tmp, proposal.Proposal{Kind: "append", Path: "projects/drop.md", Content: "- [2026-11-29 · agent] prezzo 29", Reason: "old"})
	pStale, _, _ := proposal.Add(tmp, proposal.Proposal{Kind: "update", Path: "projects/moved.md", Content: "# Moved\n- y\n", Reason: "rewrite"})
	writeNote(t, tmp, "projects/moved.md", "# Moved\nAggiornato: 2026-11-30\n- x\n- z\n")

	calls := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		body, _ := io.ReadAll(r.Body)
		decision := `{"action":"approve","reason":"still true"}`
		if strings.Contains(string(body), "prezzo 29") {
			decision = `{"action":"reject","reason":"contradicts current note (49)"}`
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": decision}}},
		})
	}))
	defer ts.Close()

	rep, err := curator.DecideProposalsWithLLM(context.Background(), tmp, config.LLMConfig{
		Provider: "openai", Endpoint: ts.URL, Model: "m", TimeoutMS: 5000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Approved != 1 || rep.Rejected != 2 || rep.Stale != 1 || rep.Open != 0 {
		t.Fatalf("unexpected decision report: %+v", rep)
	}
	if calls != 2 {
		t.Fatalf("stale proposals are rejected without an LLM call, calls=%d", calls)
	}
	for id, want := range map[string]string{pKeep.ID: proposal.StatusApproved, pDrop.ID: proposal.StatusRejected, pStale.ID: proposal.StatusRejected} {
		got, _, _ := proposal.Get(tmp, id)
		if got.Status != want {
			t.Fatalf("%s: status %s want %s", id, got.Status, want)
		}
	}
	if got, _, _ := proposal.Get(tmp, pStale.ID); !strings.HasPrefix(got.DecisionReason, "stale") {
		t.Fatalf("stale rejection must say so: %q", got.DecisionReason)
	}
	raw, _ := os.ReadFile(filepath.Join(tmp, "projects", "keep.md"))
	if !strings.Contains(string(raw), "nuovo fatto vero") {
		t.Fatal("approved append not applied")
	}
}

func TestDecideProposalsWithLLMLeavesOpenOnBadAnswer(t *testing.T) {
	tmp := t.TempDir()
	writeNote(t, tmp, "projects/a.md", "# A\n- x\n")
	p, _, _ := proposal.Add(tmp, proposal.Proposal{Kind: "append", Path: "projects/a.md", Content: "- y"})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": "not json"}}},
		})
	}))
	defer ts.Close()
	rep, err := curator.DecideProposalsWithLLM(context.Background(), tmp, config.LLMConfig{Provider: "openai", Endpoint: ts.URL, TimeoutMS: 5000})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Open != 1 || len(rep.Errors) != 1 {
		t.Fatalf("a bad LLM answer must leave the proposal open and report it: %+v", rep)
	}
	got, _, _ := proposal.Get(tmp, p.ID)
	if got.Status != proposal.StatusOpen {
		t.Fatalf("status %s", got.Status)
	}
}

func TestNightlyRoutinePromptDecidesEverything(t *testing.T) {
	prompt := curator.NightlyRoutinePrompt()
	if strings.Contains(prompt, "at most") {
		t.Fatal("routine must not cap oversize hygiene any more")
	}
	for _, want := range []string{
		"memtwig split --all-oversize",
		"memory_proposals",
		"memory_proposal_decide",
		"stale",
		"memtwig proposal list --json",
		"zero open proposals",
		"memtwig check --all",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("routine prompt missing %q:\n%s", want, prompt)
		}
	}
	if strings.ContainsAny(prompt, "\u2014\u2013") {
		t.Fatal("routine prompt must not contain em or en dashes")
	}
}

func TestDecideStillLogsWhenProposalIsOpenOnTarget(t *testing.T) {
	tmp := t.TempDir()
	if err := vault.Init(tmp); err != nil {
		t.Fatal(err)
	}
	writeNote(t, tmp, "projects/p.md", "# P\nproprietario: vittorio\nAggiornato: 2026-11-20\n")
	if _, _, err := proposal.Add(tmp, proposal.Proposal{Kind: "append", Path: "projects/p.md", Content: "- other"}); err != nil {
		t.Fatal(err)
	}
	msg, err := curator.Decide(tmp, "P", "Use plan B", "projects/p.md", true)
	if err != nil {
		t.Fatalf("decision must still be logged: %v", err)
	}
	if !strings.Contains(msg, "decision logged") || !strings.Contains(msg, "open proposal") {
		t.Fatalf("unexpected message: %s", msg)
	}
}

func TestCurateSkipsDecisionAlreadyInNote(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"progetti/shop", "decisions"} {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(d)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Decision already written in the note by memory_decide (without the project prefix).
	note := "# Shop\nAggiornato: 2026-11-20\n- [2026-11-29 · decision] Prezzo fisso 49 euro.\n"
	_ = os.WriteFile(filepath.Join(root, "progetti", "shop.md"), []byte(note), 0o644)
	// Another decision only present in a sub-note left by memtwig split.
	_ = os.WriteFile(filepath.Join(root, "progetti", "other.md"), []byte("# Other\nAggiornato: 2026-11-20\n## Sezioni\n- [Prezzi](other/prezzi.md)\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(root, "progetti", "other"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "progetti", "other", "prezzi.md"), []byte("# Other · Prezzi\n- [2026-11-29 · decision] Sconto soci 10%.\n"), 0o644)
	dec := "# Decisioni\n- 2026-11-29 Shop: Prezzo fisso 49 euro. -> progetti/shop.md\n- 2026-11-29 Other: Sconto soci 10%. -> progetti/other.md\n- 2026-11-29 Shop: Spedizione gratis sopra 60 euro. -> progetti/shop.md\n"
	_ = os.WriteFile(filepath.Join(root, "decisions", "2026-11.md"), []byte(dec), 0o644)

	rep, err := curator.Curate("t", root, 8192, 90)
	if err != nil {
		t.Fatal(err)
	}
	open, _ := proposal.List(root, false)
	if rep.UnsyncedDecisions != 1 || len(open) != 1 || !strings.Contains(open[0].Content, "Spedizione gratis") {
		t.Fatalf("only the missing decision must be proposed: unsynced=%d open=%+v", rep.UnsyncedDecisions, open)
	}
}

func TestNightlyRoutineDecidesBeforeSplitting(t *testing.T) {
	prompt := curator.NightlyRoutinePrompt()
	decide := strings.Index(prompt, "memory_proposal_decide")
	split := strings.Index(prompt, "memtwig split --all-oversize --json")
	if decide < 0 || split < 0 || decide > split {
		t.Fatal("proposals must be decided before the final split, or approved appends leave notes over the cap")
	}
}
