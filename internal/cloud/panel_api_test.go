package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/memtwig/memtwig/internal/config"
)

func newPanelTestServer(t *testing.T, maxTenantBytes int64, embCfg config.EmbeddingsConfig, billingStub bool, activeStubs []string) (*CloudServer, *MemStore, *SessionManager, *TenantManager, *WorkerPool) {
	t.Helper()
	nowFn := func() time.Time { return time.Date(2026, 12, 2, 13, 30, 0, 0, time.UTC) }
	origin := "https://staging.memtwig.com"
	store := NewMemStore()
	rl := NewRateLimiter(nowFn)

	tm, err := NewTenantManager(TenantManagerConfig{
		DataRoot:   t.TempDir(),
		MaxOpen:    16,
		Embeddings: embCfg,
		Now:        nowFn,
	})
	if err != nil {
		t.Fatalf("NewTenantManager: %v", err)
	}
	t.Cleanup(func() { _ = tm.Close() })

	sess, err := NewSessionManager(SessionManagerConfig{
		Store:          store,
		Tenants:        tm,
		Mailer:         &testMailer{},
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
		Stub:            billingStub,
		Now:             nowFn,
	})
	if err != nil {
		t.Fatalf("NewBillingService: %v", err)
	}
	workers, err := NewWorkerPool(WorkerPoolConfig{
		Store:   store,
		Tenants: tm,
		Workers: 1,
		Now:     nowFn,
	})
	if err != nil {
		t.Fatalf("NewWorkerPool: %v", err)
	}
	srv, err := NewCloudServer(ServerConfig{
		Store:          store,
		Tenants:        tm,
		Sessions:       sess,
		OAuth:          oa,
		Billing:        bill,
		Workers:        workers,
		RateLimiter:    rl,
		MaxTenantBytes: maxTenantBytes,
		ActiveStubs:    activeStubs,
		Version:        "test-panel",
		Now:            nowFn,
	})
	if err != nil {
		t.Fatalf("NewCloudServer: %v", err)
	}
	return srv, store, sess, tm, workers
}

