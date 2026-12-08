package curator

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/memtwig/memtwig/internal/config"
)

func TestMergeProfileAutoSection_ByteForByteInvariance(t *testing.T) {
	prefix := "---\r\nstatus: active\r\nowner: vitto\r\n---\r\n# My Custom Soul  \r\n\r\nKeep exact spacing & CRLF.\r\n\r\n"
	suffix := "\r\n\r\n## Footer\r\nTrailing user notes — untouched!\r\n"
	existing := prefix + ProfileAutoStartMarker + "\nOld auto content\n" + ProfileAutoEndMarker + suffix

	merged, changed, err := MergeProfileAutoSection(existing, "- Active project: Memtwig Cloud\n- Prefers concise Italian")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if !changed {
		t.Fatalf("expected changed=true")
	}

	wantPrefix := prefix + ProfileAutoStartMarker
	if !strings.HasPrefix(merged, wantPrefix) {
		t.Fatalf("prefix altered!\ngot:  %q\nwant: %q", merged[:len(wantPrefix)], wantPrefix)
	}
	wantSuffix := ProfileAutoEndMarker + suffix
	if !strings.HasSuffix(merged, wantSuffix) {
		t.Fatalf("suffix altered!\ngot:  %q\nwant: %q", merged[len(merged)-len(wantSuffix):], wantSuffix)
	}
	if !strings.Contains(merged, "- Active project: Memtwig Cloud") {
		t.Fatalf("merged missing new auto content: %q", merged)
	}

	// Re-merging identical content must report changed=false and preserve exact bytes.
	merged2, changed2, err := MergeProfileAutoSection(merged, "- Active project: Memtwig Cloud\n- Prefers concise Italian")
	if err != nil {
		t.Fatalf("unexpected err on idempotent merge: %v", err)
	}
	if changed2 || merged2 != merged {
		t.Fatalf("expected idempotent merge (changed=false), got changed=%v", changed2)
	}
}

func TestMergeProfileAutoSection_LockAndOwnerProtection(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{
			name: "explicit lock marker without auto markers",
			raw:  "# Profile\n<!-- memtwig:lock -->\nDo not touch.\n",
		},
		{
			name: "explicit lock marker even with auto markers",
			raw:  "# Profile\n<!-- memtwig:lock -->\n<!-- memtwig:auto:start -->\nold\n<!-- memtwig:auto:end -->\n",
		},
		{
			name: "yaml owner without auto markers",
			raw:  "---\nowner: vittorio\n---\n# Profile\nManual only.\n",
		},
		{
			name: "lightweight proprietario header without auto markers",
			raw:  "proprietario: vittorio\n# Profile\nManual only.\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			merged, changed, err := MergeProfileAutoSection(tc.raw, "- New fact")
			if !errors.Is(err, ErrProfileLocked) {
				t.Fatalf("expected ErrProfileLocked, got err=%v", err)
			}
			if changed {
				t.Fatalf("expected changed=false")
			}
			if merged != tc.raw {
				t.Fatalf("locked content must not be modified")
			}
		})
	}
}

func TestMergeProfileAutoSection_AppendWhenAbsent(t *testing.T) {
	existing := "# User Profile\n\nManual section.\n"
	merged, changed, err := MergeProfileAutoSection(existing, "- Focus: Go & SQLite")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if !changed {
		t.Fatalf("expected changed=true")
	}
	if !strings.HasPrefix(merged, existing) {
		t.Fatalf("existing content must be preserved verbatim at start, got %q", merged)
	}
	if !strings.Contains(merged, ProfileAutoStartMarker+"\n- Focus: Go & SQLite\n"+ProfileAutoEndMarker+"\n") {
		t.Fatalf("expected appended auto block, got %q", merged)
	}

	// Empty existing file creates a clean profile with auto markers.
	fresh, changedFresh, err := MergeProfileAutoSection("", "- Initial summary")
	if err != nil || !changedFresh {
		t.Fatalf("expected fresh profile created, err=%v changed=%v", err, changedFresh)
	}
	if !strings.Contains(fresh, ProfileAutoStartMarker) || !strings.Contains(fresh, "- Initial summary") {
		t.Fatalf("unexpected fresh profile: %q", fresh)
	}
}

