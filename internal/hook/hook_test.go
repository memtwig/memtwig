package hook

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/index"
)

func setupHookEnv(t *testing.T) (*config.Config, *index.Store, string) {
	t.Helper()
	tmp := t.TempDir()
	cacheDir := filepath.Join(tmp, "cache")
	t.Setenv("MEMTWIG_CACHE_DIR", cacheDir)

	vaultDir := filepath.Join(tmp, "vault")
	if err := os.MkdirAll(filepath.Join(vaultDir, "projects"), 0o755); err != nil {
		t.Fatal(err)
	}
	note := `---
status: active
updated: 2026-10-01
---

# Memtwig Deployment

Memtwig runs on port 8787 using SQLite FTS5 for hybrid retrieval.
`
	if err := os.WriteFile(filepath.Join(vaultDir, "projects", "deploy.md"), []byte(note), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	cfg.Vaults["personal"] = config.VaultConfig{Path: vaultDir, Kind: "personal"}

	st, err := index.Open(filepath.Join(tmp, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	if _, err := st.RebuildOrUpdate(context.Background(), cfg, true); err != nil {
		t.Fatal(err)
	}
	return cfg, st, tmp
}

func TestRunClaudeAndCodex(t *testing.T) {
	cfg, st, cwd := setupHookEnv(t)

	for _, harness := range []string{"claude", "codex"} {
		payload, _ := json.Marshal(map[string]any{
			"prompt":          "How does memtwig hybrid retrieval work?",
			"cwd":             cwd,
			"conversation_id": "conv-" + harness,
		})
		var out bytes.Buffer
		if err := Run(context.Background(), harness, cfg, st, bytes.NewReader(payload), &out); err != nil {
			t.Fatalf("%s Run failed: %v", harness, err)
		}
		var resp struct {
			HookSpecificOutput struct {
				HookEventName     string `json:"hookEventName"`
				AdditionalContext string `json:"additionalContext"`
			} `json:"hookSpecificOutput"`
		}
		if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
			t.Fatalf("%s invalid JSON %q: %v", harness, out.String(), err)
		}
		if resp.HookSpecificOutput.HookEventName != "UserPromptSubmit" {
			t.Errorf("%s HookEventName = %q, want UserPromptSubmit", harness, resp.HookSpecificOutput.HookEventName)
		}
		if !strings.Contains(resp.HookSpecificOutput.AdditionalContext, "projects/deploy.md") {
			t.Errorf("%s expected deploy.md snippet in %q", harness, resp.HookSpecificOutput.AdditionalContext)
		}
	}
}

func TestRunAntigravityUnwrap(t *testing.T) {
	cfg, st, cwd := setupHookEnv(t)

	wrapped := "<t3_code_instructions>ignore</t3_code_instructions>\n<user_request>Check memtwig SQLite FTS5 port</user_request>\n<runtime_info>info</runtime_info>"
	payload, _ := json.Marshal(map[string]any{
		"lastUserInput":  wrapped,
		"cwd":            cwd,
		"conversationId": "conv-agy",
	})
	var out bytes.Buffer
	if err := Run(context.Background(), "antigravity", cfg, st, bytes.NewReader(payload), &out); err != nil {
		t.Fatalf("antigravity Run failed: %v", err)
	}
	var resp struct {
		InjectSteps []struct {
			SystemMessage struct {
				SystemMessage string `json:"systemMessage"`
			} `json:"systemMessage"`
		} `json:"injectSteps"`
	}
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON %q: %v", out.String(), err)
	}
	if len(resp.InjectSteps) != 1 || resp.InjectSteps[0].SystemMessage.SystemMessage == "" {
		t.Fatalf("unexpected injectSteps: %+v (%s)", resp.InjectSteps, out.String())
	}
	if !strings.Contains(resp.InjectSteps[0].SystemMessage.SystemMessage, "projects/deploy.md") {
		t.Errorf("expected deploy.md snippet in %q", resp.InjectSteps[0].SystemMessage.SystemMessage)
	}

	var second bytes.Buffer
	if err := Run(context.Background(), "antigravity", cfg, st, bytes.NewReader(payload), &second); err != nil {
		t.Fatalf("antigravity repeat Run failed: %v", err)
	}
	if strings.TrimSpace(second.String()) != "{}" {
		t.Errorf("expected repeat call with camelCase conversationId to dedup to {}, got %q", second.String())
	}
}

func TestRunCourtesyGate(t *testing.T) {
	cfg, st, cwd := setupHookEnv(t)

	for _, msg := range []string{"grazie mille!", "ok, sounds good"} {
		payload, _ := json.Marshal(map[string]any{
			"prompt":          msg,
			"cwd":             cwd,
			"conversation_id": "conv-courtesy",
		})
		var out bytes.Buffer
		if err := Run(context.Background(), "claude", cfg, st, bytes.NewReader(payload), &out); err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(out.String()) != "{}" {
			t.Errorf("courtesy %q returned %q, want {}", msg, out.String())
		}
	}
}

func TestRunCorrectionNudge(t *testing.T) {
	cfg, st, cwd := setupHookEnv(t)

	payload, _ := json.Marshal(map[string]any{
		"prompt":          "No, smettila di usare quel formato per i log",
		"cwd":             cwd,
		"conversation_id": "conv-corr",
	})
	var out bytes.Buffer
	if err := Run(context.Background(), "claude", cfg, st, bytes.NewReader(payload), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "correcting a preference or fact") {
		t.Errorf("expected correction nudge in output, got %q", out.String())
	}
}

func TestRunDedupViaSQLiteSessions(t *testing.T) {
	cfg, st, cwd := setupHookEnv(t)

	payload, _ := json.Marshal(map[string]any{
		"prompt":          "How does memtwig hybrid retrieval work?",
		"cwd":             cwd,
		"conversation_id": "conv-dedup",
	})

	var first bytes.Buffer
	if err := Run(context.Background(), "claude", cfg, st, bytes.NewReader(payload), &first); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(first.String(), "projects/deploy.md") {
		t.Fatalf("expected first call to inject, got %q", first.String())
	}

	var second bytes.Buffer
	if err := Run(context.Background(), "claude", cfg, st, bytes.NewReader(payload), &second); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(second.String()) != "{}" {
		t.Fatalf("expected second identical call to dedup to {}, got %q", second.String())
	}

	// Session state now lives in SQLite, never in a JSON cache file.
	seenFile := filepath.Join(os.Getenv("MEMTWIG_CACHE_DIR"), "hook-seen.json")
	if _, err := os.Stat(seenFile); err == nil {
		t.Errorf("hook-seen.json must no longer be written")
	}
	var turns, injected int
	if err := st.DB.QueryRow(`SELECT turn_count FROM hook_session_state WHERE session_id = 'conv-dedup'`).Scan(&turns); err != nil || turns != 1 {
		t.Errorf("expected turn_count=1 in hook_session_state, got %d (%v)", turns, err)
	}
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM hook_sessions WHERE session_id = 'conv-dedup' AND rel_path = 'projects/deploy.md'`).Scan(&injected); err != nil || injected == 0 {
		t.Errorf("expected injected chunk rows in hook_sessions, got %d (%v)", injected, err)
	}
}

func TestRunPi(t *testing.T) {
	cfg, st, cwd := setupHookEnv(t)

	payload, _ := json.Marshal(map[string]any{
		"prompt":     "How does memtwig hybrid retrieval work?",
		"cwd":        cwd,
		"session_id": "sess-pi",
	})
	var out bytes.Buffer
	if err := Run(context.Background(), "pi", cfg, st, bytes.NewReader(payload), &out); err != nil {
		t.Fatalf("pi Run failed: %v", err)
	}
	var resp struct {
		AdditionalContext string `json:"additionalContext"`
	}
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("pi invalid JSON %q: %v", out.String(), err)
	}
	if !strings.Contains(resp.AdditionalContext, "projects/deploy.md") {
		t.Errorf("expected deploy.md snippet in %q", resp.AdditionalContext)
	}

	// Same session + same prompt dedups to {}.
	var second bytes.Buffer
	if err := Run(context.Background(), "pi", cfg, st, bytes.NewReader(payload), &second); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(second.String()) != "{}" {
		t.Errorf("expected repeat call to dedup to {}, got %q", second.String())
	}

	// Courtesy prompts inject nothing.
	courtesy, _ := json.Marshal(map[string]any{"prompt": "grazie!", "cwd": cwd, "session_id": "sess-pi"})
	var third bytes.Buffer
	if err := Run(context.Background(), "pi", cfg, st, bytes.NewReader(courtesy), &third); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(third.String()) != "{}" {
		t.Errorf("courtesy prompt returned %q, want {}", third.String())
	}
}