func TestPanelAuthMeEnriched(t *testing.T) {
	ctx := context.Background()
	stubs := []string{"MEMTWIG_CLOUD_STUB_MAILER", "MEMTWIG_CLOUD_BILLING_STUB", "MEMTWIG_CLOUD_EMBED_PROVIDER=stub"}
	srv, store, sess, _, _ := newPanelTestServer(t, 100*1024*1024, config.EmbeddingsConfig{Provider: "stub"}, true, stubs)

	u, tenant, err := store.CreateUserWithTenant(ctx, "me@example.com", "Me", 40, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	sessRec := httptest.NewRecorder()
	if _, _, err := sess.CreateSession(ctx, sessRec, u.ID, tenant.ID); err != nil {
		t.Fatal(err)
	}
	cookie := sessRec.Result().Cookies()[0]

	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/auth/me: %d %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		User          User   `json:"user"`
		Tenant        Tenant `json:"tenant"`
		PasskeysCount int    `json:"passkeys_count"`
		MCPURL        string `json:"mcp_url"`
		IsReadOnly    bool   `json:"is_read_only"`
		Subscription  struct {
			Plan             string     `json:"plan"`
			Status           string     `json:"status"`
			CurrentPeriodEnd *time.Time `json:"current_period_end"`
			HasCustomer      bool       `json:"has_customer"`
		} `json:"subscription"`
		Storage struct {
			UsedBytes int64 `json:"used_bytes"`
			MaxBytes  int64 `json:"max_bytes"`
		} `json:"storage"`
		BillingStub bool     `json:"billing_stub"`
		StubMode    bool     `json:"stub_mode"`
		ActiveStubs []string `json:"active_stubs"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal /api/v1/auth/me: %v", err)
	}
	if resp.User.Email != "me@example.com" || resp.Tenant.ID != tenant.ID || resp.PasskeysCount != 0 {
		t.Fatalf("backwards-compatible fields broken: %+v", resp)
	}
	if resp.MCPURL != "https://staging.memtwig.com/mcp" {
		t.Fatalf("mcp_url = %q", resp.MCPURL)
	}
	if resp.IsReadOnly {
		t.Fatalf("expected is_read_only=false on active trial")
	}
	if resp.Subscription.Plan != "trial" || resp.Subscription.HasCustomer {
		t.Fatalf("unexpected subscription before checkout: %+v", resp.Subscription)
	}
	if resp.Storage.MaxBytes != 100*1024*1024 {
		t.Fatalf("storage.max_bytes = %d", resp.Storage.MaxBytes)
	}
	if !resp.BillingStub || !resp.StubMode || len(resp.ActiveStubs) != 3 {
		t.Fatalf("unexpected stub metadata: billing_stub=%v stub_mode=%v active=%v", resp.BillingStub, resp.StubMode, resp.ActiveStubs)
	}
}

func TestPanelNotesCRUDAndSecurity(t *testing.T) {
	ctx := context.Background()
	origin := "https://staging.memtwig.com"
	srv, store, sess, _, _ := newPanelTestServer(t, 10*1024*1024, config.EmbeddingsConfig{Provider: "none"}, true, nil)

	uA, tA, err := store.CreateUserWithTenant(ctx, "a@example.com", "A", 40, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	uB, tB, err := store.CreateUserWithTenant(ctx, "b@example.com", "B", 40, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	recA := httptest.NewRecorder()
	if _, _, err := sess.CreateSession(ctx, recA, uA.ID, tA.ID); err != nil {
		t.Fatal(err)
	}
	cookieA := recA.Result().Cookies()[0]

	recB := httptest.NewRecorder()
	if _, _, err := sess.CreateSession(ctx, recB, uB.ID, tB.ID); err != nil {
		t.Fatal(err)
	}
	cookieB := recB.Result().Cookies()[0]

	// 1. CSRF CheckOrigin blocks PUT/DELETE with bad Origin.
	req := httptest.NewRequest(http.MethodPut, "/api/v1/note", strings.NewReader(`{"path":"notes/hello.md","content":"# Hello\n\nBody."}`))
	req.Header.Set("Origin", "https://evil.example")
	req.AddCookie(cookieA)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("PUT bad Origin: got %d, want 403", rec.Code)
	}

	// 2. Path traversal and reserved files rejected on GET/PUT/DELETE.
	badPaths := []string{"../evil.md", "a/../../evil.md", ".git/config", ".git/HEAD.md", "index.db", "notes/file.txt", "a\\b.md", ""}
	for _, bp := range badPaths {
		req = httptest.NewRequest(http.MethodGet, "/api/v1/note?path="+url.QueryEscape(bp), nil)
		req.AddCookie(cookieA)
		rec = httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("GET bad path %q: got %d, want 400", bp, rec.Code)
		}

		body, _ := json.Marshal(map[string]string{"path": bp, "content": "x"})
		req = httptest.NewRequest(http.MethodPut, "/api/v1/note", strings.NewReader(string(body)))
		req.Header.Set("Origin", origin)
		req.AddCookie(cookieA)
		rec = httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("PUT bad path %q: got %d, want 400", bp, rec.Code)
		}

		req = httptest.NewRequest(http.MethodDelete, "/api/v1/note?path="+url.QueryEscape(bp), nil)
		req.Header.Set("Origin", origin)
		req.AddCookie(cookieA)
		rec = httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("DELETE bad path %q: got %d, want 400", bp, rec.Code)
		}
	}

	// 3. Valid PUT creates note.
	noteContent := "# Alpha Note\nAggiornato: 2026-12-02\nstato: attivo\n\nSecret alpha content for tenant A."
	putPayload, _ := json.Marshal(map[string]string{"path": "projects/alpha.md", "content": noteContent})
	req = httptest.NewRequest(http.MethodPut, "/api/v1/note", strings.NewReader(string(putPayload)))
	req.Header.Set("Origin", origin)
	req.AddCookie(cookieA)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT valid note: %d %s", rec.Code, rec.Body.String())
	}

	// 4. GET /api/v1/notes lists it for Tenant A.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/notes", nil)
	req.AddCookie(cookieA)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/notes: %d %s", rec.Code, rec.Body.String())
	}
	var listResp struct {
		Notes []cloudNoteSummary `json:"notes"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &listResp)
	if len(listResp.Notes) != 1 || listResp.Notes[0].Path != "projects/alpha.md" || listResp.Notes[0].Folder != "projects" || !strings.Contains(listResp.Notes[0].Excerpt, "Secret alpha") {
		t.Fatalf("unexpected notes list: %+v", listResp.Notes)
	}

	// 5. Cross-tenant isolation: Tenant B cannot list, read, or search Tenant A's note.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/notes", nil)
	req.AddCookie(cookieB)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if strings.Contains(rec.Body.String(), "alpha.md") {
		t.Fatalf("cross-tenant leak in /api/v1/notes: %s", rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/note?path=projects/alpha.md", nil)
	req.AddCookie(cookieB)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant GET /api/v1/note: got %d, want 404", rec.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/search?q=alpha", nil)
	req.AddCookie(cookieB)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if strings.Contains(rec.Body.String(), "alpha.md") {
		t.Fatalf("cross-tenant leak in /api/v1/search: %s", rec.Body.String())
	}

	// 6. Read-only enforcement: downgrade Tenant A to readonly, verify PUT/DELETE blocked (403) while GET works (200).
	if err := store.UpdateTenantPlanStatus(ctx, tA.ID, "readonly", "readonly", nil, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodPut, "/api/v1/note", strings.NewReader(string(putPayload)))
	req.Header.Set("Origin", origin)
	req.AddCookie(cookieA)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("PUT on readonly tenant: got %d, want 403", rec.Code)
	}
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/note?path=projects/alpha.md", nil)
	req.Header.Set("Origin", origin)
	req.AddCookie(cookieA)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("DELETE on readonly tenant: got %d, want 403", rec.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/note?path=projects/alpha.md", nil)
	req.AddCookie(cookieA)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET on readonly tenant: got %d, want 200", rec.Code)
	}

	// Restore active status and DELETE the note.
	if err := store.UpdateTenantPlanStatus(ctx, tA.ID, "personal", "active", nil, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/note?path=projects/alpha.md", nil)
	req.Header.Set("Origin", "https://evil.example")
	req.AddCookie(cookieA)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("DELETE bad Origin: got %d, want 403", rec.Code)
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/v1/note?path=projects/alpha.md", nil)
	req.Header.Set("Origin", origin)
	req.AddCookie(cookieA)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE valid note: %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/note?path=projects/alpha.md", nil)
	req.AddCookie(cookieA)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET deleted note: got %d, want 404", rec.Code)
	}
}

