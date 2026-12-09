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

func TestMoveNoteRenamesAndRewritesLinks(t *testing.T) {
	root := t.TempDir()
	writeVaultFile(t, root, "progetti/memtwig.md", "# Memtwig\n\nSee [roadmap](memtwig/roadmap.md) and [rossi](../clienti/rossi.md).\n")
	writeVaultFile(t, root, "progetti/memtwig/roadmap.md", "# Roadmap\nParte di: [Memtwig](../memtwig.md)\n")
	writeVaultFile(t, root, "clienti/rossi.md", "# Rossi\n\nWorks on [[memtwig|the product]].\n"+
		"Link [m](../progetti/memtwig.md) and code `[m](../progetti/memtwig.md)`.\n```\n[[memtwig]]\n```\n")

	res, err := moveNote(root, "progetti/memtwig.md", "progetti/memtwig-cloud.md")
	if err != nil {
		t.Fatal(err)
	}
	if res.Path != "progetti/memtwig-cloud.md" || len(res.Moved) != 1 {
		t.Fatalf("unexpected result: %+v", res)
	}
	// The namesake folder is a separate thing and stays put.
	if _, err := os.Stat(filepath.Join(root, "progetti/memtwig/roadmap.md")); err != nil {
		t.Fatalf("folder should stay: %v", err)
	}
	if got := readVaultFile(t, root, "progetti/memtwig-cloud.md"); !strings.Contains(got, "[roadmap](memtwig/roadmap.md)") {
		t.Errorf("own links changed:\n%s", got)
	}
	if got := readVaultFile(t, root, "progetti/memtwig/roadmap.md"); !strings.Contains(got, "[Memtwig](../memtwig-cloud.md)") {
		t.Errorf("inbound relative link:\n%s", got)
	}
	other := readVaultFile(t, root, "clienti/rossi.md")
	for _, want := range []string{
		"[[memtwig-cloud|the product]]",
		"[m](../progetti/memtwig-cloud.md)",
		"`[m](../progetti/memtwig.md)`", // inline code untouched
		"```\n[[memtwig]]\n```",         // fenced code untouched
	} {
		if !strings.Contains(other, want) {
			t.Errorf("other note missing %q:\n%s", want, other)
		}
	}
}

