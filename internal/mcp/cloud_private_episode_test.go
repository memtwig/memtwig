package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/episodic"
	"github.com/memtwig/memtwig/internal/index"
)

func TestCloudRejectsPrivateEpisodesOnLegacyAndRememberTools(t *testing.T) {
	vaultDir := t.TempDir()
	// Seed a private episode directly on disk (as owner could in Studio).
	if _, err := episodic.Add(vaultDir, "private-health", "2026-12-20", "Confidential medical diagnosis"); err != nil {
		t.Fatal(err)
	}
	if _, err := episodic.Add(vaultDir, "default", "2026-12-20", "Public standup note"); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	cfg.Embeddings.Provider = "none"
	cfg.Vaults = map[string]config.VaultConfig{
		"cloud": {Path: vaultDir, Kind: "personal", DefaultWrite: "direct"},
	}
	st, err := index.Open(t.TempDir() + "/idx.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv := &Server{
		Cfg:           cfg,
		Store:         st,
		Profile:       ProfileCloud,
		ExplicitVault: "cloud",
	}

	ctx := context.Background()
	// Legacy memory_episode_* tools must reject private scopes in cloud mode.
	for _, tc := range []struct {
		name string
		fn   func() (string, bool)
	}{
		{"add", func() (string, bool) {
			return srv.episodeAdd(ctx, map[string]any{"scope": "private-health", "text": "x"})
		}},
		{"timeline", func() (string, bool) {
			return srv.episodeTimeline(map[string]any{"scope": "private-health"})
		}},
		{"zoom", func() (string, bool) {
			return srv.episodeZoom(map[string]any{"scope": "private-health", "start": 0, "end": 1})
		}},
		{"compress", func() (string, bool) {
			return srv.episodeCompress(ctx, map[string]any{"scope": "private-health", "start": 0, "end": 1, "summary": "s"})
		}},
		{"forget", func() (string, bool) {
			return srv.episodeForget(ctx, map[string]any{"scope": "private-health", "start": 0, "end": 1})
		}},
	} {
		msg, isErr := tc.fn()
		if !isErr || !strings.Contains(strings.ToLower(msg), "private") {
			t.Errorf("legacy %s on private-health: isErr=%v msg=%q, want private rejection", tc.name, isErr, msg)
		}
	}

	// Default timeline must NOT list private-health in scopes.
	raw, isErr := srv.episodeTimeline(map[string]any{"scope": "default"})
	if isErr {
		t.Fatalf("default timeline failed: %s", raw)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(raw, "private-health") || strings.Contains(raw, "Confidential") {
		t.Fatalf("default timeline leaked private scope: %s", raw)
	}

	// Cloud remember(kind="episode", topic="private-health") must reject private scope.
	av, root, ok := srv.cloudVault()
	if !ok {
		t.Fatal("cloudVault not found")
	}
	out := srv.rememberOne(ctx, av, root, rememberItem{
		Kind:    "episode",
		Topic:   "private-health",
		Content: "Should not write to private episode",
	}, "2026-12-21", "2026-12")
	if out.Status != "error" || !strings.Contains(strings.ToLower(out.Error), "private") {
		t.Fatalf("rememberOne(episode, private-health) should fail as private, got %+v", out)
	}
}