func TestPanelNoteQuotaEnforced(t *testing.T) {
	ctx := context.Background()
	origin := "https://staging.memtwig.com"
	// Tiny quota (1 KB) so any medium write triggers compactTenantGit and then 413 quota_exceeded.
	srv, store, sess, _, _ := newPanelTestServer(t, 1024, config.EmbeddingsConfig{Provider: "none"}, true, nil)

	u, tenant, err := store.CreateUserWithTenant(ctx, "quota@example.com", "Q", 40, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	sessRec := httptest.NewRecorder()
	if _, _, err := sess.CreateSession(ctx, sessRec, u.ID, tenant.ID); err != nil {
		t.Fatal(err)
	}
	cookie := sessRec.Result().Cookies()[0]

	bigBody, _ := json.Marshal(map[string]string{
		"path":    "notes/big.md",
		"content": "# Big\n\n" + strings.Repeat("a", 4096),
	})
	req := httptest.NewRequest(http.MethodPut, "/api/v1/note", strings.NewReader(string(bigBody)))
	req.Header.Set("Origin", origin)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("PUT over quota: got %d (%s), want 413", rec.Code, rec.Body.String())
	}
}

func TestPanelSearchPreLockAndFallback(t *testing.T) {
	ctx := context.Background()
	origin := "https://staging.memtwig.com"

	// Slow failing embed server: verifies tenant lock is NOT held while embedding runs (Vera V3)
	// and raw provider URL never leaks in warning.
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	fakeEmbedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		http.Error(w, "upstream exploded with secret account_id=acct_999", http.StatusBadGateway)
	}))
	defer fakeEmbedSrv.Close()

	embCfg := config.EmbeddingsConfig{
		Provider:  "ollama",
		Endpoint:  fakeEmbedSrv.URL,
		Model:     "bge-m3",
		TimeoutMS: 2000,
	}
	srv, store, sess, tm, _ := newPanelTestServer(t, 10*1024*1024, embCfg, true, nil)

	u, tenant, err := store.CreateUserWithTenant(ctx, "search@example.com", "S", 40, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	sessRec := httptest.NewRecorder()
	if _, _, err := sess.CreateSession(ctx, sessRec, u.ID, tenant.ID); err != nil {
		t.Fatal(err)
	}
	cookie := sessRec.Result().Cookies()[0]

	putBody, _ := json.Marshal(map[string]string{"path": "notes/v3.md", "content": "# Search Test\n\nPre-lock embedding check."})
	req := httptest.NewRequest(http.MethodPut, "/api/v1/note", strings.NewReader(string(putBody)))
	req.Header.Set("Origin", origin)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT note: %d %s", rec.Code, rec.Body.String())
	}

	searchDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		sReq := httptest.NewRequest(http.MethodGet, "/api/v1/search?q=embedding", nil)
		sReq.AddCookie(cookie)
		sRec := httptest.NewRecorder()
		srv.ServeHTTP(sRec, sReq)
		searchDone <- sRec
	}()

	// Wait until embedding HTTP call is in-flight, then acquire the tenant lock immediately.
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("embed server was never called")
	}

	lockDone := make(chan error, 1)
	go func() {
		lockDone <- tm.WithTenant(ctx, tenant.ID, TenantOptions{ReadOnly: true}, func(_ *TenantContext) error { return nil })
	}()
	select {
	case err := <-lockDone:
		if err != nil {
			t.Fatalf("WithTenant failed while embed in-flight: %v", err)
		}
	case <-time.After(500 * time.Millisecond):
		close(release)
		t.Fatal("tenant lock was held while query embedding was in-flight (Vera V3 violation)")
	}

	close(release)
	sRec := <-searchDone
	if sRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/search fallback: %d %s", sRec.Code, sRec.Body.String())
	}
	body := sRec.Body.String()
	if !strings.Contains(body, "notes/v3.md") {
		t.Fatalf("expected BM25 fallback to find notes/v3.md, got %s", body)
	}
	if !strings.Contains(body, "semantic search unavailable, falling back to keyword search") {
		t.Fatalf("expected generic fallback warning, got %s", body)
	}
	if strings.Contains(body, fakeEmbedSrv.URL) || strings.Contains(body, "acct_999") {
		t.Fatalf("raw provider error leaked in search warning: %s", body)
	}
}