func TestMoveNoteReparentsAndKeepsFolders(t *testing.T) {
	root := t.TempDir()
	writeVaultFile(t, root, "inbox/old/idea.md", "# Idea\n\n[home](../../home.md)\n")
	writeVaultFile(t, root, "home.md", "# Home\n\n[idea](inbox/old/idea.md)\n")

	if _, err := moveNote(root, "inbox/old/idea.md", "progetti/idea.md"); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(filepath.Join(root, "inbox", "old")); err != nil || !st.IsDir() {
		t.Errorf("emptied folder should stay, like in Obsidian")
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
	writeVaultFile(t, root, "b.md", "# B\n")
	cases := []struct{ from, to, code string }{
		{"a.md", "b.md", "already_exists"},
		{"missing.md", "z.md", "not_found"},
		{"../a.md", "z.md", "invalid_path"},
		{"a.md", "z.txt", "invalid_path"},
		{"a.md", ".git/a.md", "invalid_path"},
	}
	for _, c := range cases {
		_, err := moveNote(root, c.from, c.to)
		var me *moveError
		if !asMoveError(err, &me) || me.code != c.code {
			t.Errorf("%s -> %s: got %v, want %s", c.from, c.to, err, c.code)
		}
	}
	if _, err := moveNote(root, "a.md", "a/inside.md"); err != nil {
		t.Errorf("a.md -> a/inside.md is a plain move now: %v", err)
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
	if res.Path != "progetti/cloud.md" || len(res.Moved) != 1 {
		t.Fatalf("result: %+v", res)
	}

	r = do(http.MethodGet, "/api/v1/notes", "", "")
	body := r.Body.String()
	if !strings.Contains(body, `"progetti/cloud.md"`) || strings.Contains(body, `"progetti/memtwig.md"`) {
		t.Fatalf("notes after move: %s", body)
	}
	r = do(http.MethodGet, "/api/v1/note?path=progetti%2Fmemtwig%2Froadmap.md", "", "")
	if !strings.Contains(r.Body.String(), "../cloud.md") {
		t.Fatalf("child link not rewritten: %s", r.Body)
	}
}

func TestFolderCreateMoveDelete(t *testing.T) {
	ctx := context.Background()
	origin := "https://staging.memtwig.com"
	srv, store, sess, _, _ := newPanelTestServer(t, 10*1024*1024, config.EmbeddingsConfig{Provider: "none"}, true, nil)
	u, tn, err := store.CreateUserWithTenant(ctx, "fd@example.com", "FD", 40, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	if _, _, err := sess.CreateSession(ctx, rec, u.ID, tn.ID); err != nil {
		t.Fatal(err)
	}
	cookie := rec.Result().Cookies()[0]
	do := func(method, target, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.Header.Set("Origin", origin)
		req.AddCookie(cookie)
		rr := httptest.NewRecorder()
		srv.ServeHTTP(rr, req)
		return rr
	}
	if r := do(http.MethodPost, "/api/v1/folder", `{"path":"archivio/2026"}`); r.Code != http.StatusOK {
		t.Fatalf("create: %d %s", r.Code, r.Body)
	}
	if r := do(http.MethodPost, "/api/v1/folder", `{"path":"archivio/2026"}`); r.Code != http.StatusConflict {
		t.Fatalf("create twice: %d", r.Code)
	}
	for _, bad := range []string{`{"path":"../x"}`, `{"path":".git"}`, `{"path":""}`} {
		if r := do(http.MethodPost, "/api/v1/folder", bad); r.Code != http.StatusBadRequest {
			t.Fatalf("create %s: %d", bad, r.Code)
		}
	}
	r := do(http.MethodGet, "/api/v1/notes", "")
	if !strings.Contains(r.Body.String(), `"folders":["archivio","archivio/2026"]`) {
		t.Fatalf("empty folders not listed: %s", r.Body)
	}

	b, _ := json.Marshal(map[string]string{"path": "archivio/2026/q1.md", "content": "# Q1\n\n[home](../../home.md)\n"})
	do(http.MethodPut, "/api/v1/note", string(b))
	b, _ = json.Marshal(map[string]string{"path": "home.md", "content": "# Home\n\n[q1](archivio/2026/q1.md)\n"})
	do(http.MethodPut, "/api/v1/note", string(b))

	r = do(http.MethodPost, "/api/v1/note/move", `{"from":"archivio/2026","to":"old"}`)
	if r.Code != http.StatusOK {
		t.Fatalf("folder move: %d %s", r.Code, r.Body)
	}
	r = do(http.MethodGet, "/api/v1/note?path=home.md", "")
	if !strings.Contains(r.Body.String(), "(old/q1.md)") {
		t.Fatalf("inbound link: %s", r.Body)
	}
	r = do(http.MethodGet, "/api/v1/note?path=old%2Fq1.md", "")
	if !strings.Contains(r.Body.String(), "(../home.md)") {
		t.Fatalf("outbound link: %s", r.Body)
	}
	if r := do(http.MethodPost, "/api/v1/note/move", `{"from":"old","to":"old/inner"}`); r.Code != http.StatusBadRequest {
		t.Fatalf("move into itself: %d", r.Code)
	}

	r = do(http.MethodDelete, "/api/v1/folder?path=old", "")
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"notes":1`) {
		t.Fatalf("delete: %d %s", r.Code, r.Body)
	}
	r = do(http.MethodGet, "/api/v1/notes", "")
	if strings.Contains(r.Body.String(), `"path":"old/q1.md"`) || !strings.Contains(r.Body.String(), `"archivio"`) {
		t.Fatalf("after delete: %s", r.Body)
	}
	if r := do(http.MethodDelete, "/api/v1/folder?path=nope", ""); r.Code != http.StatusNotFound {
		t.Fatalf("delete missing: %d", r.Code)
	}
}
