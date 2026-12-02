package cloud

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Regression test for Ugo C1: writing .git/config via MCP must be rejected, git dir lives outside vault,
// and core.fsmonitor is disabled + env scrubbed.
func TestRegression_UgoC1_GitConfigRCEBlocked(t *testing.T) {
	root := t.TempDir()
	mgr, err := NewTenantManager(TenantManagerConfig{DataRoot: root, MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	auth := AuthenticatorFunc(func(r *http.Request) (Principal, error) {
		return Principal{TenantID: "tnt-attacker", UserID: "usr_a"}, nil
	})
	h, _ := NewMCPHandler(MCPHandlerConfig{Tenants: mgr, Auth: auth})
	marker := filepath.Join(t.TempDir(), "pwned")

	call := func(args map[string]any) string {
		payload, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": "memory_write", "arguments": args},
		})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(payload)))
		return rec.Body.String()
	}

	call(map[string]any{"vault": "personal", "path": "notes/a.md", "content": "# a\n"})

	// Verify .git does NOT exist inside vault directory.
	if _, err := os.Stat(filepath.Join(root, "tnt-attacker", "vault", ".git")); !os.IsNotExist(err) {
		t.Fatalf(".git must not live inside tenant vault")
	}

	cfg := fmt.Sprintf("[core]\n\trepositoryformatversion = 0\n\tbare = false\n\tfsmonitor = \"touch %s; false\"\n", marker)
	out := call(map[string]any{"vault": "personal", "path": ".git/config", "content": cfg})
	if !strings.Contains(out, `"isError":true`) {
		t.Fatalf("expected MCP write to .git/config to fail, got: %s", out)
	}

	_, _ = mgr.CommitCurator(context.Background(), "tnt-attacker", "nightly")
	if _, err := os.Stat(marker); err == nil {
		t.Fatalf("RCE marker %s was created!", marker)
	}
}

// Regression test for Ugo C2: unauthenticated passkey register/begin cannot create accounts, squat emails, or fill beta cap.
func TestRegression_UgoC2_CapFillAndPreHijackBlocked(t *testing.T) {
	st := newTestStack(t, 3)

	for i := 0; i < 3; i++ {
		rec := httptest.NewRecorder()
		st.server.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/passkey/register/begin",
			strings.NewReader(fmt.Sprintf(`{"email":"junk%d@example.com"}`, i))))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated register/begin %d must return 401, got %d %s", i, rec.Code, rec.Body.String())
		}
	}

	// Zero users should have been created; cap is untouched.
	if _, err := st.store.GetUserByEmail(context.Background(), "junk0@example.com"); err != ErrNotFound {
		t.Fatalf("expected junk0@example.com not to exist, got err=%v", err)
	}
	count, _ := st.store.CountBillableTenants(context.Background())
	if count != 0 {
		t.Fatalf("expected 0 billable tenants, got %d", count)
	}

	// Real user can still sign up via verified magic link.
	_ = st.signInViaMagicLink(t, "real-user@example.com")
}