func TestPanelGraphAndCuratorRun(t *testing.T) {
	ctx := context.Background()
	origin := "https://staging.memtwig.com"
	srv, store, sess, _, _ := newPanelTestServer(t, 10*1024*1024, config.EmbeddingsConfig{Provider: "stub"}, true, nil)

	u, tenant, err := store.CreateUserWithTenant(ctx, "graph@example.com", "G", 40, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	sessRec := httptest.NewRecorder()
	if _, _, err := sess.CreateSession(ctx, sessRec, u.ID, tenant.ID); err != nil {
		t.Fatal(err)
	}
	cookie := sessRec.Result().Cookies()[0]

	notes := map[string]string{
		"home.md":      "# Home\n\nSee [[roadmap]] and [arch](docs/arch.md).",
		"roadmap.md":   "# Roadmap\n\nDecision -> docs/arch.md",
		"docs/arch.md": "# Architecture\n\nCore notes.",
	}
	for p, c := range notes {
		b, _ := json.Marshal(map[string]string{"path": p, "content": c})
		req := httptest.NewRequest(http.MethodPut, "/api/v1/note", strings.NewReader(string(b)))
		req.Header.Set("Origin", origin)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("PUT %s: %d %s", p, rec.Code, rec.Body.String())
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/graph", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/graph: %d %s", rec.Code, rec.Body.String())
	}
	var graphResp struct {
		Nodes []cloudGraphNode `json:"nodes"`
		Edges []cloudGraphEdge `json:"edges"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &graphResp); err != nil {
		t.Fatalf("unmarshal graph: %v", err)
	}
	if len(graphResp.Nodes) != 3 {
		t.Fatalf("expected 3 graph nodes, got %d: %+v", len(graphResp.Nodes), graphResp.Nodes)
	}
	if len(graphResp.Edges) < 3 {
		t.Fatalf("expected >=3 graph edges (wikilink, mdlink, decision), got %d: %+v", len(graphResp.Edges), graphResp.Edges)
	}

	// POST /api/v1/curator/run: bad origin -> 403; valid -> 202; immediate second -> 429 rate_limited.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/curator/run", nil)
	req.Header.Set("Origin", "https://evil.example")
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("curator/run bad Origin: got %d, want 403", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/v1/curator/run", nil)
	req.Header.Set("Origin", origin)
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("curator/run first call: got %d (%s), want 202", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/v1/curator/run", nil)
	req.Header.Set("Origin", origin)
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("curator/run second call within 1m: got %d (%s), want 429", rec.Code, rec.Body.String())
	}
}

func TestPanelWebUISPAFallbackAndSecurity(t *testing.T) {
	srv, _, _, _, _ := newPanelTestServer(t, 10*1024*1024, config.EmbeddingsConfig{Provider: "stub"}, true, nil)

	// 1. SPA routes serve index.html with strict security headers.
	for _, p := range []string{"/", "/notes", "/graph", "/curator", "/account"} {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: got %d, want 200", p, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
			t.Fatalf("GET %s Content-Type = %q", p, ct)
		}
		if csp := rec.Header().Get("Content-Security-Policy"); csp != spaCSP {
			t.Fatalf("GET %s CSP = %q, want %q", p, csp, spaCSP)
		}
		if rec.Header().Get("X-Frame-Options") != "DENY" ||
			rec.Header().Get("X-Content-Type-Options") != "nosniff" ||
			rec.Header().Get("Referrer-Policy") != "same-origin" ||
			rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("GET %s missing security headers: %v", p, rec.Header())
		}
	}

	// HEAD on SPA route -> 200 with empty body.
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "/notes", nil))
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Fatalf("HEAD /notes: code=%d bodyLen=%d", rec.Code, rec.Body.Len())
	}

	// 2. Unknown /api/* returns 404 JSON, never HTML.
	for _, m := range []string{http.MethodGet, http.MethodPost} {
		rec = httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(m, "/api/v1/nope", nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s /api/v1/nope: got %d, want 404", m, rec.Code)
		}
		if !strings.Contains(rec.Header().Get("Content-Type"), "application/json") {
			t.Fatalf("%s /api/v1/nope Content-Type = %q, want application/json", m, rec.Header().Get("Content-Type"))
		}
	}

	// 3. Missing asset under /assets/ returns 404, not index.html.
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/missing.js", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET /assets/missing.js: got %d, want 404", rec.Code)
	}

	// 4. POST to SPA route -> 405 JSON.
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/notes", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /notes: got %d, want 405", rec.Code)
	}

	// 5. /login server-side page remains intact (no regression for OAuth ?next=...).
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/login?next=%2Foauth%2Fauthorize%3Fclient_id%3Dx", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "/api/v1/auth/magic-link/request") {
		t.Fatalf("GET /login regression: code=%d", rec.Code)
	}
}

func TestPanelWebUIFavicons(t *testing.T) {
	srv, _, _, _, _ := newPanelTestServer(t, 10*1024*1024, config.EmbeddingsConfig{Provider: "stub"}, true, nil)

	cases := []struct {
		path      string
		wantTypes []string
	}{
		{"/favicon-48x48.png", []string{"image/png"}},
		{"/favicon-192x192.png", []string{"image/png"}},
		{"/favicon.ico", []string{"image/x-icon", "image/vnd.microsoft.icon"}},
	}

	for _, tc := range cases {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: got %d, want 200", tc.path, rec.Code)
		}
		ct := rec.Header().Get("Content-Type")
		matched := false
		for _, want := range tc.wantTypes {
			if strings.Contains(ct, want) {
				matched = true
				break
			}
		}
		if !matched || strings.Contains(ct, "text/html") {
			t.Fatalf("GET %s Content-Type = %q, want one of %v", tc.path, ct, tc.wantTypes)
		}

		if tc.path == "/favicon-48x48.png" {
			img, err := png.Decode(bytes.NewReader(rec.Body.Bytes()))
			if err != nil {
				t.Fatalf("decode %s as PNG: %v", tc.path, err)
			}
			b := img.Bounds()
			if b.Dx() != 48 || b.Dy() != 48 {
				t.Fatalf("%s bounds = %dx%d, want 48x48", tc.path, b.Dx(), b.Dy())
			}
			_, _, _, a := img.At(0, 0).RGBA()
			if a != 0 {
				t.Fatalf("%s corner (0,0) alpha = %d, want 0 (transparent)", tc.path, a)
			}
		}
	}
}
