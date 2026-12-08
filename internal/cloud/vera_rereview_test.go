package cloud

import (
	"bytes"
	"context"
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
	"github.com/memtwig/memtwig/internal/index"
)

// Regression tests for Vera's re-review of ff91ca6 (N1-N3, /login).

type jobStatusFn func(t *testing.T, id string) string

// N1: a retryable failure must not collide with a queued twin on the same dedupe_key.
func runFailJobDedupeScenario(t *testing.T, st ControlPlaneStore, status jobStatusFn, tenantID string) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	key := "export:" + tenantID
	if ok, err := st.EnqueueJob(ctx, Job{TenantID: tenantID, Kind: "export", DedupeKey: key, RunAfter: now, CreatedAt: now, UpdatedAt: now}); err != nil || !ok {
		t.Fatalf("enqueue A: ok=%v err=%v", ok, err)
	}
	a, ok, err := st.ClaimNextJob(ctx, "w1", []string{"export"}, 10*time.Minute, now.Add(time.Second))
	if err != nil || !ok {
		t.Fatalf("claim A: ok=%v err=%v", ok, err)
	}
	// While A runs, the same dedupe key is enqueued again (A is no longer 'queued').
	if ok, err := st.EnqueueJob(ctx, Job{TenantID: tenantID, Kind: "export", DedupeKey: key, RunAfter: now, CreatedAt: now, UpdatedAt: now}); err != nil || !ok {
		t.Fatalf("enqueue B: ok=%v err=%v", ok, err)
	}
	if err := st.FailJob(ctx, a.ID, "provider timeout", now.Add(time.Minute), false, now.Add(2*time.Second)); err != nil {
		t.Fatalf("FailJob with queued twin must not error, got %v", err)
	}
	if got := status(t, a.ID); got != "completed" {
		t.Fatalf("A with queued twin: want completed (superseded), got %s", got)
	}
	b, ok, err := st.ClaimNextJob(ctx, "w1", []string{"export"}, 10*time.Minute, now.Add(3*time.Second))
	if err != nil || !ok {
		t.Fatalf("claim B: ok=%v err=%v", ok, err)
	}
	if err := st.FailJob(ctx, b.ID, "provider timeout", now.Add(time.Minute), false, now.Add(4*time.Second)); err != nil {
		t.Fatalf("FailJob B: %v", err)
	}
	if got := status(t, b.ID); got != "queued" {
		t.Fatalf("B without twin: want queued for retry, got %s", got)
	}
}

func TestRegression_VeraN1_FailJobDedupeMemStore(t *testing.T) {
	ms := NewMemStore()
	runFailJobDedupeScenario(t, ms, func(t *testing.T, id string) string {
		ms.mu.Lock()
		defer ms.mu.Unlock()
		return ms.jobs[id].Status
	}, "tnt-n1")
}

func TestRegression_VeraN1_FailJobDedupePG(t *testing.T) {
	dbURL := strings.TrimSpace(os.Getenv("MEMTWIG_TEST_POSTGRES_URL"))
	if dbURL == "" {
		t.Skip("set MEMTWIG_TEST_POSTGRES_URL to run live Postgres tests")
	}
	ctx := context.Background()
	pg, err := NewPGStore(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()
	if err := pg.RunMigrations(ctx); err != nil {
		t.Fatal(err)
	}
	_, tn, err := pg.CreateUserWithTenant(ctx, "n1-"+randomID("u")+"@example.com", "", 1000, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pg.pool.Exec(ctx, `DELETE FROM jobs WHERE tenant_id = $1`, tn.ID) })
	runFailJobDedupeScenario(t, pg, func(t *testing.T, id string) string {
		var s string
		if err := pg.pool.QueryRow(ctx, `SELECT status FROM jobs WHERE id = $1`, id).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}, tn.ID)
}

