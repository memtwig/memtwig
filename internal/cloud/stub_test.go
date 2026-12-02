package cloud

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/embed"
)

func TestValidateStubHosts(t *testing.T) {
	// No stub active: production hosts are allowed.
	if err := ValidateStubHosts(StubFlags{}, "https://mcp.memtwig.com", "https://app.memtwig.com", []string{"https://memtwig.com"}); err != nil {
		t.Fatalf("no stubs should allow prod hosts: %v", err)
	}

	allFlags := []struct {
		name  string
		flags StubFlags
	}{
		{"stub_mailer", StubFlags{StubMailer: "outbox"}},
		{"dev_log_mailer", StubFlags{DevLogMailer: true}},
		{"billing_stub", StubFlags{BillingStub: true}},
		{"embed_stub", StubFlags{EmbedProvider: "stub"}},
		{"embed_stub_upper", StubFlags{EmbedProvider: "STUB"}},
	}

	allowed := []string{
		"https://staging.memtwig.com",
		"https://api.staging.memtwig.com",
		"https://staging.memtwig.com.",
		"http://localhost:8080",
		"http://127.0.0.1:18080",
		"http://[::1]:8080",
	}
	rejected := []string{
		"https://mcp.memtwig.com",
		"https://app.memtwig.com",
		"https://memtwig.com",
		"https://staging-prod.memtwig.com",
		"https://mystaging.memtwig.com",
		"https://memtwig.com.staging",
		"https://example.com",
		"http://62.238.24.43:8080",
		"",
		"not-a-url",
	}

	for _, f := range allFlags {
		t.Run(f.name, func(t *testing.T) {
			for _, u := range allowed {
				if err := ValidateStubHosts(f.flags, u, u, []string{u}); err != nil {
					t.Errorf("flag=%s host=%s rejected unexpectedly: %v", f.name, u, err)
				}
			}
			for _, u := range rejected {
				if err := ValidateStubHosts(f.flags, u, "https://staging.memtwig.com", []string{"https://staging.memtwig.com"}); err == nil {
					t.Errorf("flag=%s issuer=%q must be rejected", f.name, u)
				}
				if err := ValidateStubHosts(f.flags, "https://staging.memtwig.com", u, []string{"https://staging.memtwig.com"}); err == nil {
					t.Errorf("flag=%s appURL=%q must be rejected", f.name, u)
				}
				if err := ValidateStubHosts(f.flags, "https://staging.memtwig.com", "https://staging.memtwig.com", []string{"https://staging.memtwig.com", u}); err == nil {
					t.Errorf("flag=%s rpOrigin=%q must be rejected", f.name, u)
				}
			}
		})
	}
}

func TestOutboxMailer(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "outbox")
	mailer, err := NewOutboxMailer(dir)
	if err != nil {
		t.Fatalf("NewOutboxMailer: %v", err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat outbox dir: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o700 {
		t.Fatalf("outbox dir perm = %04o, want 0700", perm)
	}

	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	secretToken := "ml_secret_token_never_log_123456"
	link := "https://staging.memtwig.com/login?token=" + secretToken
	if err := mailer.SendMagicLink(context.Background(), "alice@example.com", link, "signup"); err != nil {
		t.Fatalf("SendMagicLink: %v", err)
	}

	if strings.Contains(logBuf.String(), secretToken) {
		t.Fatalf("magic link token leaked in server log: %s", logBuf.String())
	}

	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 outbox file, got %d (err=%v)", len(entries), err)
	}
	fpath := filepath.Join(dir, entries[0].Name())
	finfo, err := os.Stat(fpath)
	if err != nil {
		t.Fatalf("stat outbox file: %v", err)
	}
	if perm := finfo.Mode().Perm(); perm != 0o600 {
		t.Fatalf("outbox file perm = %04o, want 0600", perm)
	}
	raw, err := os.ReadFile(fpath)
	if err != nil {
		t.Fatalf("read outbox file: %v", err)
	}
	if !strings.Contains(string(raw), "To: alice@example.com\n") || !strings.Contains(string(raw), "Link: "+link+"\n") {
		t.Fatalf("unexpected outbox file contents:\n%s", string(raw))
	}
}