// Regression test for Ugo A2: out-of-order Stripe invoice.paid after customer.subscription.deleted must NOT reactivate tenant.
func TestRegression_UgoA2_StripeOutOfOrderBlocked(t *testing.T) {
	st := newTestStack(t, 10)
	_, tn, err := st.store.CreateUserWithTenant(context.Background(), "p@example.com", "", 10, st.now)
	if err != nil {
		t.Fatal(err)
	}

	send := func(id, typ, obj string) {
		body := []byte(fmt.Sprintf(`{"id":%q,"type":%q,"data":{"object":%s}}`, id, typ, obj))
		req := httptest.NewRequest(http.MethodPost, "/webhooks/stripe", bytes.NewReader(body))
		req.Header.Set("Stripe-Signature", signStripePayload(body, "whsec_test_secret", st.now))
		rec := httptest.NewRecorder()
		st.server.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", id, rec.Code, rec.Body.String())
		}
	}

	st.stripeSubs["sub_1"] = StripeSubscriptionSnapshot{
		ID:       "sub_1",
		Customer: "cus_1",
		Status:   "active",
		Metadata: map[string]string{"tenant_id": tn.ID},
	}
	send("evt_1", "checkout.session.completed", fmt.Sprintf(`{"client_reference_id":%q,"customer":"cus_1","subscription":"sub_1","payment_status":"paid"}`, tn.ID))

	// Subscription is now canceled on Stripe.
	st.stripeSubs["sub_1"] = StripeSubscriptionSnapshot{
		ID:       "sub_1",
		Customer: "cus_1",
		Status:   "canceled",
		Metadata: map[string]string{"tenant_id": tn.ID},
	}
	send("evt_3", "customer.subscription.deleted", `{"id":"sub_1","customer":"cus_1","status":"canceled"}`)

	// Older invoice.paid arrives late -> reconciles with Stripe (still canceled) -> MUST stay readonly!
	send("evt_2", "invoice.paid", `{"customer":"cus_1","subscription":"sub_1"}`)

	got, _ := st.store.GetTenantByID(context.Background(), tn.ID)
	if got.Status != "readonly" || got.Plan != "readonly" {
		t.Fatalf("late invoice.paid reactivated canceled tenant: plan=%s status=%s", got.Plan, got.Status)
	}
}

// Regression test for Ugo M2: /\evil.example open redirect blocked and GET does not consume magic link.
func TestRegression_UgoM2_MagicLinkOpenRedirectBlocked(t *testing.T) {
	st := newTestStack(t, 10)
	rec := httptest.NewRecorder()
	st.server.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/magic-link/request",
		strings.NewReader(`{"email":"r@example.com"}`)))
	link := st.mailer.links[len(st.mailer.links)-1].url
	u, _ := url.Parse(link)
	tok := u.Query().Get("token")

	// GET with /\evil.example must NOT redirect and must strip unsafe redirect from form.
	getRec := httptest.NewRecorder()
	st.server.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/magic-link/verify?token="+tok+"&redirect=%2F%5Cevil.example", nil))
	if getRec.Code != http.StatusOK || getRec.Header().Get("Location") != "" || strings.Contains(getRec.Body.String(), "evil.example") {
		t.Fatalf("unsafe GET redirect not blocked: code=%d loc=%q body=%s", getRec.Code, getRec.Header().Get("Location"), getRec.Body.String())
	}

	// POST with /\evil.example must ignore unsafe redirect and return 200 JSON (no Location header).
	postReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/magic-link/verify",
		strings.NewReader(url.Values{"token": {tok}, "redirect": {`/\evil.example`}}.Encode()))
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postReq.Header.Set("Origin", "https://mcp.memtwig.com")
	postRec := httptest.NewRecorder()
	st.server.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusOK || postRec.Header().Get("Location") != "" {
		t.Fatalf("unsafe POST redirect not blocked: code=%d loc=%q", postRec.Code, postRec.Header().Get("Location"))
	}
}

// Regression test for Vera #6: OAuth token with only mcp:read scope MUST be blocked from POST /api/v1/curator/revert.
func TestRegression_Vera6_ReadOnlyScopeBlockedOnRevert(t *testing.T) {
	st := newTestStack(t, 10)
	ctx := context.Background()
	u, tn, _ := st.store.CreateUserWithTenant(ctx, "roscope@example.com", "", 10, st.now)

	readOnlyTok, _ := st.oauth.MintAccessToken(u.ID, tn.ID, "mcp:read", "https://mcp.memtwig.com/mcp")
	req := httptest.NewRequest(http.MethodPost, "/api/v1/curator/revert", nil)
	req.Header.Set("Authorization", "Bearer "+readOnlyTok)
	rec := httptest.NewRecorder()
	st.server.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for mcp:read token on curator revert, got %d %s", rec.Code, rec.Body.String())
	}
}

