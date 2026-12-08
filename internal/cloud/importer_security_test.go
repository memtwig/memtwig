package cloud

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var (
	impAWS    = "AKIA" + "IOSFODNN7EXAMPLE"
	impStripe = "rk_live_" + strings.Repeat("Q7", 8)
	impSlack  = "xoxb-" + "2222222222-abcdefghij"
	impGoogle = "AIza" + strings.Repeat("Z", 35)
)

func TestParseMarkdownZIPRedactsSecretsPrivateAndTagsTrust(t *testing.T) {
	tmp := t.TempDir()
	vaultDir := filepath.Join(tmp, "vault")
	if err := os.MkdirAll(vaultDir, 0o755); err != nil {
		t.Fatal(err)
	}
	zipBytes := buildTestZIP(t, []zipTestEntry{
		{Name: "projects/keys.md", Body: []byte("# Keys\naws " + impAWS + "\nstripe " + impStripe + "\nslack " + impSlack + "\ngoogle " + impGoogle + "\n<private>\ndiary entry\n</private>\nkeep me\n")},
		{Name: "projects/fm.md", Body: []byte("---\nstatus: active\nupdated: 2026-12-01\n---\n# FM\nbody\n")},
		{Name: "projects/explicit.md", Body: []byte("---\nstatus: active\ntrust: human\n---\n# E\nbody\n")},
		{Name: "projects/header.md", Body: []byte("# H\nstatus: active\nAggiornato: 2026-12-01\nbody\n")},
	})
	zipPath := filepath.Join(tmp, "in.zip")
	if err := os.WriteFile(zipPath, zipBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := parseMarkdownZIP(zipPath, vaultDir, ImportSourceMarkdownZIP, "imported", time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	notes := map[string]string{}
	for _, n := range res.Notes {
		notes[filepath.Base(n.RelPath)] = n.Content
	}
	keys := notes["keys.md"]
	for _, leaked := range []string{impAWS, impStripe, impSlack, impGoogle, "diary entry"} {
		if strings.Contains(keys, leaked) {
			t.Fatalf("markdown ZIP import leaked %q:\n%s", leaked, keys)
		}
	}
	if !strings.Contains(keys, "[REDACTED_SECRET]") || !strings.Contains(keys, "keep me") || !strings.Contains(keys, "trust: imported") {
		t.Fatalf("expected redaction placeholder, kept text and trust tag:\n%s", keys)
	}
	if !strings.Contains(strings.Join(res.Warnings, "\n"), "redacted") {
		t.Fatalf("expected a redaction warning, got %v", res.Warnings)
	}
	if fm := notes["fm.md"]; !strings.HasPrefix(fm, "---\ntrust: imported\n") {
		t.Fatalf("frontmatter note must gain trust: imported:\n%s", fm)
	}
	if ex := notes["explicit.md"]; strings.Contains(ex, "trust: imported") || !strings.Contains(ex, "trust: human") {
		t.Fatalf("explicit trust must be preserved:\n%s", ex)
	}
	if h := notes["header.md"]; !strings.Contains(h, "Aggiornato: 2026-12-01\ntrust: imported\n") {
		t.Fatalf("header note must gain trust: imported after headers:\n%s", h)
	}
}

func TestConversationImportQuarantinedArchivedAndRedacted(t *testing.T) {
	tmp := t.TempDir()
	vaultDir := filepath.Join(tmp, "vault")
	if err := os.MkdirAll(vaultDir, 0o755); err != nil {
		t.Fatal(err)
	}
	conv := `[{"title":"Deploy keys","create_time":1764547200,"update_time":1764547200,"current_node":"n3","mapping":{
		"n1":{"id":"n1","parent":"","message":{"author":{"role":"user"},"content":{"parts":["My AWS key is ` + impAWS + ` and password=supersecretvalue123"]}}},
		"n2":{"id":"n2","parent":"n1","message":{"author":{"role":"assistant"},"content":{"parts":["Rotate it. <private>internal only</private> Use a vault."]}}},
		"n3":{"id":"n3","parent":"n2","message":{"author":{"role":"user"},"content":{"parts":["Thanks, I will rotate the deploy credentials today."]}}}}}]`
	jsonPath := filepath.Join(tmp, "conversations.json")
	if err := os.WriteFile(jsonPath, []byte(conv), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"imported", "root"} {
		res, err := parseConversationJSONFile(jsonPath, vaultDir, "chatgpt", target, time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC))
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Notes) != 1 {
			t.Fatalf("expected 1 note, got %d", len(res.Notes))
		}
		n := res.Notes[0]
		if !strings.HasPrefix(n.RelPath, "imported/raw/chatgpt/2025-12/") {
			t.Fatalf("target=%s: conversation must be quarantined under imported/raw/<provider>/YYYY-MM/, got %s", target, n.RelPath)
		}
		for _, want := range []string{"status: archived", "trust: imported", "[REDACTED_SECRET]"} {
			if !strings.Contains(n.Content, want) {
				t.Fatalf("missing %q:\n%s", want, n.Content)
			}
		}
		for _, leaked := range []string{impAWS, "supersecretvalue123", "internal only", "status: active"} {
			if strings.Contains(n.Content, leaked) {
				t.Fatalf("conversation import leaked %q:\n%s", leaked, n.Content)
			}
		}
	}
}