func newStagingStubStack(t *testing.T, store ControlPlaneStore, outboxDir string, embedProvider string) (*CloudServer, *SessionManager, *BillingService, *TenantManager, *WorkerPool) {
	t.Helper()
	nowFn := func() time.Time { return time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC) }
	origin := "https://staging.memtwig.com"

	mailer, err := NewOutboxMailer(outboxDir)
	if err != nil {
		t.Fatalf("NewOutboxMailer: %v", err)
	}
	tm, err := NewTenantManager(TenantManagerConfig{
		DataRoot:   t.TempDir(),
		MaxOpen:    16,
		Embeddings: config.EmbeddingsConfig{Provider: embedProvider},
		Now:        nowFn,
	})
	if err != nil {
		t.Fatalf("NewTenantManager: %v", err)
	}
	t.Cleanup(func() { _ = tm.Close() })

	rl := NewRateLimiter(nowFn)
	sess, err := NewSessionManager(SessionManagerConfig{
		Store:          store,
		Tenants:        tm,
		Mailer:         mailer,
		RateLimiter:    rl,
		AppBaseURL:     origin,
		AllowedOrigins: []string{origin},
		SecureCookie:   true,
		MaxTenants:     40,
		Now:            nowFn,
	})
	if err != nil {
		t.Fatalf("NewSessionManager: %v", err)
	}
	oa, err := NewOAuthServer(OAuthConfig{
		Store:        store,
		Sessions:     sess,
		RateLimiter:  rl,
		Issuer:       origin,
		ResourceURL:  origin + "/mcp",
		LoginURL:     origin + "/login",
		SecureCookie: true,
		Now:          nowFn,
	})
	if err != nil {
		t.Fatalf("NewOAuthServer: %v", err)
	}
	bill, err := NewBillingService(BillingConfig{
		Store:           store,
		Sessions:        sess,
		SuccessURL:      origin + "/billing?status=success",
		CancelURL:       origin + "/billing?status=cancel",
		PortalReturnURL: origin + "/billing",
		Stub:            true,
		Now:             nowFn,
	})
	if err != nil {
		t.Fatalf("NewBillingService: %v", err)
	}
	workers, err := NewWorkerPool(WorkerPoolConfig{
		Store:   store,
		Tenants: tm,
		Workers: 1,
	})
	if err != nil {
		t.Fatalf("NewWorkerPool: %v", err)
	}
	srv, err := NewCloudServer(ServerConfig{
		Store:    store,
		Tenants:  tm,
		Sessions: sess,
		OAuth:    oa,
		Billing:  bill,
		Workers:  workers,
		Version:  "test-staging",
	})
	if err != nil {
		t.Fatalf("NewCloudServer: %v", err)
	}
	return srv, sess, bill, tm, workers
}

