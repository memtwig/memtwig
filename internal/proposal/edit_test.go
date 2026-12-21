package proposal

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSurgicalEditAutoRebaseOnUnrelatedSectionChange(t *testing.T) {
	root := t.TempDir()
	noteRel := "projects/service.md"
	noteAbs := filepath.Join(root, filepath.FromSlash(noteRel))
	if err := os.MkdirAll(filepath.Dir(noteAbs), 0o755); err != nil {
		t.Fatal(err)
	}
	initial := strings.Join([]string{
		"# Service",
		"owner: vittorio",
		"Aggiornato: 2026-12-01",
		"",
		"## Staging",
		"### Deploy",
		"- staging-v1",
		"",
		"## Production",
		"### Deploy",
		"- prod-v1",
		"",
		"## Secrets",
		"<private>super-secret-token-keep-me</private>",
		"",
	}, "\n")
	if err := os.WriteFile(noteAbs, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Agent proposes replacing Production > Deploy via kind="edit".
	p, created, err := Add(root, Proposal{
		Kind:    "edit",
		Path:    noteRel,
		EditOp:  "replace_section",
		Section: "Production > Deploy",
		Content: "- prod-v2",
		Reason:  "upgraded prod",
		Author:  "mcp-agent",
	})
	if err != nil || !created {
		t.Fatalf("Add kind=edit failed: created=%v err=%v", created, err)
	}
	if p.SectionHash == "" {
		t.Fatalf("expected SectionHash to be populated on replace_section")
	}
	// proposals.json must never contain the raw <private> content.
	propJSON, _ := os.ReadFile(storePath(root))
	if strings.Contains(string(propJSON), "super-secret-token-keep-me") {
		t.Fatalf("proposals.json leaked <private> block")
	}

	// 2. Human concurrently edits Staging > Deploy (an UNRELATED section!).
	humanEdited := strings.Replace(initial, "- staging-v1", "- staging-v2-by-human", 1)
	if err := os.WriteFile(noteAbs, []byte(humanEdited), 0o644); err != nil {
		t.Fatal(err)
	}

	// Proposal must NOT be stale because Production > Deploy is untouched.
	if IsStale(root, p) {
		t.Fatalf("expected kind=edit replace_section to auto-rebase when unrelated section changed")
	}
	diff := FormatDiff(root, p)
	if !strings.Contains(diff, "- - prod-v1") || !strings.Contains(diff, "+ - prod-v2") {
		t.Fatalf("unexpected FormatDiff for kind=edit:\n%s", diff)
	}
	if strings.Contains(diff, "super-secret-token-keep-me") {
		t.Fatalf("FormatDiff leaked <private> block:\n%s", diff)
	}

	// 3. Approve auto-rebases cleanly, preserving human edit AND <private> block.
	decided, err := Decide(root, p.ID, "approve", "looks good")
	if err != nil {
		t.Fatalf("Approve auto-rebased edit failed: %v", err)
	}
	if !strings.Contains(decided.Outcome, "auto-rebased") {
		t.Fatalf("expected outcome to record auto-rebased, got %q", decided.Outcome)
	}
	finalBytes, err := os.ReadFile(noteAbs)
	if err != nil {
		t.Fatal(err)
	}
	final := string(finalBytes)
	for _, want := range []string{"- staging-v2-by-human", "- prod-v2", "<private>super-secret-token-keep-me</private>"} {
		if !strings.Contains(final, want) {
			t.Fatalf("final note missing %q:\n%s", want, final)
		}
	}
	if strings.Contains(final, "- prod-v1") {
		t.Fatalf("old prod-v1 line was not replaced:\n%s", final)
	}
}

func TestSurgicalEditGoesStaleWhenSameSectionModified(t *testing.T) {
	root := t.TempDir()
	noteRel := "projects/service.md"
	noteAbs := filepath.Join(root, filepath.FromSlash(noteRel))
	if err := os.MkdirAll(filepath.Dir(noteAbs), 0o755); err != nil {
		t.Fatal(err)
	}
	initial := "# Service\n\n## Deploy\n- v1\n"
	if err := os.WriteFile(noteAbs, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}
	p, _, err := Add(root, Proposal{
		Kind:    "edit",
		Path:    noteRel,
		EditOp:  "replace_section",
		Section: "Deploy",
		Content: "- v2-agent",
		Reason:  "bump",
		Author:  "mcp-agent",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Human edits the SAME section: must be flagged STALE and refused on Approve.
	if err := os.WriteFile(noteAbs, []byte("# Service\n\n## Deploy\n- v1.5-human\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !IsStale(root, p) {
		t.Fatalf("expected replace_section on modified section to be stale")
	}
	if _, err := Approve(root, p.ID); !errors.Is(err, ErrStale) {
		t.Fatalf("expected ErrStale on Approve, got %v", err)
	}
}

func TestSurgicalEditStrReplaceAndAppendBulletAutoRebase(t *testing.T) {
	root := t.TempDir()
	noteRel := "projects/notes.md"
	noteAbs := filepath.Join(root, filepath.FromSlash(noteRel))
	if err := os.MkdirAll(filepath.Dir(noteAbs), 0o755); err != nil {
		t.Fatal(err)
	}
	initial := "# Notes\n\n## Status\nPort: 8080\n\n## Log\n- [2026-12-01 · human] init\n"
	if err := os.WriteFile(noteAbs, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}

	// str_replace on Port: 8080 -> Port: 8787 while human appends to Log.
	p1, _, err := Add(root, Proposal{
		Kind:    "edit",
		Path:    noteRel,
		EditOp:  "str_replace",
		OldStr:  "Port: 8080",
		Content: "Port: 8787",
		Reason:  "port changed",
		Author:  "mcp-agent",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(noteAbs, []byte(initial+"- [2026-12-20 · human] another log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if IsStale(root, p1) {
		t.Fatalf("str_replace should auto-rebase when old_str still matches uniquely")
	}
	if _, err := Approve(root, p1.ID); err != nil {
		t.Fatalf("Approve str_replace failed: %v", err)
	}

	// append_bullet to Log while human modifies Status.
	p2, _, err := Add(root, Proposal{
		Kind:    "edit",
		Path:    noteRel,
		EditOp:  "append_bullet",
		Section: "Log",
		Content: "agent checked health",
		Reason:  "health check",
		Author:  "mcp-agent",
	})
	if err != nil {
		t.Fatal(err)
	}
	cur, _ := os.ReadFile(noteAbs)
	if err := os.WriteFile(noteAbs, []byte(strings.Replace(string(cur), "Port: 8787", "Port: 9090", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if IsStale(root, p2) {
		t.Fatalf("append_bullet should auto-rebase when target section still exists")
	}
	if _, err := Approve(root, p2.ID); err != nil {
		t.Fatalf("Approve append_bullet failed: %v", err)
	}
	final, _ := os.ReadFile(noteAbs)
	if !strings.Contains(string(final), "Port: 9090") || !strings.Contains(string(final), "agent checked health") {
		t.Fatalf("final content missing expected lines:\n%s", string(final))
	}
}
