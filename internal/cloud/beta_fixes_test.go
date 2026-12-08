package cloud

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/memtwig/memtwig/internal/config"
)

// Regression tests for the last pre-beta round (Vera V1-V3, Ugo R4 gc, interrupted revert).

// V1: the consent CSP must allow the 302 to the validated redirect_uri origin after
// Approve/Deny, otherwise Chrome blocks the redirect (form-action applies to redirects).
func TestRegression_VeraV1_ConsentCSPAllowsRedirectOrigin(t *testing.T) {
	st := newTestStack(t, 10)
	ctx := context.Background()

	rec := httptest.NewRecorder()
	st.server.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/oauth/register",
		strings.NewReader(`{"client_name":"Claude","redirect_uris":["https://claude.ai/api/mcp/auth_callback"]}`)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("DCR: %d %s", rec.Code, rec.Body.String())
	}
	var dcr struct {
		ClientID string `json:"client_id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &dcr)

	u, tenant, err := st.store.CreateUserWithTenant(ctx, "v1@example.com", "V1", DefaultMaxTenants, st.now)
	if err != nil {
		t.Fatal(err)
	}
	sessRec := httptest.NewRecorder()
	if _, _, err := st.sessions.CreateSession(ctx, sessRec, u.ID, tenant.ID); err != nil {
		t.Fatal(err)
	}
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {dcr.ClientID},
		"redirect_uri":          {"https://claude.ai/api/mcp/auth_callback"},
		"scope":                 {"mcp:read mcp:write"},
		"state":                 {"s"},
		"resource":              {"https://mcp.memtwig.com/mcp"},
		"code_challenge":        {"E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"},
		"code_challenge_method": {"S256"},
	}
	req := httptest.NewRequest(http.MethodGet, "/oauth/authorize?"+q.Encode(), nil)
	req.AddCookie(sessRec.Result().Cookies()[0])
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("consent page: %d %s", rec.Code, rec.Body.String())
	}
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "form-action 'self' https://claude.ai;") {
		t.Fatalf("consent CSP must allow redirect origin, got %q", csp)
	}
	if !strings.Contains(csp, "frame-ancestors 'none'") || !strings.Contains(csp, "default-src 'none'") {
		t.Fatalf("consent CSP lost its other directives: %q", csp)
	}
}

func TestRegression_VeraV1_ConsentCSPRejectsInjection(t *testing.T) {
	cases := map[string]string{
		"https://chatgpt.com/connector_platform_oauth_redirect": "form-action 'self' https://chatgpt.com;",
		"http://127.0.0.1:8765/cb":                              "form-action 'self' http://127.0.0.1:8765;",
		"javascript:alert(1)":                                   "form-action 'self';",
		"https://a.example;script-src *":                        "form-action 'self';",
	}
	for in, want := range cases {
		if got := consentCSP(in); !strings.Contains(got, want) {
			t.Errorf("consentCSP(%q) = %q, want %q", in, got, want)
		}
	}
}

// V2: auto gc/maintenance must run synchronously inside runGit (under the tenant lock),
// never detached.
func TestRegression_VeraV2_NoDetachedAutoGC(t *testing.T) {
	root := t.TempDir()
	gitDir, vaultDir := filepath.Join(root, "git"), filepath.Join(root, "vault")
	if err := os.MkdirAll(vaultDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := ensureGitRepo(ctx, gitDir, vaultDir); err != nil {
		t.Fatal(err)
	}
	// Every git run by the server sees detach disabled, so auto gc/maintenance after a
	// commit finishes before runGit returns, inside the tenant lock.
	for _, key := range []string{"gc.autoDetach", "maintenance.autoDetach"} {
		out, err := runGit(ctx, gitDir, vaultDir, "config", "--get", key)
		if err != nil || strings.TrimSpace(out) != "false" {
			t.Fatalf("%s = %q (%v), want false", key, out, err)
		}
	}
	if err := os.WriteFile(filepath.Join(vaultDir, "n.md"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := gitCommitAll(ctx, gitDir, vaultDir, "user: v2"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(gitDir, "gc.pid")); !os.IsNotExist(err) {
		t.Fatalf("gc.pid present after commit: detached gc still running (%v)", err)
	}
}

// V3: the query embedding runs before the tenant lock, and provider errors never reach
// the client.
func TestRegression_VeraV3_QueryEmbeddingOutsideLock(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	embSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"embedding": []float32{1, 0}}}})
	}))
	defer embSrv.Close()
	t.Setenv("MEMTWIG_TEST_EMB_KEY", "test")
	mgr, err := NewTenantManager(TenantManagerConfig{DataRoot: t.TempDir(), MaxOpen: 4, Embeddings: config.EmbeddingsConfig{
		Provider: "openai", Model: "m", Endpoint: embSrv.URL, APIKeyEnv: "MEMTWIG_TEST_EMB_KEY", TimeoutMS: 10000,
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	auth := AuthenticatorFunc(func(r *http.Request) (Principal, error) {
		return Principal{TenantID: "tnt-v3", UserID: "usr_v3"}, nil
	})
	h, _ := NewMCPHandler(MCPHandlerConfig{Tenants: mgr, Auth: auth})
	payload, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "memory_search", "arguments": map[string]any{"query": "anything"}}})
	done := make(chan string, 1)
	go func() {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(payload)))
		done <- rec.Body.String()
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("embedding request never started")
	}
	lockFree := make(chan error, 1)
	go func() {
		lockFree <- mgr.WithTenant(context.Background(), "tnt-v3", TenantOptions{}, func(*TenantContext) error { return nil })
	}()
	select {
	case err := <-lockFree:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("tenant lock held while waiting for the query embedding")
	}
	close(release)
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("search did not finish")
	}
}

func TestRegression_VeraV3_FallbackWarningHidesProviderError(t *testing.T) {
	embSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream error at /client/v4/accounts/acct-SECRET-123/ai/run", http.StatusInternalServerError)
	}))
	defer embSrv.Close()
	t.Setenv("MEMTWIG_TEST_EMB_KEY", "test")
	mgr, err := NewTenantManager(TenantManagerConfig{DataRoot: t.TempDir(), MaxOpen: 4, Embeddings: config.EmbeddingsConfig{
		Provider: "openai", Model: "m", Endpoint: embSrv.URL + "/client/v4/accounts/acct-SECRET-123/ai", APIKeyEnv: "MEMTWIG_TEST_EMB_KEY", TimeoutMS: 2000,
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	auth := AuthenticatorFunc(func(r *http.Request) (Principal, error) {
		return Principal{TenantID: "tnt-v3b", UserID: "usr_v3b"}, nil
	})
	h, _ := NewMCPHandler(MCPHandlerConfig{Tenants: mgr, Auth: auth})
	call := func(name string, args map[string]any) string {
		payload, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": name, "arguments": args}})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(payload)))
		return rec.Body.String()
	}
	call("memory_write", map[string]any{"vault": "personal", "path": "wombat.md", "content": "# Wombat\n\nDigs burrows."})
	out := call("memory_search", map[string]any{"query": "wombat"})
	if strings.Contains(out, "acct-SECRET-123") || strings.Contains(out, embSrv.URL) {
		t.Fatalf("raw provider error leaked to client: %s", out)
	}
	if !strings.Contains(out, "falling back to keyword search") || !strings.Contains(out, "wombat.md") {
		t.Fatalf("expected BM25 result with generic warning: %s", out)
	}
}

// R4: git history counts in the quota; loose objects are packed (gc --prune=now) under the
// tenant lock before a write is refused.
func TestRegression_UgoR4_GCBeforeQuotaReject(t *testing.T) {
	mgr, err := NewTenantManager(TenantManagerConfig{DataRoot: t.TempDir(), MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	ctx := context.Background()
	const tenantID = "tnt-r4"
	// 20 versions of a 16 KB incompressible note: loose blobs do not delta, a pack does.
	base := make([]byte, 8192)
	_, _ = rand.Read(base)
	body := hex.EncodeToString(base)
	var before int64
	err = mgr.WithTenant(ctx, tenantID, TenantOptions{}, func(tc *TenantContext) error {
		for i := 0; i < 20; i++ {
			content := "# Big\n\n" + body + "\nrev " + strings.Repeat("!", i) + "\n"
			if err := os.WriteFile(filepath.Join(tc.VaultDir, "big.md"), []byte(content), 0o600); err != nil {
				return err
			}
			if _, err := gitCommitAll(ctx, tc.GitDir, tc.VaultDir, "user: r4"); err != nil {
				return err
			}
		}
		var mErr error
		before, mErr = TenantStorageBytes(tc.RootDir)
		return mErr
	})
	if err != nil {
		t.Fatal(err)
	}

	auth := AuthenticatorFunc(func(r *http.Request) (Principal, error) {
		return Principal{TenantID: tenantID, UserID: "usr_r4"}, nil
	})
	h, _ := NewMCPHandler(MCPHandlerConfig{Tenants: mgr, Auth: auth, MaxTenantBytes: before - 1})
	payload, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "memory_write", "arguments": map[string]any{"vault": "personal", "path": "small.md", "content": "# Small\n"}}})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(payload)))
	if strings.Contains(rec.Body.String(), "quota exceeded") {
		t.Fatalf("write refused although gc frees space (before=%d): %s", before, rec.Body.String())
	}
	var after int64
	_ = mgr.WithTenant(ctx, tenantID, TenantOptions{}, func(tc *TenantContext) error {
		after, _ = TenantStorageBytes(tc.RootDir)
		ran, err := compactTenantGit(ctx, tc.GitDir, tc.VaultDir)
		if err != nil || ran {
			t.Fatalf("second compaction should be a no-op: ran=%v err=%v", ran, err)
		}
		return nil
	})
	if after >= before {
		t.Fatalf("gc did not shrink tenant storage: before=%d after=%d", before, after)
	}
	t.Logf("tenant storage before gc %d bytes, after %d bytes", before, after)
}

// Revert: a crash mid-revert is rolled back when the tenant is first opened, before any
// write, so notes written after the restart survive.
func TestRegression_UgoInterruptedRevertRecoveredOnOpen(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()
	const tenantID = "tnt-rev"
	mgr, err := NewTenantManager(TenantManagerConfig{DataRoot: root, MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	var gitDir string
	err = mgr.WithTenant(ctx, tenantID, TenantOptions{}, func(tc *TenantContext) error {
		gitDir = tc.GitDir
		note := filepath.Join(tc.VaultDir, "n.md")
		for _, step := range []struct{ content, msg string }{{"a\n", "user: base"}, {"b\n", "curator: tidy"}, {"c\n", "user: edit"}} {
			if err := os.WriteFile(note, []byte(step.content), 0o600); err != nil {
				return err
			}
			if _, err := gitCommitAll(ctx, tc.GitDir, tc.VaultDir, step.msg); err != nil {
				return err
			}
		}
		// Simulate the crash: a conflicting revert left in progress.
		if _, err := runGit(ctx, tc.GitDir, tc.VaultDir, "revert", "--no-edit", "HEAD~1"); err == nil {
			t.Fatal("expected a conflicting revert")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(gitDir, "REVERT_HEAD")); err != nil {
		t.Fatalf("setup: REVERT_HEAD missing: %v", err)
	}
	_ = mgr.Close()

	// Restart: first open must clear the revert before the write below lands.
	mgr2, err := NewTenantManager(TenantManagerConfig{DataRoot: root, MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr2.Close()
	err = mgr2.WithTenant(ctx, tenantID, TenantOptions{}, func(tc *TenantContext) error {
		if _, err := os.Stat(filepath.Join(tc.GitDir, "REVERT_HEAD")); !os.IsNotExist(err) {
			t.Fatalf("REVERT_HEAD survived tenant open: %v", err)
		}
		got, _ := os.ReadFile(filepath.Join(tc.VaultDir, "n.md"))
		if string(got) != "c\n" {
			t.Fatalf("n.md not restored to HEAD after recovery: %q", got)
		}
		return os.WriteFile(filepath.Join(tc.VaultDir, "after.md"), []byte("# After crash\n"), 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr2.RevertLastCuratorCommit(ctx, tenantID); err != nil && !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("revert after recovery: %v", err)
	}
	err = mgr2.WithTenant(ctx, tenantID, TenantOptions{}, func(tc *TenantContext) error {
		got, err := os.ReadFile(filepath.Join(tc.VaultDir, "after.md"))
		if err != nil || string(got) != "# After crash\n" {
			t.Fatalf("note written after the crash was lost: %q %v", got, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
