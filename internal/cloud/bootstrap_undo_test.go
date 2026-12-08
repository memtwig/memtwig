package cloud

import (
	"bytes"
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
	"github.com/memtwig/memtwig/internal/curator"
)

const pasteFixture = "```markdown\n" + `# About me
Backend developer and sysadmin based in Rome, running a small consultancy.
API key for reference: ` + testDistillSecret + `

<private>my home address is Via Segreta 1</private>

# Active projects
- Memtwig Cloud: hosted second brain over MCP, launching in December
- **Client Portal** - billing dashboard for a retail client, in QA

# Preferences
- Direct, concise answers in Italian
- No em dashes in written texts

# Tools & stack
- Go, Postgres, Neovim

# Key people
- Giulia: cofounder

# Recent decisions
- 2026-11-15: keep the engine pure Go
` + "```"

func doJSON(t *testing.T, srv *CloudServer, cookie *http.Cookie, method, target string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var rdr *bytes.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rdr = bytes.NewReader(raw)
	} else {
		rdr = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, target, rdr)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://staging.memtwig.com")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func walkVaultText(t *testing.T, vaultDir string) string {
	t.Helper()
	var b strings.Builder
	_ = filepath.WalkDir(vaultDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".md") {
			return nil
		}
		raw, _ := os.ReadFile(p)
		b.Write(raw)
		return nil
	})
	return b.String()
}

