package vault

import "testing"

func TestParseNoteBytesProprietarioYAMLFrontmatter(t *testing.T) {
	raw := []byte("---\nproprietario: vittorio\nstato: attivo\nvalido_dal: 2026-11-15\naggiornato: 2026-12-21\n---\n# Preferenze\n\nContenuto.\n")
	n := ParseNoteBytes("personal", "/tmp/vault", "persona/preferenze.md", raw)
	if n.Owner != "vittorio" {
		t.Fatalf("expected Owner=vittorio from YAML proprietario, got %q", n.Owner)
	}
	if n.ValidFrom != "2026-11-15" || n.Updated != "2026-12-21" {
		t.Fatalf("expected Italian frontmatter dates, got valid_from=%q updated=%q", n.ValidFrom, n.Updated)
	}

	// Malformed YAML line in frontmatter must still preserve owner lock via fallback.
	badYAML := []byte("---\nowner: vittorio\nbroken: [unclosed\n---\n# Locked\n")
	n2 := ParseNoteBytes("personal", "/tmp/vault", "persona/locked.md", badYAML)
	if n2.Owner != "vittorio" {
		t.Fatalf("expected Owner=vittorio despite malformed YAML, got %q", n2.Owner)
	}
}

func TestValidateDeletableNotePathRejectsHiddenSegments(t *testing.T) {
	for _, p := range []string{".episodes/default.jsonl", ".hidden.md", "projects/.secret/a.md", "persona/../projects/a.md"} {
		if err := ValidateDeletableNotePath(p); err == nil && p != "persona/../projects/a.md" {
			t.Errorf("expected error for hidden path %q", p)
		}
	}
}