func TestBillingStub(t *testing.T) {
	ctx := context.Background()
	store := NewMemStore()
	origin := "https://staging.memtwig.com"
	srv, sess, _, _, _ := newStagingStubStack(t, store, filepath.Join(t.TempDir(), "outbox"), "stub")

	// Tenant 1: checkout -> active -> process restart -> portal cancel -> readonly.
	u1, t1, err := store.CreateUserWithTenant(ctx, "stub1@example.com", "Stub1", 40, time.Now().UTC())
	if err != nil {
		t.Fatalf("CreateUserWithTenant: %v", err)
	}
	sessRec := httptest.NewRecorder()
	if _, _, err := sess.CreateSession(ctx, sessRec, u1.ID, t1.ID); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	cookie1 := sessRec.Result().Cookies()[0]

	// Create checkout session returns local stub checkout URL.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/billing/checkout", strings.NewReader(`{"plan":"personal"}`))
	req.Header.Set("Origin", origin)
	req.AddCookie(cookie1)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("checkout create: %d %s", rec.Code, rec.Body.String())
	}
	var ckResp struct {
		URL string `json:"url"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &ckResp)
	if !strings.HasPrefix(ckResp.URL, stubCheckoutPath+"?price=") {
		t.Fatalf("unexpected stub checkout URL: %q", ckResp.URL)
	}

	// GET stub checkout page: valid plan renders staging banner and clean title (no em dash).
	req = httptest.NewRequest(http.MethodGet, ckResp.URL, nil)
	req.AddCookie(cookie1)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET stub checkout: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "\u2014") {
		t.Fatalf("stub checkout page must not contain em dash")
	}

	// Invalid plan on GET and POST -> 400.
	req = httptest.NewRequest(http.MethodGet, stubCheckoutPath+"?price=price_evil", nil)
	req.AddCookie(cookie1)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("GET invalid plan: got %d, want 400", rec.Code)
	}
	req = httptest.NewRequest(http.MethodPost, stubCheckoutPath, strings.NewReader("price=price_evil"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", origin)
	req.AddCookie(cookie1)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST invalid plan: got %d, want 400", rec.Code)
	}

	// CSRF Origin mismatch -> 403.
	req = httptest.NewRequest(http.MethodPost, stubCheckoutPath, strings.NewReader("price="+stubPricePersonalMonthly))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://evil.example")
	req.AddCookie(cookie1)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("POST bad Origin: got %d, want 403", rec.Code)
	}

	// Valid POST checkout -> 303 + active subscription + active tenant.
	req = httptest.NewRequest(http.MethodPost, stubCheckoutPath, strings.NewReader("price="+stubPricePersonalMonthly))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", origin)
	req.AddCookie(cookie1)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST stub checkout: got %d (%s), want 303", rec.Code, rec.Body.String())
	}
	sub, err := store.GetSubscriptionByTenant(ctx, t1.ID)
	if err != nil || sub.Status != "active" {
		t.Fatalf("expected active sub after stub checkout, got %+v (err=%v)", sub, err)
	}
	gotTenant, _ := store.GetTenantByID(ctx, t1.ID)
	if gotTenant.Status != "active" {
		t.Fatalf("expected active tenant, got %s", gotTenant.Status)
	}

	// Simulate process restart: brand new BillingService (empty in-memory stub map) sharing the same store.
	restartedSrv, _, _, _, _ := newStagingStubStack(t, store, filepath.Join(t.TempDir(), "outbox2"), "stub")

	// Portal GET still works after restart (rebuilds snapshot from DB).
	req = httptest.NewRequest(http.MethodGet, stubPortalPath, nil)
	req.AddCookie(cookie1)
	rec = httptest.NewRecorder()
	restartedSrv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET stub portal after restart: got %d (%s), want 200", rec.Code, rec.Body.String())
	}

	// Portal POST cancel -> 303 + canceled + tenant readonly.
	req = httptest.NewRequest(http.MethodPost, stubPortalPath, strings.NewReader("action=cancel"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", origin)
	req.AddCookie(cookie1)
	rec = httptest.NewRecorder()
	restartedSrv.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST stub portal cancel: got %d (%s), want 303", rec.Code, rec.Body.String())
	}
	sub, _ = store.GetSubscriptionByTenant(ctx, t1.ID)
	gotTenant, _ = store.GetTenantByID(ctx, t1.ID)
	if sub.Status != "canceled" || gotTenant.Status != "readonly" {
		t.Fatalf("after cancel: sub=%s tenant=%s, want canceled/readonly", sub.Status, gotTenant.Status)
	}

	// Tenant 2: checkout -> active -> portal unpaid -> readonly.
	u2, t2, err := store.CreateUserWithTenant(ctx, "stub2@example.com", "Stub2", 40, time.Now().UTC())
	if err != nil {
		t.Fatalf("CreateUserWithTenant 2: %v", err)
	}
	sessRec2 := httptest.NewRecorder()
	if _, _, err := sess.CreateSession(ctx, sessRec2, u2.ID, t2.ID); err != nil {
		t.Fatalf("CreateSession 2: %v", err)
	}
	cookie2 := sessRec2.Result().Cookies()[0]

	req = httptest.NewRequest(http.MethodPost, stubCheckoutPath, strings.NewReader("price="+stubPricePersonalMonthly))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", origin)
	req.AddCookie(cookie2)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("tenant2 checkout: %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodPost, stubPortalPath, strings.NewReader("action=unpaid"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", origin)
	req.AddCookie(cookie2)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("tenant2 portal unpaid: %d %s", rec.Code, rec.Body.String())
	}
	sub2, _ := store.GetSubscriptionByTenant(ctx, t2.ID)
	gotTenant2, _ := store.GetTenantByID(ctx, t2.ID)
	if sub2.Status != "unpaid" || gotTenant2.Status != "readonly" {
		t.Fatalf("after unpaid: sub=%s tenant=%s, want unpaid/readonly", sub2.Status, gotTenant2.Status)
	}
}

func TestEmbedStubCloudMemorySearch(t *testing.T) {
	ctx := context.Background()
	store := NewMemStore()
	srv, _, _, tm, workers := newStagingStubStack(t, store, filepath.Join(t.TempDir(), "outbox"), "stub")

	if got := tm.EmbeddingsConfig().CosineThreshold; got != embed.StubCosineThreshold {
		t.Fatalf("CosineThreshold = %v, want %v", got, embed.StubCosineThreshold)
	}

	u, tenant, err := store.CreateUserWithTenant(ctx, "embedstub@example.com", "EmbedStub", 40, time.Now().UTC())
	if err != nil {
		t.Fatalf("CreateUserWithTenant: %v", err)
	}
	if err := tm.EnsureTenant(ctx, tenant.ID); err != nil {
		t.Fatalf("EnsureTenant: %v", err)
	}
	token, err := srv.oauth.MintAccessToken(u.ID, tenant.ID, "mcp:read mcp:write", "https://staging.memtwig.com/mcp")
	if err != nil {
		t.Fatalf("MintAccessToken: %v", err)
	}

	// Write a note through cloud MCP.
	writeReq := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"memory_write","arguments":{"vault":"personal","path":"notes/kubernetes.md","content":"# Kubernetes Cluster\n\nCluster deployment and rollout notes for staging infrastructure."}}}`
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(writeReq))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"isError":true`) {
		t.Fatalf("memory_write: %d %s", rec.Code, rec.Body.String())
	}

	// Run the embed job synchronously via WorkerPool so vectors are stored with stub embedder.
	if err := workers.runEmbedJob(ctx, Job{TenantID: tenant.ID}); err != nil {
		t.Fatalf("runEmbedJob: %v", err)
	}

	// Search via cloud MCP with a related query using word variations (trigram overlap, no exact FTS match required).
	searchReq := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"memory_search","arguments":{"query":"kubernet deploym"}}}`
	req = httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(searchReq))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("memory_search: %d %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "notes/kubernetes.md") {
		t.Fatalf("expected stub vector search to find notes/kubernetes.md, got: %s", body)
	}
	if strings.Contains(body, "semantic search unavailable") {
		t.Fatalf("unexpected fallback warning with stub embedder: %s", body)
	}
}