func TestBootstrapPromptAndPasteIn(t *testing.T) {
	ctx := context.Background()
	srv, store, sess, tm, _ := newPanelTestServer(t, 100*1024*1024, config.EmbeddingsConfig{Provider: "none"}, false, nil)
	tenant, cookie := createImportTestUser(t, store, sess, "paste@example.com")

	// Prompt endpoint: auth required, EN by default, IT on request.
	if rec := doJSON(t, srv, nil, http.MethodGet, "/api/v1/onboarding/bootstrap-prompt", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated prompt status=%d", rec.Code)
	}
	rec := doJSON(t, srv, cookie, http.MethodGet, "/api/v1/onboarding/bootstrap-prompt", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Active projects") {
		t.Fatalf("prompt EN status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, srv, cookie, http.MethodGet, "/api/v1/onboarding/bootstrap-prompt?lang=it", nil)
	if !strings.Contains(rec.Body.String(), "Progetti attivi") {
		t.Fatalf("prompt IT missing: %s", rec.Body.String())
	}

	// Paste: guards.
	if rec := doJSON(t, srv, nil, http.MethodPost, "/api/v1/bootstrap/paste", map[string]string{"text": pasteFixture}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated paste status=%d", rec.Code)
	}
	big := strings.Repeat("a", maxBootstrapPasteBytes+1)
	if rec := doJSON(t, srv, cookie, http.MethodPost, "/api/v1/bootstrap/paste", map[string]string{"text": big}); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize paste status=%d", rec.Code)
	}
	if rec := doJSON(t, srv, cookie, http.MethodPost, "/api/v1/bootstrap/paste", map[string]string{"text": pasteFixture, "source": "evil"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad source status=%d", rec.Code)
	}

	start := time.Now()
	rec = doJSON(t, srv, cookie, http.MethodPost, "/api/v1/bootstrap/paste", map[string]string{"text": pasteFixture, "source": "chatgpt"})
	if rec.Code != http.StatusOK {
		t.Fatalf("paste status=%d body=%s", rec.Code, rec.Body.String())
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("paste-in took %v (budget 5s)", time.Since(start))
	}
	var res bootstrapPasteResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Mode != "structured" || !res.ProfileUpdated || res.NotesCreated < 4 || res.Redactions == 0 || len(res.Projects) != 2 {
		t.Fatalf("unexpected paste result: %+v", res)
	}
	if !strings.Contains(res.MagicPrompt, "Using Memtwig, what do you know about my") || res.TopProject == "" {
		t.Fatalf("magic prompt not personalized: %+v", res)
	}

	_, vaultDir, gitDir, _, _ := tm.tenantDirs(tenant.ID)
	all := walkVaultText(t, vaultDir)
	if strings.Contains(all, testDistillSecret) || strings.Contains(all, "Via Segreta") {
		t.Fatalf("secret or private block persisted:\n%s", all)
	}
	profile, _ := os.ReadFile(filepath.Join(vaultDir, "persona", "profile.md"))
	if !strings.Contains(string(profile), "trust: human") || !strings.Contains(string(profile), curator.ProfileAutoStartMarker) ||
		!strings.Contains(string(profile), "Backend developer") || !strings.Contains(string(profile), "Giulia") {
		t.Fatalf("profile not bootstrapped:\n%s", profile)
	}
	prefs, _ := os.ReadFile(filepath.Join(vaultDir, "persona", "preferences.md"))
	if !strings.Contains(string(prefs), "Direct, concise answers in Italian") {
		t.Fatalf("preferences missing:\n%s", prefs)
	}
	proj, err := os.ReadFile(filepath.Join(vaultDir, "projects", "client-portal.md"))
	if err != nil || !strings.Contains(string(proj), "billing dashboard") || !strings.Contains(string(proj), "status: active") {
		t.Fatalf("starter project missing: %v\n%s", err, proj)
	}
	logOut, _ := runGit(ctx, gitDir, vaultDir, "log", "-n", "1", "--format=%s")
	if !strings.HasPrefix(strings.TrimSpace(logOut), "bootstrap: paste-in") {
		t.Fatalf("unexpected commit %q", logOut)
	}

	// A locked profile is respected on a second paste.
	locked := "# Me\n\n" + curator.ProfileLockMarker + "\nHAND WRITTEN\n"
	if err := os.WriteFile(filepath.Join(vaultDir, "persona", "profile.md"), []byte(locked), 0o644); err != nil {
		t.Fatal(err)
	}
	rec = doJSON(t, srv, cookie, http.MethodPost, "/api/v1/bootstrap/paste", map[string]string{"text": pasteFixture})
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	if rec.Code != http.StatusOK || !res.ProfileLocked || res.ProfileUpdated {
		t.Fatalf("locked paste result: %d %+v", rec.Code, res)
	}
	if after, _ := os.ReadFile(filepath.Join(vaultDir, "persona", "profile.md")); string(after) != locked {
		t.Fatalf("locked profile modified:\n%s", after)
	}
}

func TestBootstrapPasteUnstructuredUsesLLM(t *testing.T) {
	llm := newMockLLM(t)
	srv, store, sess, tm, workers := newPanelTestServer(t, 100*1024*1024, config.EmbeddingsConfig{Provider: "none"}, false, nil)
	workers.llm = llm.cfg()
	tenant, cookie := createImportTestUser(t, store, sess, "prose@example.com")
	prose := "I design onboarding flows at a fintech and lately I am redoing our signup. My token is " + testDistillSecret + ". I like short bullet answers."
	rec := doJSON(t, srv, cookie, http.MethodPost, "/api/v1/bootstrap/paste", map[string]string{"text": prose, "source": "claude"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var res bootstrapPasteResult
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	if res.Mode != "llm" || len(res.Projects) != 1 || res.Projects[0].Path != "projects/onboarding-revamp.md" {
		t.Fatalf("unexpected llm paste result: %+v", res)
	}
	if strings.Contains(llm.allBodies(), testDistillSecret) {
		t.Fatalf("secret reached the LLM")
	}
	_, vaultDir, _, _, _ := tm.tenantDirs(tenant.ID)
	if all := walkVaultText(t, vaultDir); strings.Contains(all, testDistillSecret) || !strings.Contains(all, "Product designer") {
		t.Fatalf("unexpected vault content:\n%s", all)
	}
}

func TestMagicPromptPersonalizedAndConnected(t *testing.T) {
	ctx := context.Background()
	srv, store, sess, tm, _ := newPanelTestServer(t, 100*1024*1024, config.EmbeddingsConfig{Provider: "none"}, false, nil)
	tenant, cookie := createImportTestUser(t, store, sess, "magic@example.com")
	if err := tm.EnsureTenant(ctx, tenant.ID); err != nil {
		t.Fatal(err)
	}
	_, vaultDir, _, _, _ := tm.tenantDirs(tenant.ID)

	// Empty vault: generic prompt, not connected.
	rec := doJSON(t, srv, cookie, http.MethodGet, "/api/v1/onboarding/magic-prompt", nil)
	var info magicPromptInfo
	_ = json.Unmarshal(rec.Body.Bytes(), &info)
	if rec.Code != http.StatusOK || info.TopProject != "" || info.Connected || info.Prompt == "" {
		t.Fatalf("empty vault magic prompt: %d %+v", rec.Code, info)
	}

	write := func(rel, content string, mod time.Time) {
		t.Helper()
		abs := filepath.Join(vaultDir, filepath.FromSlash(rel))
		_ = os.MkdirAll(filepath.Dir(abs), 0o755)
		if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(abs, mod, mod)
	}
	now := time.Now()
	write("projects/garden-planner.md", "# Garden Planner\n\nstatus: active\n", now.Add(-48*time.Hour))
	write("projects/atlas-crm.md", "# Atlas CRM\n\nstatus: active\n", now.Add(-1*time.Hour))
	write("projects/old-site.md", "# Old Site\n\nstatus: archived\n", now)
	write("projects/leaky.md", "# "+testDistillSecret+"\n\nstatus: active\n", now.Add(time.Minute))
	write("imported/raw/claude/2026-11/secret-plans.md", "# Secret Plans\n\nstatus: active\n", now.Add(time.Hour))

	if err := store.ActivateTrialIfPending(ctx, tenant.ID, now); err != nil {
		t.Fatal(err)
	}
	rec = doJSON(t, srv, cookie, http.MethodGet, "/api/v1/onboarding/magic-prompt?lang=it", nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &info)
	if info.TopProject != "Atlas CRM" || !strings.Contains(info.Prompt, "Atlas CRM") || !info.Connected {
		t.Fatalf("magic prompt not personalized/connected: %+v", info)
	}
	body := rec.Body.String()
	if strings.Contains(body, testDistillSecret) || strings.Contains(body, "Secret Plans") || strings.Contains(body, "imported/raw") || strings.Contains(body, "Old Site") {
		t.Fatalf("magic prompt leaked excluded content: %s", body)
	}
	if !strings.HasPrefix(info.Prompt, "Usando Memtwig") {
		t.Fatalf("expected Italian prompt, got %q", info.Prompt)
	}
}

func TestHistoryAndOneClickUndo(t *testing.T) {
	ctx := context.Background()
	srv, store, sess, tm, _ := newPanelTestServer(t, 100*1024*1024, config.EmbeddingsConfig{Provider: "none"}, false, nil)
	tenant, cookie := createImportTestUser(t, store, sess, "undo@example.com")

	rec := doJSON(t, srv, cookie, http.MethodPost, "/api/v1/bootstrap/paste", map[string]string{"text": pasteFixture})
	if rec.Code != http.StatusOK {
		t.Fatalf("paste status=%d", rec.Code)
	}
	var pasted bootstrapPasteResult
	_ = json.Unmarshal(rec.Body.Bytes(), &pasted)
	_, vaultDir, gitDir, _, _ := tm.tenantDirs(tenant.ID)

	// A non-memtwig commit (user edit) on top.
	if err := os.WriteFile(filepath.Join(vaultDir, "notes.md"), []byte("# Notes\n\nuser text\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	userSHA, err := gitCommitAll(ctx, gitDir, vaultDir, "user: manual edit")
	if err != nil || userSHA == "" {
		t.Fatalf("user commit: %v", err)
	}

	// History lists only reversible memtwig commits.
	rec = doJSON(t, srv, cookie, http.MethodGet, "/api/v1/history", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("history status=%d", rec.Code)
	}
	var hist struct {
		Entries []HistoryEntry `json:"commits"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &hist)
	if len(hist.Entries) != 1 || hist.Entries[0].SHA != pasted.Commit || hist.Entries[0].Kind != "bootstrap" || hist.Entries[0].Reverted {
		t.Fatalf("unexpected history: %+v (paste commit %s)", hist.Entries, pasted.Commit)
	}

	// Guards.
	if rec := doJSON(t, srv, nil, http.MethodPost, "/api/v1/undo/"+pasted.Commit, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated undo status=%d", rec.Code)
	}
	if rec := doJSON(t, srv, cookie, http.MethodPost, "/api/v1/undo/HEAD~1", nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("non-hex undo status=%d", rec.Code)
	}
	if rec := doJSON(t, srv, cookie, http.MethodPost, "/api/v1/undo/"+strings.Repeat("ab", 20), nil); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown sha undo status=%d", rec.Code)
	}
	if rec := doJSON(t, srv, cookie, http.MethodPost, "/api/v1/undo/"+userSHA, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("non-memtwig commit undo status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(t, srv, cookie, http.MethodGet, "/api/v1/undo/"+pasted.Commit, nil); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET undo status=%d", rec.Code)
	}

	// Undo the bootstrap (short SHA accepted).
	rec = doJSON(t, srv, cookie, http.MethodPost, "/api/v1/undo/"+pasted.Commit[:12], nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("undo status=%d body=%s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(vaultDir, "persona", "profile.md")); !os.IsNotExist(err) {
		t.Fatalf("profile should be gone after undo: %v", err)
	}
	if _, err := os.Stat(filepath.Join(vaultDir, "notes.md")); err != nil {
		t.Fatalf("user note must survive undo: %v", err)
	}
	rec = doJSON(t, srv, cookie, http.MethodGet, "/api/v1/history", nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &hist)
	if len(hist.Entries) != 1 || !hist.Entries[0].Reverted {
		t.Fatalf("history must mark the commit reverted: %+v", hist.Entries)
	}
	if rec := doJSON(t, srv, cookie, http.MethodPost, "/api/v1/undo/"+pasted.Commit, nil); rec.Code != http.StatusConflict {
		t.Fatalf("double undo status=%d", rec.Code)
	}
}

func TestUndoConflictAbortsCleanly(t *testing.T) {
	ctx := context.Background()
	srv, store, sess, tm, _ := newPanelTestServer(t, 100*1024*1024, config.EmbeddingsConfig{Provider: "none"}, false, nil)
	tenant, cookie := createImportTestUser(t, store, sess, "conflict@example.com")
	if err := tm.EnsureTenant(ctx, tenant.ID); err != nil {
		t.Fatal(err)
	}
	_, vaultDir, gitDir, _, _ := tm.tenantDirs(tenant.ID)
	note := filepath.Join(vaultDir, "projects", "alpha.md")
	_ = os.MkdirAll(filepath.Dir(note), 0o755)
	_ = os.WriteFile(note, []byte("# Alpha\n\nline one\n"), 0o644)
	if _, err := gitCommitAll(ctx, gitDir, vaultDir, "user: base"); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(note, []byte("# Alpha\n\nline one curated\n"), 0o644)
	curSHA, err := gitCommitAll(ctx, gitDir, vaultDir, "curator: tidy alpha")
	if err != nil {
		t.Fatal(err)
	}
	// Later user edit to the same line makes the revert conflict.
	_ = os.WriteFile(note, []byte("# Alpha\n\nline one curated and then edited by me\n"), 0o644)
	if _, err := gitCommitAll(ctx, gitDir, vaultDir, "user: edit alpha"); err != nil {
		t.Fatal(err)
	}

	rec := doJSON(t, srv, cookie, http.MethodPost, "/api/v1/undo/"+curSHA, nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "revert_conflict") {
		t.Fatalf("conflict undo status=%d body=%s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(gitDir, "REVERT_HEAD")); err == nil {
		t.Fatalf("revert left REVERT_HEAD behind")
	}
	if raw, _ := os.ReadFile(note); string(raw) != "# Alpha\n\nline one curated and then edited by me\n" {
		t.Fatalf("conflict must leave the user's note untouched:\n%s", raw)
	}
	status, _ := runGit(ctx, gitDir, vaultDir, "status", "--porcelain")
	if strings.TrimSpace(status) != "" {
		t.Fatalf("working tree dirty after aborted revert: %q", status)
	}
}

func TestUndoRememberBullet(t *testing.T) {
	ctx := context.Background()
	srv, store, sess, tm, _ := newPanelTestServer(t, 100*1024*1024, config.EmbeddingsConfig{Provider: "none"}, false, nil)
	tenant, cookie := createImportTestUser(t, store, sess, "remember@example.com")
	if err := tm.EnsureTenant(ctx, tenant.ID); err != nil {
		t.Fatal(err)
	}
	_, vaultDir, gitDir, _, _ := tm.tenantDirs(tenant.ID)
	content := "Prefers dark mode everywhere"
	hash := rememberContentHash(content)
	note := "# Preferences\n\nstatus: active\nUpdated: 2026-12-02\n\n- [2026-12-01 · claude] Keep answers short\n- [2026-12-02 · claude] " + content + "\n"
	_ = os.MkdirAll(filepath.Join(vaultDir, "persona"), 0o755)
	_ = os.WriteFile(filepath.Join(vaultDir, "persona", "preferences.md"), []byte(note), 0o644)

	if rec := doJSON(t, srv, cookie, http.MethodPost, "/api/v1/undo/"+hash[:12]+"?note=../../etc/passwd", nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("traversal note status=%d", rec.Code)
	}
	if rec := doJSON(t, srv, cookie, http.MethodPost, "/api/v1/undo/"+strings.Repeat("0", 12)+"?note=persona/preferences.md", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown hash status=%d", rec.Code)
	}
	rec := doJSON(t, srv, cookie, http.MethodPost, "/api/v1/undo/"+hash[:12]+"?note=persona/preferences.md", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("remember undo status=%d body=%s", rec.Code, rec.Body.String())
	}
	raw, _ := os.ReadFile(filepath.Join(vaultDir, "persona", "preferences.md"))
	if strings.Contains(string(raw), content) || !strings.Contains(string(raw), "Keep answers short") {
		t.Fatalf("wrong bullet removed:\n%s", raw)
	}
	logOut, _ := runGit(ctx, gitDir, vaultDir, "log", "-n", "1", "--format=%s")
	if !strings.HasPrefix(strings.TrimSpace(logOut), "undo: remember "+hash[:12]) {
		t.Fatalf("unexpected undo commit %q", logOut)
	}
}