// N2: cloud memory_search embeds the query with the cloud provider, so vectors written by
// the embed worker are used (FTS alone cannot find this note).
func TestRegression_VeraN2_CloudSearchUsesVectors(t *testing.T) {
	var queries int
	embSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		type item struct {
			Embedding []float32 `json:"embedding"`
		}
		out := struct {
			Data []item `json:"data"`
		}{}
		for _, in := range req.Input {
			if strings.Contains(in, "marsupial") {
				queries++
			}
			out.Data = append(out.Data, item{Embedding: []float32{1, 0}})
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer embSrv.Close()
	t.Setenv("MEMTWIG_TEST_EMB_KEY", "test")

	root := t.TempDir()
	mgr, err := NewTenantManager(TenantManagerConfig{DataRoot: root, MaxOpen: 4, Embeddings: config.EmbeddingsConfig{
		Provider: "openai", Model: "test-model", Endpoint: embSrv.URL, APIKeyEnv: "MEMTWIG_TEST_EMB_KEY", TimeoutMS: 2000,
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	auth := AuthenticatorFunc(func(r *http.Request) (Principal, error) {
		return Principal{TenantID: "tnt-n2", UserID: "usr_n2"}, nil
	})
	h, _ := NewMCPHandler(MCPHandlerConfig{Tenants: mgr, Auth: auth})
	call := func(name string, args map[string]any) string {
		payload, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": name, "arguments": args}})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(payload)))
		return rec.Body.String()
	}
	call("memory_write", map[string]any{"vault": "personal", "path": "kangaroo.md", "content": "# Kangaroo\n\nHops around Australia."})
	call("memory_write", map[string]any{"vault": "personal", "path": "taxes.md", "content": "# Taxes\n\nFile the yearly return."})
	// Simulate the embed worker: index (Provider=none on request path) and store vectors.
	if err := mgr.WithTenant(context.Background(), "tnt-n2", TenantOptions{}, func(tc *TenantContext) error {
		if _, err := tc.Store.EnsureFresh(context.Background(), tc.Cfg); err != nil {
			return err
		}
		if _, err := tc.Store.DB.Exec(`UPDATE chunks SET embedding = ? WHERE rel_path = 'kangaroo.md'`, index.EncodeFloat32s([]float32{1, 0})); err != nil {
			return err
		}
		// cos([1,0], [0.196,0.98]) ~ 0.196: below the default 0.45 threshold (Vera N2 probe).
		_, err := tc.Store.DB.Exec(`UPDATE chunks SET embedding = ? WHERE rel_path = 'taxes.md'`, index.EncodeFloat32s([]float32{0.196, 0.98}))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	out := call("memory_search", map[string]any{"query": "marsupial"})
	if queries == 0 {
		t.Fatalf("query was not embedded with the cloud provider; response: %s", out)
	}
	if !strings.Contains(out, "kangaroo.md") {
		t.Fatalf("vector hit missing from cloud search: %s", out)
	}
	if strings.Contains(out, "taxes.md") {
		t.Fatalf("note below cosine threshold must not be returned: %s", out)
	}
}

// N3: a cancelled request context must not kill git, and a stale index.lock is cleared.
func TestRegression_VeraN3_GitSurvivesCancelAndStaleLock(t *testing.T) {
	root := t.TempDir()
	mgr, err := NewTenantManager(TenantManagerConfig{DataRoot: root, MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	if err := mgr.EnsureTenant(context.Background(), "tnt-n3"); err != nil {
		t.Fatal(err)
	}
	err = mgr.WithTenant(context.Background(), "tnt-n3", TenantOptions{}, func(tc *TenantContext) error {
		if err := os.WriteFile(filepath.Join(tc.VaultDir, "a.md"), []byte("# A\n"), 0o600); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(tc.GitDir, "index.lock"), nil, 0o600); err != nil {
			return err
		}
		cancelled, cancel := context.WithCancel(context.Background())
		cancel()
		sha, err := gitCommitAll(cancelled, tc.GitDir, tc.VaultDir, "user: test")
		if err != nil {
			return err
		}
		if sha == "" {
			t.Fatal("expected a commit")
		}
		if _, err := os.Stat(filepath.Join(tc.GitDir, "index.lock")); !os.IsNotExist(err) {
			t.Fatalf("index.lock still present: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("commit with cancelled ctx + stale lock: %v", err)
	}
}

// /login: the OAuth LoginURL target exists, carries ?next= into the magic link, and the
// link's confirm page resumes there.
func TestRegression_VeraLoginPageResumesOAuth(t *testing.T) {
	st := newTestStack(t, 10)
	next := "/oauth/authorize?client_id=cli_x&response_type=code"

	rec := httptest.NewRecorder()
	st.server.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/login?next="+url.QueryEscape(next), nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `name="redirect"`) ||
		!strings.Contains(rec.Body.String(), "/oauth/authorize?client_id=cli_x") {
		t.Fatalf("GET /login: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/login?next="+url.QueryEscape("https://evil.example/"), nil))
	if strings.Contains(rec.Body.String(), "evil.example") {
		t.Fatal("absolute next must be dropped")
	}

	form := url.Values{"email": {"login@example.com"}, "redirect": {next}}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/magic-link/request", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://mcp.memtwig.com")
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Check your email") {
		t.Fatalf("form magic-link request: %d %s", rec.Code, rec.Body.String())
	}
	link, _ := url.Parse(st.mailer.links[len(st.mailer.links)-1].url)
	if link.Query().Get("redirect") != next {
		t.Fatalf("magic link lost redirect: %s", link)
	}
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, link.RequestURI(), nil))
	if !strings.Contains(rec.Body.String(), `value="/oauth/authorize?client_id=cli_x&amp;response_type=code"`) {
		t.Fatalf("confirm page lost redirect: %s", rec.Body.String())
	}

	// Form errors render the login page with a readable message, not raw JSON.
	bad := url.Values{"email": {"not-an-email"}}
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/magic-link/request", strings.NewReader(bad.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://mcp.memtwig.com")
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") ||
		!strings.Contains(rec.Body.String(), "Enter a valid email address.") {
		t.Fatalf("form invalid email: %d %q %s", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}
	// The error page keeps a safe redirect and drops an unsafe one.
	for _, c := range []struct {
		redirect string
		want     string
	}{
		{next, `value="/oauth/authorize?client_id=cli_x&amp;response_type=code"`},
		{"https://evil.example/cb", `name="redirect" value=""`},
		{"//evil.example/cb", `name="redirect" value=""`},
	} {
		badR := url.Values{"email": {"not-an-email"}, "redirect": {c.redirect}}
		req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/magic-link/request", strings.NewReader(badR.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", "https://mcp.memtwig.com")
		rec = httptest.NewRecorder()
		st.server.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), c.want) || strings.Contains(rec.Body.String(), "evil.example") {
			t.Fatalf("error page redirect for %q: %d %s", c.redirect, rec.Code, rec.Body.String())
		}
	}
	for i := 0; i < 3; i++ { // same email: 1 already sent above, limit is 3 per 15 min
		req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/magic-link/request", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", "https://mcp.memtwig.com")
		rec = httptest.NewRecorder()
		st.server.ServeHTTP(rec, req)
	}
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), "Too many sign-in requests") {
		t.Fatalf("form rate limit: %d %s", rec.Code, rec.Body.String())
	}
	// JSON clients still get JSON errors.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/magic-link/request", strings.NewReader(`{"email":"bad"}`))
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"invalid_email"`) {
		t.Fatalf("json invalid email: %d %s", rec.Code, rec.Body.String())
	}

	// Cross-origin form post is refused.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/magic-link/request", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://evil.example")
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin form: want 403, got %d", rec.Code)
	}
}