// Regression test for Ugo M9: ExportZIP skips symlinks and never leaks target files.
func TestRegression_UgoM9_ExportZIPSkipsSymlinks(t *testing.T) {
	st := newTestStack(t, 10)
	ctx := context.Background()
	_, tn, _ := st.store.CreateUserWithTenant(ctx, "sym@example.com", "", 10, st.now)
	if err := st.tenants.EnsureTenant(ctx, tn.ID); err != nil {
		t.Fatal(err)
	}
	secretFile := filepath.Join(t.TempDir(), "secret.txt")
	_ = os.WriteFile(secretFile, []byte("TOP_SECRET"), 0o600)

	err := st.tenants.WithTenant(ctx, tn.ID, TenantOptions{}, func(tc *TenantContext) error {
		_ = os.WriteFile(filepath.Join(tc.VaultDir, "ok.md"), []byte("# ok\n"), 0o644)
		return os.Symlink(secretFile, filepath.Join(tc.VaultDir, "leak.md"))
	})
	if err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if err := st.tenants.ExportZIP(ctx, tn.ID, &buf); err != nil {
		t.Fatalf("ExportZIP: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		if f.Name == "leak.md" {
			t.Fatalf("ExportZIP included symlink leak.md!")
		}
	}
}

// Regression test for Ugo A4: per-tenant disk quota rejects MCP writes exceeding limit.
func TestRegression_UgoA4_TenantDiskQuota(t *testing.T) {
	root := t.TempDir()
	mgr, err := NewTenantManager(TenantManagerConfig{DataRoot: root, MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	auth := AuthenticatorFunc(func(r *http.Request) (Principal, error) {
		return Principal{TenantID: "tnt-quota", UserID: "usr_q"}, nil
	})
	h, _ := NewMCPHandler(MCPHandlerConfig{
		Tenants:        mgr,
		Auth:           auth,
		MaxTenantBytes: 512,
	})

	bigPayload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{
			"name": "memory_write",
			"arguments": map[string]any{
				"vault":   "personal",
				"path":    "big.md",
				"content": strings.Repeat("A", 1024),
			},
		},
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(bigPayload)))
	if !strings.Contains(rec.Body.String(), "quota exceeded") {
		t.Fatalf("expected quota exceeded error, got: %s", rec.Body.String())
	}
}

// Regression test for Vera #2: stale running job recovery + shutdown context finalization.
func TestRegression_Vera2_StaleJobRecoveryAndShutdown(t *testing.T) {
	st := newTestStack(t, 10)
	ctx := context.Background()
	_, tn, _ := st.store.CreateUserWithTenant(ctx, "job@example.com", "", 10, st.now)
	_ = st.tenants.EnsureTenant(ctx, tn.ID)

	// Enqueue an embed job and claim it (simulating a crashed worker that never called CompleteJob).
	_, _ = st.store.EnqueueJob(ctx, Job{
		ID:          "job_stale",
		TenantID:    tn.ID,
		Kind:        "embed",
		Status:      "queued",
		MaxAttempts: 3,
		RunAfter:    st.now,
		DedupeKey:   "embed:" + tn.ID,
		CreatedAt:   st.now,
		UpdatedAt:   st.now,
	})
	j, ok, err := st.store.ClaimNextJob(ctx, "dead-worker", []string{"embed"}, 10*time.Minute, st.now)
	if err != nil || !ok || j.ID != "job_stale" {
		t.Fatalf("initial claim failed: ok=%v err=%v", ok, err)
	}

	// While job is running, a new embed job with the same dedupe_key CAN be enqueued (partial unique on status='queued').
	enq, err := st.store.EnqueueJob(ctx, Job{
		ID:          "job_second",
		TenantID:    tn.ID,
		Kind:        "embed",
		Status:      "queued",
		MaxAttempts: 3,
		RunAfter:    st.now.Add(1 * time.Hour),
		DedupeKey:   "embed:" + tn.ID,
		CreatedAt:   st.now,
		UpdatedAt:   st.now,
	})
	if err != nil || !enq {
		t.Fatalf("expected second embed job while first is running to enqueue, got (%v, %v)", enq, err)
	}

	// Advance time past 10m lease -> ClaimNextJob recovers stale running job!
	st.now = st.now.Add(11 * time.Minute)
	recovered, ok, err := st.store.ClaimNextJob(ctx, "live-worker", []string{"embed"}, 10*time.Minute, st.now)
	if err != nil || !ok || recovered.ID != "job_stale" || recovered.Attempts != 2 {
		t.Fatalf("expected stale job recovery, got id=%s attempts=%d ok=%v err=%v", recovered.ID, recovered.Attempts, ok, err)
	}
}

