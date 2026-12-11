package hook_test

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/episodic"
	"github.com/memtwig/memtwig/internal/hook"
)

func episodicHookCfg(t *testing.T, root string) *config.Config {
	t.Helper()
	soul := filepath.Join(t.TempDir(), "SOUL.md")
	if err := os.WriteFile(soul, []byte("Soul line.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Identity.SoulFile = soul
	cfg.Identity.InjectOnSessionStart = true
	// A personal vault is always active for any cwd.
	cfg.Vaults["personal"] = config.VaultConfig{Path: root, Kind: "personal", DefaultWrite: "direct", MaxNoteBytes: 8192}
	return cfg
}

func sessionStart(t *testing.T, cfg *config.Config) string {
	t.Helper()
	var out bytes.Buffer
	if err := hook.RunSessionStart("claude", cfg, &out); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestSessionStartInjectsEpisodicTimeline(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 6; i++ {
		if _, err := episodic.Add(root, "default", "2026-01-01", fmt.Sprintf("uniquezephyr episode %d fact", i)); err != nil {
			t.Fatal(err)
		}
	}
	cfg := episodicHookCfg(t, root)

	out := sessionStart(t, cfg)
	if !strings.Contains(out, "## Episodic Memory") {
		t.Fatalf("missing episodic heading:\n%s", out)
	}
	if !strings.Contains(out, "memtwig_episodic_memory") {
		t.Fatalf("missing untrusted-data envelope:\n%s", out)
	}
	if !strings.Contains(out, "uniquezephyr episode 0") || !strings.Contains(out, "uniquezephyr episode 5") {
		t.Fatalf("episodes missing from injection:\n%s", out)
	}

	// Deterministic: identical bytes across runs (prefix-stable).
	out2 := sessionStart(t, cfg)
	if out != out2 {
		t.Fatalf("SessionStart not deterministic:\n%s\n---\n%s", out, out2)
	}
}

func TestSessionStartEpisodicBudgetAndScope(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 40; i++ {
		if _, err := episodic.Add(root, "default", "2026-01-01", fmt.Sprintf("budgetprobe entry %d", i)); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 3; i++ {
		if _, err := episodic.Add(root, "work", "2026-01-01", fmt.Sprintf("workscope marker %d", i)); err != nil {
			t.Fatal(err)
		}
	}
	cfg := episodicHookCfg(t, root)
	cfg.Hook.EpisodicBudget = 5

	out := sessionStart(t, cfg)
	if !strings.Contains(out, "budgetprobe entry 39") {
		t.Fatalf("most recent episode missing at budget=5:\n%s", out)
	}
	if strings.Contains(out, "workscope marker") {
		t.Fatalf("non-configured scope leaked into injection:\n%s", out)
	}
	// Budget 5 -> header line plus at most 5 span lines in the block.
	if n := strings.Count(out, "budgetprobe entry"); n > 5 {
		t.Fatalf("budget=5 rendered %d raw entries:\n%s", n, out)
	}

	cfg.Hook.EpisodicScope = "work"
	out = sessionStart(t, cfg)
	if !strings.Contains(out, "workscope marker 2") || strings.Contains(out, "budgetprobe") {
		t.Fatalf("scope=work injection wrong:\n%s", out)
	}
}

func TestSessionStartEpisodicDisabledAndAbsent(t *testing.T) {
	root := t.TempDir()
	if _, err := episodic.Add(root, "default", "2026-01-01", "hiddenzephyr should not appear when disabled"); err != nil {
		t.Fatal(err)
	}
	cfg := episodicHookCfg(t, root)
	off := false
	cfg.Hook.IncludeEpisodic = &off

	out := sessionStart(t, cfg)
	if strings.Contains(out, "Episodic Memory") || strings.Contains(out, "hiddenzephyr") {
		t.Fatalf("disabled episodic leaked:\n%s", out)
	}

	// No episodes at all -> no block, no error.
	cfg.Hook.IncludeEpisodic = nil
	empty := episodicHookCfg(t, t.TempDir())
	out = sessionStart(t, empty)
	if strings.Contains(out, "Episodic Memory") {
		t.Fatalf("empty vault injected an episodic block:\n%s", out)
	}
}