// Live Postgres 16 full E2E staging stub flow (runs when MEMTWIG_TEST_POSTGRES_URL is set).
func TestStagingStubsE2E_PostgresLive(t *testing.T) {
	dbURL := strings.TrimSpace(os.Getenv("MEMTWIG_TEST_POSTGRES_URL"))
	if dbURL == "" {
		t.Skip("set MEMTWIG_TEST_POSTGRES_URL to run live Postgres E2E staging stub test")
	}

	ctx := context.Background()
	pgStore, err := NewPGStore(ctx, dbURL)
	if err != nil {
		t.Fatalf("NewPGStore: %v", err)
	}
	t.Cleanup(pgStore.Close)
	if err := pgStore.RunMigrations(ctx); err != nil {
		t.Fatalf("RunMigrations: %v", err)
	}

	origin := "https://staging.memtwig.com"
	if err := ValidateStubHosts(StubFlags{StubMailer: "outbox", BillingStub: true, EmbedProvider: "stub"}, origin, origin, []string{origin}); err != nil {
		t.Fatalf("ValidateStubHosts staging failed: %v", err)
	}

	outboxDir := filepath.Join(t.TempDir(), "outbox")
	srv, _, _, _, workers := newStagingStubStack(t, pgStore, outboxDir, "stub")

	// 1. /healthz and /readyz
	for _, path := range []string{"/healthz", "/readyz"} {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: got %d (%s), want 200", path, rec.Code, rec.Body.String())
		}
	}

	// 2. Request magic link -> read token from outbox file -> verify login -> session cookie.
	email := fmt.Sprintf("e2e-%d@example.com", time.Now().UnixNano())
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/magic-link/request",
		strings.NewReader(fmt.Sprintf(`{"email":%q,"display_name":"Staging E2E"}`, email)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", origin)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("magic-link request: %d %s", rec.Code, rec.Body.String())
	}

	entries, err := os.ReadDir(outboxDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 outbox mail, got %d (err=%v)", len(entries), err)
	}
	rawMail, err := os.ReadFile(filepath.Join(outboxDir, entries[0].Name()))
	if err != nil {
		t.Fatalf("read outbox mail: %v", err)
	}
	reLink := regexp.MustCompile(`(?m)^Link:\s*(\S+)$`)
	m := reLink.FindStringSubmatch(string(rawMail))
	if len(m) != 2 {
		t.Fatalf("no Link line in outbox mail:\n%s", string(rawMail))
	}
	parsedLink, err := url.Parse(m[1])
	if err != nil {
		t.Fatalf("parse magic link %q: %v", m[1], err)
	}
	magicToken := parsedLink.Query().Get("token")
	if magicToken == "" {
		t.Fatalf("missing token in magic link %q", m[1])
	}

	req = httptest.NewRequest(http.MethodPost, "/api/v1/auth/magic-link/verify",
		strings.NewReader(fmt.Sprintf(`{"token":%q}`, magicToken)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", origin)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("magic-link verify: %d %s", rec.Code, rec.Body.String())
	}
	var sessionCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if strings.Contains(c.Name, "session") {
			sessionCookie = c
			break
		}
	}
	if sessionCookie == nil {
		t.Fatalf("expected session cookie after magic-link verify")
	}

	// 3. OAuth DCR + /oauth/authorize (verify CSP form-action) + Approve + /oauth/token (PKCE).
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/oauth/register",
		strings.NewReader(`{"client_name":"Claude Staging","redirect_uris":["https://claude.ai/api/mcp/auth_callback"]}`)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("DCR: %d %s", rec.Code, rec.Body.String())
	}
	var dcr struct {
		ClientID string `json:"client_id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &dcr)

	codeVerifier := "staging-e2e-pkce-verifier-0123456789abcdef0123456789abcdef"
	sum := sha256.Sum256([]byte(codeVerifier))
	codeChallenge := base64.RawURLEncoding.EncodeToString(sum[:])

	authQ := url.Values{
		"response_type":         {"code"},
		"client_id":             {dcr.ClientID},
		"redirect_uri":          {"https://claude.ai/api/mcp/auth_callback"},
		"scope":                 {"mcp:read mcp:write"},
		"state":                 {"e2e-state"},
		"resource":              {origin + "/mcp"},
		"code_challenge":        {codeChallenge},
		"code_challenge_method": {"S256"},
	}
	req = httptest.NewRequest(http.MethodGet, "/oauth/authorize?"+authQ.Encode(), nil)
	req.AddCookie(sessionCookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /oauth/authorize: %d %s", rec.Code, rec.Body.String())
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "form-action 'self' https://claude.ai;") {
		t.Fatalf("unexpected consent CSP: %q", csp)
	}
	reCSRF := regexp.MustCompile(`name="csrf_token"\s+value="([^"]+)"`)
	csrfMatch := reCSRF.FindStringSubmatch(rec.Body.String())
	if len(csrfMatch) != 2 {
		t.Fatalf("missing csrf_token in consent page")
	}
	var csrfCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if strings.Contains(c.Name, "csrf") {
			csrfCookie = c
			break
		}
	}

	approveForm := url.Values{
		"response_type":         {"code"},
		"decision":              {"approve"},
		"csrf_token":            {csrfMatch[1]},
		"client_id":             {dcr.ClientID},
		"redirect_uri":          {"https://claude.ai/api/mcp/auth_callback"},
		"scope":                 {"mcp:read mcp:write"},
		"state":                 {"e2e-state"},
		"resource":              {origin + "/mcp"},
		"code_challenge":        {codeChallenge},
		"code_challenge_method": {"S256"},
	}
	req = httptest.NewRequest(http.MethodPost, "/oauth/authorize", strings.NewReader(approveForm.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", origin)
	req.AddCookie(sessionCookie)
	if csrfCookie != nil {
		req.AddCookie(csrfCookie)
	}
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("POST /oauth/authorize: %d %s", rec.Code, rec.Body.String())
	}
	redirURL, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse redirect: %v", err)
	}
	authCode := redirURL.Query().Get("code")
	if authCode == "" {
		t.Fatalf("missing code in redirect %q", rec.Header().Get("Location"))
	}

	tokenForm := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {authCode},
		"redirect_uri":  {"https://claude.ai/api/mcp/auth_callback"},
		"client_id":     {dcr.ClientID},
		"code_verifier": {codeVerifier},
		"resource":      {origin + "/mcp"},
	}
	req = httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(tokenForm.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /oauth/token: %d %s", rec.Code, rec.Body.String())
	}
	var tokResp struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &tokResp)
	if tokResp.AccessToken == "" {
		t.Fatalf("missing access_token in /oauth/token response")
	}

	// 4. Stub billing checkout -> active.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/billing/checkout", strings.NewReader(`{"plan":"personal"}`))
	req.Header.Set("Origin", origin)
	req.AddCookie(sessionCookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("billing checkout create: %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodPost, stubCheckoutPath, strings.NewReader("price="+stubPricePersonalMonthly))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", origin)
	req.AddCookie(sessionCookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("stub checkout POST: %d %s", rec.Code, rec.Body.String())
	}

	// 5. MCP memory_write + embed job + memory_search via stub embedder.
	writeBody := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"memory_write","arguments":{"vault":"personal","path":"notes/staging.md","content":"# Staging Runbook\n\nCloudflare tunnel and postgres backup checklist for memtwig staging."}}}`
	req = httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(writeBody))
	req.Header.Set("Authorization", "Bearer "+tokResp.AccessToken)
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"isError":true`) {
		t.Fatalf("MCP memory_write: %d %s", rec.Code, rec.Body.String())
	}

	u, err := pgStore.GetUserByEmail(ctx, email)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	tenant, err := pgStore.GetTenantByOwner(ctx, u.ID)
	if err != nil {
		t.Fatalf("GetTenantByOwner: %v", err)
	}
	if err := workers.runEmbedJob(ctx, Job{TenantID: tenant.ID}); err != nil {
		t.Fatalf("runEmbedJob: %v", err)
	}

	searchBody := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"memory_search","arguments":{"query":"cloudflar tunn postgr"}}}`
	req = httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(searchBody))
	req.Header.Set("Authorization", "Bearer "+tokResp.AccessToken)
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("MCP memory_search: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "notes/staging.md") {
		t.Fatalf("expected notes/staging.md in stub search results, got: %s", rec.Body.String())
	}

	// 6. Stub portal cancel -> tenant downgraded to readonly.
	req = httptest.NewRequest(http.MethodPost, stubPortalPath, strings.NewReader("action=cancel"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", origin)
	req.AddCookie(sessionCookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("stub portal cancel: %d %s", rec.Code, rec.Body.String())
	}
	afterTenant, err := pgStore.GetTenantByID(ctx, tenant.ID)
	if err != nil || afterTenant.Status != "readonly" {
		t.Fatalf("expected readonly tenant after portal cancel, got %+v (err=%v)", afterTenant, err)
	}
}
