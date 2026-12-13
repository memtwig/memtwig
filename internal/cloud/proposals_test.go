package cloud

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/proposal"
)

func TestProposalInbox(t *testing.T) {
	ctx := t.Context()
	srv, store, sess, tm, _ := newPanelTestServer(t, 10<<20, config.EmbeddingsConfig{Provider: "none"}, false, nil)
	login := func(email string) (string, *http.Cookie) {
		u, tenant, err := store.CreateUserWithTenant(ctx, email, "User", 40, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		if _, _, err = sess.CreateSession(ctx, rec, u.ID, tenant.ID); err != nil {
			t.Fatal(err)
		}
		return tenant.ID, rec.Result().Cookies()[0]
	}
	tenant, cookie := login("one@example.com")
	_, other := login("two@example.com")
	var root, id, stale, private string
	err := tm.WithTenant(ctx, tenant, TenantOptions{}, func(tc *TenantContext) error {
		root = tc.VaultDir
		add := func(path string) string {
			p, added, err := proposal.Add(root, proposal.Proposal{Kind: "update", Path: path, Content: "new", Author: "Agent", Reason: "Fix"})
			if err != nil || !added {
				t.Fatalf("add: %v", err)
			}
			return p.ID
		}
		if err := os.WriteFile(filepath.Join(root, "a.md"), []byte("old"), 0600); err != nil {
			return err
		}
		id = add("a.md")
		private = add("private/hidden.md")
		stale = add("b.md")
		return os.WriteFile(filepath.Join(root, "b.md"), []byte("changed"), 0600)
	})
	if err != nil {
		t.Fatal(err)
	}
	const origin = "https://staging.memtwig.com"
	call := func(c *http.Cookie, method, suffix, source string, status int) string {
		t.Helper()
		rec := episodesPanelDo(t, srv, method, "/api/v1/proposals"+suffix, "", c, source)
		if rec.Code != status {
			t.Fatalf("%s %s: %d %s", method, suffix, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	call(nil, "GET", "", "", 401)
	list := call(cookie, "GET", "", "", 200)
	if !strings.Contains(list, id) || !strings.Contains(list, "Agent") || strings.Contains(list, private) {
		t.Fatal(list)
	}
	diff := call(cookie, "GET", "/"+id, "", 200)
	if !strings.Contains(diff, "- old") || !strings.Contains(diff, "+ new") {
		t.Fatal(diff)
	}
	call(cookie, "GET", "/"+private, "", 404)
	call(cookie, "POST", "/"+private+"/approve", origin, 404)
	call(other, "POST", "/"+id+"/approve", origin, 404)
	call(cookie, "POST", "/"+id+"/approve", "https://evil.example", 403)
	call(cookie, "POST", "/"+id+"/approve", origin, 200)
	call(cookie, "POST", "/"+id+"/approve", origin, 409)
	call(cookie, "POST", "/"+stale+"/approve", origin, 409)
	call(cookie, "POST", "/"+stale+"/reject", origin, 200)
	if list := call(cookie, "GET", "", "", 200); !strings.Contains(list, `"proposals":[]`) {
		t.Fatal(list)
	}
	for file, want := range map[string]string{"a.md": "new", "b.md": "changed"} {
		got, err := os.ReadFile(filepath.Join(root, file))
		if err != nil || string(got) != want {
			t.Fatalf("%s: %q %v", file, got, err)
		}
	}
}
