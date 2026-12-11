package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHookEpisodicDefaults(t *testing.T) {
	var h HookConfig
	if !h.EpisodicEnabled() {
		t.Fatal("episodic should default to enabled")
	}
	if got := h.EffectiveEpisodicBudget(); got != 20 {
		t.Fatalf("default budget=%d want 20", got)
	}
	if got := h.EffectiveEpisodicScope(); got != "default" {
		t.Fatalf("default scope=%q want default", got)
	}

	off := false
	h = HookConfig{IncludeEpisodic: &off, EpisodicBudget: 7, EpisodicScope: "work"}
	if h.EpisodicEnabled() {
		t.Fatal("include_episodic=false ignored")
	}
	if got := h.EffectiveEpisodicBudget(); got != 7 {
		t.Fatalf("budget=%d want 7", got)
	}
	if got := h.EffectiveEpisodicScope(); got != "work" {
		t.Fatalf("scope=%q want work", got)
	}
}

func TestHookEpisodicTOMLRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	content := "version = 1\n\n[hook]\ninclude_episodic = false\nepisodic_budget = 12\nepisodic_scope = \"work\"\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Hook.EpisodicEnabled() {
		t.Fatal("toml include_episodic=false ignored")
	}
	if got := cfg.Hook.EffectiveEpisodicBudget(); got != 12 {
		t.Fatalf("toml budget=%d want 12", got)
	}
	if got := cfg.Hook.EffectiveEpisodicScope(); got != "work" {
		t.Fatalf("toml scope=%q want work", got)
	}
	if cfg.Hook.IncludeEpisodic == nil {
		t.Fatal("IncludeEpisodic pointer not decoded")
	}
}