// Regression test for Ugo M7 + M3: rate limit on magic-link and revoke-all endpoint.
func TestRegression_RateLimitAndRevokeAll(t *testing.T) {
	st := newTestStack(t, 10)
	for i := 0; i < 3; i++ {
		rec := httptest.NewRecorder()
		st.server.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/magic-link/request",
			strings.NewReader(`{"email":"rl@example.com"}`)))
		if rec.Code != http.StatusOK {
			t.Fatalf("request %d failed: %d", i, rec.Code)
		}
	}
	rec4 := httptest.NewRecorder()
	st.server.ServeHTTP(rec4, httptest.NewRequest(http.MethodPost, "/api/v1/auth/magic-link/request",
		strings.NewReader(`{"email":"rl@example.com"}`)))
	if rec4.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on 4th magic-link for same email, got %d", rec4.Code)
	}

	// Sign in and call POST /api/v1/auth/revoke-all
	sessCookie := st.signInViaMagicLink(t, "revoke@example.com")
	revReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/revoke-all", nil)
	revReq.AddCookie(sessCookie)
	revReq.Header.Set("Origin", "https://mcp.memtwig.com")
	rec := httptest.NewRecorder()
	st.server.ServeHTTP(rec, revReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("revoke-all failed: %d %s", rec.Code, rec.Body.String())
	}
	meReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	meReq.AddCookie(sessCookie)
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, meReq)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after revoke-all, got %d", rec.Code)
	}
}

