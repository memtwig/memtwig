package lint_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/memtwig/memtwig/internal/lint"
)

func TestLintDetectsSecretsAndFutureDates(t *testing.T) {
	tmp := t.TempDir()
	if err := os.MkdirAll(filepath.Join(tmp, "projects"), 0o755); err != nil {
		t.Fatal(err)
	}
	bad := "---\nstatus: active\nupdated: 2099-01-01\n---\n# Bad\nLeaked token ghp_123456789012345678901234567890123456\n"
	if err := os.WriteFile(filepath.Join(tmp, "projects", "bad.md"), []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}

	rep, err := lint.CheckVault("test", tmp, 8192)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Errors < 2 {
		t.Fatalf("expected at least 2 errors (secret + future_date), got %+v", rep)
	}
}

func TestLintExemptsDecisionLogsFromOversizeWarning(t *testing.T) {
	tmp := t.TempDir()
	for _, dir := range []string{"decisions", "decisioni", "projects"} {
		if err := os.MkdirAll(filepath.Join(tmp, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	bigDecision := "# Decisions 2026-11\n\n" + strings.Repeat("- 2026-11-23 proj: entry\n", 500)
	if err := os.WriteFile(filepath.Join(tmp, "decisions", "2026-11.md"), []byte(bigDecision), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "decisioni", "2026-11.md"), []byte(bigDecision), 0o644); err != nil {
		t.Fatal(err)
	}
	bigProject := "---\nstatus: active\nupdated: 2026-11-23\n---\n# Big\n" + strings.Repeat("fact line\n", 1000)
	if err := os.WriteFile(filepath.Join(tmp, "projects", "big.md"), []byte(bigProject), 0o644); err != nil {
		t.Fatal(err)
	}

	rep, err := lint.CheckVault("test", tmp, 8192)
	if err != nil {
		t.Fatal(err)
	}
	var oversize []string
	for _, iss := range rep.Issues {
		if iss.Code == "oversize_note" {
			oversize = append(oversize, iss.Path)
		}
	}
	if len(oversize) != 1 || oversize[0] != "projects/big.md" {
		t.Fatalf("expected only projects/big.md oversize_note, got %v (all issues: %+v)", oversize, rep.Issues)
	}
}

func TestLintDetectsLiteralEnvSecretsConflictsAndArchiveLeaks(t *testing.T) {
	tmp := t.TempDir()
	for _, dir := range []string{"projects", "projects/archive"} {
		if err := os.MkdirAll(filepath.Join(tmp, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	const secretVal = "cf-secret-literal-value-xyz987654"
	envFile := filepath.Join(tmp, ".env")
	if err := os.WriteFile(envFile, []byte("CLOUDFLARE_API_TOKEN="+secretVal+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(tmp, "projects", "leak.md"), []byte("status: active\nupdated: 2026-11-24\n# Leak\nvalue="+secretVal+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "projects", "conflict.md"), []byte("status: active\nupdated: 2026-11-24\n# Conflict\n<<<<<<< HEAD\na\n=======\nb\n>>>>>>> main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "projects/archive", "old.md"), []byte("# Old Archive\n"+secretVal+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	rep, err := lint.CheckVaultWithOptions("test", tmp, lint.CheckOptions{
		MaxNoteBytes: 8192,
		ScanEnvFiles: []string{envFile},
	})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Errors != 3 {
		t.Fatalf("expected 3 errors (live literal, conflict, archive literal), got %+v", rep.Issues)
	}
	codes := map[string]int{}
	for _, iss := range rep.Issues {
		if strings.Contains(iss.Message, secretVal) {
			t.Fatalf("error message leaked secret literal: %s", iss.Message)
		}
		codes[iss.Code]++
	}
	if codes["secret_literal"] != 2 || codes["merge_conflict"] != 1 {
		t.Fatalf("unexpected issue codes: %+v", codes)
	}
}

func TestLintHonorsOversizeExemptGlobs(t *testing.T) {
	tmp := t.TempDir()
	if err := os.MkdirAll(filepath.Join(tmp, "progetti", "talia"), 0o755); err != nil {
		t.Fatal(err)
	}
	big := "---\nstatus: active\nupdated: 2026-11-23\n---\n# Big\n" + strings.Repeat("fact line\n", 1000)
	for _, rel := range []string{"progetti/talia/plan.md", "progetti/other.md"} {
		if err := os.WriteFile(filepath.Join(tmp, filepath.FromSlash(rel)), []byte(big), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rep, err := lint.CheckVaultWithOptions("test", tmp, lint.CheckOptions{MaxNoteBytes: 8192, OversizeExempt: []string{"progetti/talia/**"}})
	if err != nil {
		t.Fatal(err)
	}
	var oversize []string
	for _, iss := range rep.Issues {
		if iss.Code == "oversize_note" {
			oversize = append(oversize, iss.Path)
		}
	}
	if len(oversize) != 1 || oversize[0] != "progetti/other.md" {
		t.Fatalf("expected only progetti/other.md oversize, got %v", oversize)
	}
}
