package cloud

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/memtwig/memtwig/internal/config"
)

func writeVaultFile(t *testing.T, root, rel, content string) {
	t.Helper()
	abs := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(abs, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readVaultFile(t *testing.T, root, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(b)
}

func TestMoveNoteRenamesSubtreeAndRewritesLinks(t *testing.T) {
	root := t.TempDir()
	writeVaultFile(t, root, "progetti/memtwig.md", "# Memtwig\n\nSee [roadmap](memtwig/roadmap.md) and [rossi](../clienti/rossi.md).\n")
	writeVaultFile(t, root, "progetti/memtwig/roadmap.md", "# Roadmap\nParte di: [Memtwig](../memtwig.md)\n\nPricing: [p](pricing.md#tiers), root [/x](/clienti/rossi.md).\n")
	writeVaultFile(t, root, "progetti/memtwig/pricing.md", "# Pricing\n")
	writeVaultFile(t, root, "clienti/rossi.md", "# Rossi\n\nWorks on [[memtwig|the product]] and [[progetti/memtwig/roadmap#Q1]].\n"+
		"Link [m](../progetti/memtwig.md) and code `[m](../progetti/memtwig.md)`.\n```\n[[memtwig]]\n```\n")

	res, err := moveNote(root, "progetti/memtwig.md", "progetti/memtwig-cloud.md")
	if err != nil {
		t.Fatal(err)
	}
	if res.Path != "progetti/memtwig-cloud.md" || len(res.Moved) != 3 {
		t.Fatalf("unexpected result: %+v", res)
	}
	for _, gone := range []string{"progetti/memtwig.md", "progetti/memtwig"} {
		if _, err := os.Stat(filepath.Join(root, gone)); !os.IsNotExist(err) {
			t.Fatalf("%s should be gone", gone)
		}
	}

	parent := readVaultFile(t, root, "progetti/memtwig-cloud.md")
	if !strings.Contains(parent, "[roadmap](memtwig-cloud/roadmap.md)") || !strings.Contains(parent, "[rossi](../clienti/rossi.md)") {
		t.Errorf("parent links not rewritten:\n%s", parent)
	}
	child := readVaultFile(t, root, "progetti/memtwig-cloud/roadmap.md")
	for _, want := range []string{"Parte di: [Memtwig](../memtwig-cloud.md)", "[p](pricing.md#tiers)", "[/x](/clienti/rossi.md)"} {
		if !strings.Contains(child, want) {
			t.Errorf("child missing %q:\n%s", want, child)
		}
	}
	other := readVaultFile(t, root, "clienti/rossi.md")
	for _, want := range []string{
		"[[memtwig-cloud|the product]]",
		"[[progetti/memtwig-cloud/roadmap#Q1]]",
		"[m](../progetti/memtwig-cloud.md)",
		"`[m](../progetti/memtwig.md)`", // inline code untouched
		"```\n[[memtwig]]\n```",         // fenced code untouched
	} {
		if !strings.Contains(other, want) {
			t.Errorf("other note missing %q:\n%s", want, other)
		}
	}
	if res.LinksUpdated != 3 {
		t.Errorf("links_updated = %d, want 3", res.LinksUpdated)
	}
}

func TestMoveNoteReparentsAndPrunesEmptyFolders(t *testing.T) {
	root := t.TempDir()
	writeVaultFile(t, root, "inbox/old/idea.md", "# Idea\n\n[home](../../home.md)\n")
	writeVaultFile(t, root, "home.md", "# Home\n\n[idea](inbox/old/idea.md)\n")

	if _, err := moveNote(root, "inbox/old/idea.md", "progetti/idea.md"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "inbox")); !os.IsNotExist(err) {
		t.Errorf("empty inbox/ should be pruned")
	}
	if got := readVaultFile(t, root, "progetti/idea.md"); !strings.Contains(got, "[home](../home.md)") {
		t.Errorf("moved note link: %s", got)
	}
	if got := readVaultFile(t, root, "home.md"); !strings.Contains(got, "[idea](progetti/idea.md)") {
		t.Errorf("inbound link: %s", got)
	}
}

func TestMoveNoteRejectsBadMoves(t *testing.T) {
	root := t.TempDir()
	writeVaultFile(t, root, "a.md", "# A\n")
	writeVaultFile(t, root, "a/child.md", "# Child\n")
	writeVaultFile(t, root, "b.md", "# B\n")
	writeVaultFile(t, root, "c.md", "# C\n")
	writeVaultFile(t, root, "c/x.md", "# X\n")
	writeVaultFile(t, root, "d/x.md", "# DX\n")
	writeVaultFile(t, root, "d.md", "# D\n")

	cases := []struct {
		from, to, code string
	}{
		{"a.md", "b.md", "already_exists"},
		{"a.md", "a/inner.md", "invalid_target"},
		{"missing.md", "z.md", "not_found"},
		{"../a.md", "z.md", "invalid_path"},
		{"a.md", "z.txt", "invalid_path"},
		{"c.md", "d2.md", ""},               // folder c/ moves to d2/
		{"d2.md", "d.md", "already_exists"}, // d.md exists
	}
	for _, c := range cases {
		_, err := moveNote(root, c.from, c.to)
		var me *moveError
		switch {
		case c.code == "" && err != nil:
			t.Errorf("%s -> %s: unexpected error %v", c.from, c.to, err)
		case c.code != "" && (err == nil || !asMoveError(err, &me) || me.code != c.code):
			t.Errorf("%s -> %s: got %v, want %s", c.from, c.to, err, c.code)
		}
	}
	// Folder collision: e.md has no file collision but its folder target exists.
	writeVaultFile(t, root, "e.md", "# E\n")
	writeVaultFile(t, root, "e/y.md", "# Y\n")
	if _, err := moveNote(root, "e.md", "d/x2.md"); err != nil {
		t.Errorf("e -> d/x2: %v", err)
	}
	writeVaultFile(t, root, "f.md", "# F\n")
	writeVaultFile(t, root, "f/z.md", "# Z\n")
	var me *moveError
	if _, err := moveNote(root, "f.md", "d2x.md"); err != nil {
		t.Errorf("f -> d2x: %v", err)
	}
	writeVaultFile(t, root, "g.md", "# G\n")
	writeVaultFile(t, root, "g/w.md", "# W\n")
	if _, err := moveNote(root, "g.md", "d.md"); !asMoveError(err, &me) || me.code != "already_exists" {
		t.Errorf("g -> d: got %v", err)
	}
}

func asMoveError(err error, target **moveError) bool {
	me, ok := err.(*moveError)
	if ok {
		*target = me
	}
	return ok
}

func TestPanelNoteMoveEndpoint(t *testing.T) {
	ctx := context.Background()
	origin := "https://staging.memtwig.com"
	srv, store, sess, _, _ := newPanelTestServer(t, 10*1024*1024, config.EmbeddingsConfig{Provider: "none"}, true, nil)
	u, tn, err := store.CreateUserWithTenant(ctx, "mv@example.com", "MV", 40, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	if _, _, err := sess.CreateSession(ctx, rec, u.ID, tn.ID); err != nil {
		t.Fatal(err)
	}
	cookie := rec.Result().Cookies()[0]

	do := func(method, target, body, org string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		if org != "" {
			req.Header.Set("Origin", org)
		}
		req.AddCookie(cookie)
		rr := httptest.NewRecorder()
		srv.ServeHTTP(rr, req)
		return rr
	}
	for _, n := range []struct{ p, c string }{
		{"progetti/memtwig.md", "# Memtwig\n"},
		{"progetti/memtwig/roadmap.md", "# Roadmap\nParte di: [Memtwig](../memtwig.md)\n"},
	} {
		b, _ := json.Marshal(map[string]string{"path": n.p, "content": n.c})
		if r := do(http.MethodPut, "/api/v1/note", string(b), origin); r.Code != http.StatusOK {
			t.Fatalf("seed %s: %d %s", n.p, r.Code, r.Body)
		}
	}

	if r := do(http.MethodPost, "/api/v1/note/move", `{"from":"progetti/memtwig.md","to":"progetti/cloud.md"}`, "https://evil.example"); r.Code != http.StatusForbidden {
		t.Fatalf("bad origin: %d", r.Code)
	}
	if r := do(http.MethodGet, "/api/v1/note/move", "", origin); r.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET: %d", r.Code)
	}
	if r := do(http.MethodPost, "/api/v1/note/move", `{"from":"progetti/memtwig.md","to":"../escape.md"}`, origin); r.Code != http.StatusBadRequest {
		t.Fatalf("traversal: %d", r.Code)
	}

	r := do(http.MethodPost, "/api/v1/note/move", `{"from":"progetti/memtwig.md","to":"progetti/cloud.md"}`, origin)
	if r.Code != http.StatusOK {
		t.Fatalf("move: %d %s", r.Code, r.Body)
	}
	var res noteMoveResult
	if err := json.Unmarshal(r.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Path != "progetti/cloud.md" || res.Moved["progetti/memtwig/roadmap.md"] != "progetti/cloud/roadmap.md" {
		t.Fatalf("result: %+v", res)
	}

	r = do(http.MethodGet, "/api/v1/notes", "", "")
	body := r.Body.String()
	if !strings.Contains(body, `"progetti/cloud/roadmap.md"`) || strings.Contains(body, `"progetti/memtwig.md"`) {
		t.Fatalf("notes after move: %s", body)
	}
	r = do(http.MethodGet, "/api/v1/note?path=progetti%2Fcloud%2Froadmap.md", "", "")
	if !strings.Contains(r.Body.String(), "../cloud.md") {
		t.Fatalf("child link not rewritten: %s", r.Body)
	}
}