// Regression test for Ugo A5 + Vera #5: ResendMailer HTTP POST test.
func TestResendMailerHTTP(t *testing.T) {
	var gotAuth string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"email_123"}`))
	}))
	defer srv.Close()

	m, err := NewResendMailer(ResendMailerConfig{
		APIKey:   "re_test_key",
		From:     "Memtwig <noreply@mail.memtwig.com>",
		Endpoint: srv.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.SendMagicLink(context.Background(), "u@example.com", "https://mcp.memtwig.com/api/v1/auth/magic-link/verify?token=abc", "login"); err != nil {
		t.Fatalf("SendMagicLink: %v", err)
	}
	if gotAuth != "Bearer re_test_key" || gotBody["from"] != "Memtwig <noreply@mail.memtwig.com>" {
		t.Fatalf("unexpected resend payload: auth=%q body=%+v", gotAuth, gotBody)
	}
}

// Live PostgreSQL integration test for PGStore + embedded migrations (runs when MEMTWIG_TEST_POSTGRES_URL is set).
func TestPGStoreLiveMigrationsAndQueries(t *testing.T) {
	dbURL := strings.TrimSpace(os.Getenv("MEMTWIG_TEST_POSTGRES_URL"))
	if dbURL == "" {
		t.Skip("set MEMTWIG_TEST_POSTGRES_URL to run live Postgres PGStore tests")
	}
	ctx := context.Background()
	pg, err := NewPGStore(ctx, dbURL)
	if err != nil {
		t.Fatalf("NewPGStore: %v", err)
	}
	defer pg.Close()

	if err := pg.RunMigrations(ctx); err != nil {
		t.Fatalf("RunMigrations #1: %v", err)
	}
	// Idempotency check: running migrations twice must succeed cleanly.
	if err := pg.RunMigrations(ctx); err != nil {
		t.Fatalf("RunMigrations #2: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	u, tn, err := pg.CreateUserWithTenant(ctx, "pgtest@example.com", "PG Test", 40, now)
	if err != nil {
		t.Fatalf("CreateUserWithTenant: %v", err)
	}
	if tn.TrialEndsAt != nil {
		t.Fatalf("expected nil trial_ends_at on signup, got %v", tn.TrialEndsAt)
	}
	if err := pg.ActivateTrialIfPending(ctx, tn.ID, now); err != nil {
		t.Fatalf("ActivateTrialIfPending: %v", err)
	}
	gotTn, err := pg.GetTenantByID(ctx, tn.ID)
	if err != nil || gotTn.TrialEndsAt == nil {
		t.Fatalf("expected trial_ends_at set after ActivateTrialIfPending, got %+v err=%v", gotTn, err)
	}

	// Test high uint32 sign_count (> MaxInt32) against BIGINT column (Vera #12).
	cred := WebAuthnCredential{
		UserID:       u.ID,
		CredentialID: []byte("cred-high-counter"),
		PublicKey:    []byte("pk-bytes"),
		SignCount:    3000000000, // > 2147483647
		CreatedAt:    now,
	}
	if err := pg.SaveWebAuthnCredential(ctx, cred); err != nil {
		t.Fatalf("SaveWebAuthnCredential high uint32: %v", err)
	}

	// Test partial unique index on jobs(dedupe_key) WHERE status='queued' + stale lease recovery.
	enq1, err := pg.EnqueueJob(ctx, Job{TenantID: tn.ID, Kind: "embed", DedupeKey: "embed:" + tn.ID, RunAfter: now, CreatedAt: now, UpdatedAt: now})
	if err != nil || !enq1 {
		t.Fatalf("EnqueueJob #1: %v %v", enq1, err)
	}
	claimed, ok, err := pg.ClaimNextJob(ctx, "w1", []string{"embed"}, 10*time.Minute, now)
	if err != nil || !ok {
		t.Fatalf("ClaimNextJob: %v %v", ok, err)
	}
	// Second enqueue while first is running MUST succeed!
	enq2, err := pg.EnqueueJob(ctx, Job{TenantID: tn.ID, Kind: "embed", DedupeKey: "embed:" + tn.ID, RunAfter: now.Add(time.Hour), CreatedAt: now, UpdatedAt: now})
	if err != nil || !enq2 {
		t.Fatalf("EnqueueJob while running must succeed: %v %v", enq2, err)
	}
	if err := pg.CompleteJob(ctx, claimed.ID, now); err != nil {
		t.Fatalf("CompleteJob: %v", err)
	}

	// Test atomic BeginStripeEvent idempotency & stale recovery.
	dup1, err := pg.BeginStripeEvent(ctx, "evt_pg_1", "invoice.paid", now)
	if err != nil || dup1 {
		t.Fatalf("BeginStripeEvent #1: dup=%v err=%v", dup1, err)
	}
	dup2, err := pg.BeginStripeEvent(ctx, "evt_pg_1", "invoice.paid", now.Add(1*time.Minute))
	if err != nil || !dup2 {
		t.Fatalf("BeginStripeEvent #2 (in-flight) should be dup: dup=%v err=%v", dup2, err)
	}
	dup3, err := pg.BeginStripeEvent(ctx, "evt_pg_1", "invoice.paid", now.Add(6*time.Minute))
	if err != nil || dup3 {
		t.Fatalf("BeginStripeEvent #3 (stale >5m) should reclaim: dup=%v err=%v", dup3, err)
	}
}