func TestBuildProfileContext_ExclusionsAndFallback(t *testing.T) {
	root := t.TempDir()
	now := time.Now()
	since := now.Add(-48 * time.Hour)

	writeFile := func(rel, content string, modTime time.Time) {
		t.Helper()
		abs := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(abs, modTime, modTime); err != nil {
			t.Fatal(err)
		}
	}

	// Fallback SOUL.md (no persona/profile.md yet).
	writeFile("SOUL.md", "# Soul\n<!-- memtwig:auto:start -->\nExisting soul auto\n<!-- memtwig:auto:end -->\n", now)
	// Recent live note (should be included).
	writeFile("projects/memtwig.md", "# Memtwig\nBuilding cloud MVP in Go.", now)
	// Excluded: archive/, dot-prefixed dir, old decisions/, stale note before since, index.md.
	writeFile("archive/old.md", "Archived secret history", now)
	writeFile(".curator/notes.md", "Hidden curator internal", now)
	writeFile(".hidden/secret.md", "Hidden dot dir", now)
	writeFile("decisions/2020-01.md", "Very old decision log", now)
	writeFile("projects/stale.md", "Stale note before since", now.Add(-10*24*time.Hour))
	writeFile("index.md", "Autogenerated index", now)

	curAuto, recent, err := BuildProfileContext(root, since, 12000)
	if err != nil {
		t.Fatalf("BuildProfileContext err: %v", err)
	}
	if curAuto != "Existing soul auto" {
		t.Fatalf("expected currentAuto from SOUL.md fallback, got %q", curAuto)
	}
	if !strings.Contains(recent, "projects/memtwig.md") || !strings.Contains(recent, "Building cloud MVP in Go.") {
		t.Fatalf("expected recent note in context, got %q", recent)
	}
	for _, forbidden := range []string{"Archived secret history", "Hidden curator internal", "Hidden dot dir", "Very old decision log", "Stale note before since", "Autogenerated index"} {
		if strings.Contains(recent, forbidden) {
			t.Fatalf("context must exclude %q, got:\n%s", forbidden, recent)
		}
	}
}

func TestSynthesizeProfileAutoSection(t *testing.T) {
	// Gracefully returns changed=false, nil when provider is unconfigured or "none".
	autoMD, changed, err := SynthesizeProfileAutoSection(context.Background(), config.LLMConfig{Provider: "none"}, "", "some notes")
	if err != nil || changed || autoMD != "" {
		t.Fatalf("expected graceful skip for provider=none, got auto=%q changed=%v err=%v", autoMD, changed, err)
	}

	// Mock OpenAI-compatible server returning oversized auto_markdown with injected marker.
	longSummary := strings.Repeat("a", MaxProfileAutoChars+200) + ProfileLockMarker
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		payload, _ := json.Marshal(map[string]any{
			"changed":       true,
			"auto_markdown": longSummary,
		})
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": string(payload)}},
			},
		})
	}))
	defer srv.Close()

	cfg := config.LLMConfig{
		Provider: "openai",
		Endpoint: srv.URL,
		Model:    "test-model",
	}
	autoMD, changed, err = SynthesizeProfileAutoSection(context.Background(), cfg, "", "=== projects/a.md ===\nGo developer")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if !changed {
		t.Fatalf("expected changed=true")
	}
	if len(autoMD) > MaxProfileAutoChars {
		t.Fatalf("expected autoMD <= %d chars, got %d", MaxProfileAutoChars, len(autoMD))
	}
	if strings.Contains(autoMD, ProfileLockMarker) {
		t.Fatalf("autoMD must strip injected lock markers")
	}
}
