package server_test

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// DELETE /api/v1/note refreshes the index right away: the deleted note is gone and a
// direct file edit made in the meantime is already indexed, without any search in between.
func TestDeleteNoteRefreshesIndex(t *testing.T) {
	e := newRBACEnv(t)
	count := func(term string) int {
		var n int
		if err := e.st.DB.QueryRow("SELECT count(*) FROM chunks_fts WHERE chunks_fts MATCH ?", term).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if count("zebra") == 0 {
		t.Fatal("precondition: zebra must be indexed")
	}
	edited := filepath.Join(e.directDir, "persona", "style.md")
	if err := os.WriteFile(edited, []byte("# Style\nAggiornato: 2026-12-08\n- narwhalbeacon preference\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, body := e.do(t, http.MethodDelete, "/api/v1/note?vault=direct&path=projects/api.md", "tok-writer", nil); code != http.StatusOK {
		t.Fatalf("delete: %d %s", code, body)
	}
	if got := count("narwhalbeacon"); got == 0 {
		t.Fatal("direct edit must be indexed right after the delete")
	}
	var n int
	if err := e.st.DB.QueryRow("SELECT count(*) FROM documents WHERE vault_id = ? AND rel_path = ?", "direct", "projects/api.md").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("deleted note still indexed in direct vault: %d chunks", n)
	}
}
