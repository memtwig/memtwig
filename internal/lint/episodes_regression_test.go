package lint_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/memtwig/memtwig/internal/episodic"
	"github.com/memtwig/memtwig/internal/lint"
)

// P0-2: secrets written into episodic logs (bypassing surface scanners) must
// still fail `memtwig check` via the .episodes/*.jsonl scan.
func TestLintScansEpisodeLogsForSecrets(t *testing.T) {
	tmp := t.TempDir()
	if err := os.MkdirAll(filepath.Join(tmp, "projects"), 0o755); err != nil {
		t.Fatal(err)
	}
	good := "---\nstatus: active\nupdated: 2026-01-01\n---\n# Good\n\nclean note body\n"
	if err := os.WriteFile(filepath.Join(tmp, "projects", "good.md"), []byte(good), 0o644); err != nil {
		t.Fatal(err)
	}
	// Direct episodic writes bypass MCP/REST/CLI secret scanning on purpose.
	if _, err := episodic.Add(tmp, "default", "2026-01-01", "deploy token ghp_123456789012345678901234567890123456"); err != nil {
		t.Fatal(err)
	}
	if _, err := episodic.Add(tmp, "default", "2026-01-01", "second clean episode about the rollout"); err != nil {
		t.Fatal(err)
	}
	if _, err := episodic.Compress(tmp, "default", 0, 2, "summary with key sk-ant-abcdefghijklmnopqrstuv stirred in"); err != nil {
		t.Fatal(err)
	}

	rep, err := lint.CheckVaultWithOptions("test", tmp, lint.CheckOptions{MaxNoteBytes: 8192})
	if err != nil {
		t.Fatal(err)
	}
	foundEpisode := false
	for _, is := range rep.Issues {
		if is.Path == ".episodes/default.jsonl" && is.Severity == "error" {
			foundEpisode = true
		}
		if strings.Contains(is.Message, "ghp_") || strings.Contains(is.Message, "sk-ant-") {
			t.Fatalf("lint issue leaked a secret value: %+v", is)
		}
	}
	if !foundEpisode {
		t.Fatalf("expected a secret error on .episodes/default.jsonl, got %+v", rep.Issues)
	}
	if rep.Errors < 2 {
		t.Fatalf("expected episode + summary secret errors, got errors=%d issues=%+v", rep.Errors, rep.Issues)
	}
}

// P0-2 (env literals): a literal secret from a scanned env file inside an
// episode line is an error too.
func TestLintScansEpisodeLogsForEnvLiterals(t *testing.T) {
	tmp := t.TempDir()
	envPath := filepath.Join(tmp, "app.env")
	if err := os.WriteFile(envPath, []byte("MY_SECRET=literalenvvalue987654321\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := episodic.Add(tmp, "default", "2026-01-01", "the literalenvvalue987654321 slipped into an episode"); err != nil {
		t.Fatal(err)
	}
	rep, err := lint.CheckVaultWithOptions("test", tmp, lint.CheckOptions{MaxNoteBytes: 8192, ScanEnvFiles: []string{envPath}})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, is := range rep.Issues {
		if is.Path == ".episodes/default.jsonl" && is.Code == "secret_literal" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected secret_literal on .episodes/default.jsonl, got %+v", rep.Issues)
	}
}
