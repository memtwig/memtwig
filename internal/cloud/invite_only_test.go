package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func newInviteOnlyStack(t *testing.T, allowedEmails, staticCodes []string, maxSignupsPerHour, maxSignupsPerNet int) (*CloudServer, *MemStore, *testMailer, *time.Time) {
	t.Helper()
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time { return now }
	store := NewMemStore()
	mailer := &testMailer{}
	rl := NewRateLimiter(nowFn)

	tm, err := NewTenantManager(TenantManagerConfig{
		DataRoot: t.TempDir(),
		MaxOpen:  8,
		Now:      nowFn,
	})
	if err != nil {
		t.Fatalf("NewTenantManager: %v", err)
	}
	t.Cleanup(func() { _ = tm.Close() })

	sess, err := NewSessionManager(SessionManagerConfig{
		Store:                   store,
		Tenants:                 tm,
		Mailer:                  mailer,
		RateLimiter:             rl,
		AppBaseURL:              "https://mcp.memtwig.com",
		AllowedOrigins:          []string{"https://mcp.memtwig.com"},
		SecureCookie:            true,
		MaxTenants:              40,
		SignupMode:              SignupModeInviteOnly,
		AllowedSignupEmails:     allowedEmails,
		StaticInviteCodes:       staticCodes,
		MaxSignupsPerHour:       maxSignupsPerHour,
		MaxSignupsPerNetPerHour: maxSignupsPerNet,
		Now:                     nowFn,
	})
	if err != nil {
		t.Fatalf("NewSessionManager: %v", err)
	}

	passkeys, err := NewPasskeyService(PasskeyConfig{
		Store:       store,
		Sessions:    sess,
		Tenants:     tm,
		RateLimiter: rl,
		RPID:        "memtwig.com",
		RPOrigins:   []string{"https://mcp.memtwig.com"},
		Now:         nowFn,
	})
	if err != nil {
		t.Fatalf("NewPasskeyService: %v", err)
	}

	key, err := ParseOrGenerateEd25519Key("")
	if err != nil {
		t.Fatalf("ParseOrGenerateEd25519Key: %v", err)
	}
	oauthSrv, err := NewOAuthServer(OAuthConfig{
		Store:        store,
		Sessions:     sess,
		RateLimiter:  rl,
		Issuer:       "https://mcp.memtwig.com",
		ResourceURL:  "https://mcp.memtwig.com/mcp",
		LoginURL:     "https://mcp.memtwig.com/login",
		SigningKey:   key,
		SecureCookie: true,
		Now:          nowFn,
	})
	if err != nil {
		t.Fatalf("NewOAuthServer: %v", err)
	}

	srv, err := NewCloudServer(ServerConfig{
		Store:       store,
		Tenants:     tm,
		Sessions:    sess,
		Passkeys:    passkeys,
		OAuth:       oauthSrv,
		RateLimiter: rl,
		Now:         nowFn,
	})
	if err != nil {
		t.Fatalf("NewCloudServer: %v", err)
	}
	return srv, store, mailer, &now
}

func postMagicLinkJSON(t *testing.T, srv http.Handler, payload map[string]string, remoteAddr string) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/magic-link/request", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if remoteAddr != "" {
		req.RemoteAddr = remoteAddr
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func verifyMagicLinkToken(t *testing.T, srv http.Handler, linkURL string) *httptest.ResponseRecorder {
	t.Helper()
	u, err := url.Parse(linkURL)
	if err != nil {
		t.Fatalf("parse magic link url: %v", err)
	}
	tok := u.Query().Get("token")
	if tok == "" {
		t.Fatalf("missing token in magic link url: %s", linkURL)
	}
	body, _ := json.Marshal(map[string]string{"token": tok})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/magic-link/verify", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://mcp.memtwig.com")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func TestNewSessionManagerRejectsInvalidSignupMode(t *testing.T) {
	_, err := NewSessionManager(SessionManagerConfig{
		Store:      NewMemStore(),
		SignupMode: "closed",
	})
	if err == nil {
		t.Fatalf("expected error for invalid SignupMode")
	}
}

func TestInviteOnlyRejectsUnknownEmailWithoutInviteAndPreservesRateLimit(t *testing.T) {
	// Set tight signup cap (1 per hour global & per net) to verify rejected requests do NOT consume it.
	srv, _, mailer, _ := newInviteOnlyStack(t, nil, []string{"BETA-VIP"}, 1, 1)

	rec := postMagicLinkJSON(t, srv, map[string]string{
		"email": "stranger@example.com",
	}, "198.51.100.10:12345")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal 403 body: %v", err)
	}
	if resp["error"] != "invite_required" {
		t.Fatalf("expected error=invite_required, got %q", resp["error"])
	}
	if resp["message"] != InviteRequiredMessage {
		t.Fatalf("unexpected message: %q", resp["message"])
	}
	if len(mailer.links) != 0 {
		t.Fatalf("expected no email sent, got %d", len(mailer.links))
	}

	// Bad invite code -> 403 invalid_invite, no email, does NOT consume signup cap.
	recBad := postMagicLinkJSON(t, srv, map[string]string{
		"email":       "stranger2@example.com",
		"invite_code": "WRONG-CODE",
	}, "198.51.100.10:12345")
	if recBad.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for bad invite, got %d: %s", recBad.Code, recBad.Body.String())
	}
	resp = nil
	_ = json.Unmarshal(recBad.Body.Bytes(), &resp)
	if resp["error"] != "invalid_invite" {
		t.Fatalf("expected error=invalid_invite, got %q", resp["error"])
	}
	if len(mailer.links) != 0 {
		t.Fatalf("expected no email sent after bad invite, got %d", len(mailer.links))
	}

	// Now a valid signup from the same IP must still succeed and actually send email (proving cap wasn't burned).
	recOK := postMagicLinkJSON(t, srv, map[string]string{
		"email":       "invited@example.com",
		"invite_code": "BETA-VIP",
	}, "198.51.100.10:12345")
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid static invite, got %d: %s", recOK.Code, recOK.Body.String())
	}
	if len(mailer.links) != 1 {
		t.Fatalf("expected 1 email sent (signup cap not burned by 403s), got %d", len(mailer.links))
	}
}

func TestInviteOnlyRejectsExpiredExhaustedAndWrongEmailDBInvites(t *testing.T) {
	srv, store, mailer, now := newInviteOnlyStack(t, nil, nil, 100, 100)
	ctx := context.Background()

	expiredAt := now.Add(-time.Minute)
	if err := store.CreateInvite(ctx, BetaInvite{
		Code:      "EXPIRED-1",
		MaxUses:   1,
		ExpiresAt: &expiredAt,
		CreatedAt: now.Add(-time.Hour),
	}); err != nil {
		t.Fatalf("CreateInvite expired: %v", err)
	}
	if err := store.CreateInvite(ctx, BetaInvite{
		Code:      "EXHAUSTED-1",
		MaxUses:   1,
		UsesCount: 1,
		CreatedAt: *now,
	}); err != nil {
		t.Fatalf("CreateInvite exhausted: %v", err)
	}
	if err := store.CreateInvite(ctx, BetaInvite{
		Code:      "SCOPED-1",
		Email:     "Alice@Example.com",
		MaxUses:   1,
		CreatedAt: *now,
	}); err != nil {
		t.Fatalf("CreateInvite scoped: %v", err)
	}

	cases := []struct {
		name  string
		email string
		code  string
	}{
		{"expired", "a@example.com", "EXPIRED-1"},
		{"exhausted", "b@example.com", "EXHAUSTED-1"},
		{"wrong_email", "bob@example.com", "SCOPED-1"},
	}
	for _, tc := range cases {
		rec := postMagicLinkJSON(t, srv, map[string]string{
			"email":       tc.email,
			"invite_code": tc.code,
		}, "203.0.113.5:1000")
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s: expected 403, got %d: %s", tc.name, rec.Code, rec.Body.String())
		}
		var resp map[string]string
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if resp["error"] != "invalid_invite" {
			t.Fatalf("%s: expected invalid_invite, got %q", tc.name, resp["error"])
		}
	}
	if len(mailer.links) != 0 {
		t.Fatalf("expected 0 emails sent, got %d", len(mailer.links))
	}

	// Matching email (case-insensitive) succeeds on SCOPED-1.
	rec := postMagicLinkJSON(t, srv, map[string]string{
		"email":       "alice@example.com",
		"invite_code": "SCOPED-1",
	}, "203.0.113.5:1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("scoped matching email expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(mailer.links) != 1 {
		t.Fatalf("expected 1 email sent, got %d", len(mailer.links))
	}
}

func TestInviteOnlyAllowsExistingUserWithoutInvite(t *testing.T) {
	srv, store, mailer, now := newInviteOnlyStack(t, nil, nil, 100, 100)
	ctx := context.Background()

	u, _, err := store.CreateUserWithTenant(ctx, "existing@example.com", "Existing", 40, *now)
	if err != nil {
		t.Fatalf("CreateUserWithTenant: %v", err)
	}

	rec := postMagicLinkJSON(t, srv, map[string]string{
		"email": "EXISTING@example.com",
	}, "198.51.100.20:5555")
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for existing user without invite, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(mailer.links) != 1 || mailer.links[0].purpose != "login" {
		t.Fatalf("expected 1 login link, got %+v", mailer.links)
	}

	vRec := verifyMagicLinkToken(t, srv, mailer.links[0].url)
	if vRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on verify for existing user, got %d: %s", vRec.Code, vRec.Body.String())
	}
	if len(vRec.Result().Cookies()) == 0 {
		t.Fatalf("expected session cookie set")
	}

	// Verify passkey registration begin works cleanly in invite_only mode for this existing user.
	regReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/passkey/register/begin", nil)
	regReq.Header.Set("Origin", "https://mcp.memtwig.com")
	for _, c := range vRec.Result().Cookies() {
		regReq.AddCookie(c)
	}
	regRec := httptest.NewRecorder()
	srv.ServeHTTP(regRec, regReq)
	if regRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on passkey register begin in invite_only mode, got %d: %s", regRec.Code, regRec.Body.String())
	}

	// Verify discoverable passkey login begin works cleanly in invite_only mode.
	pkLoginReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/passkey/login/begin", bytes.NewReader([]byte(`{}`)))
	pkLoginReq.Header.Set("Content-Type", "application/json")
	pkLoginRec := httptest.NewRecorder()
	srv.ServeHTTP(pkLoginRec, pkLoginReq)
	if pkLoginRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on discoverable passkey login begin, got %d: %s", pkLoginRec.Code, pkLoginRec.Body.String())
	}
	_ = u
}

func TestInviteOnlyAllowedEmailStaticCodeAndAtomicDBConsume(t *testing.T) {
	srv, store, mailer, now := newInviteOnlyStack(
		t,
		[]string{"Founder@Example.com"},
		[]string{"STATIC-BETA-2026"},
		100,
		100,
	)
	ctx := context.Background()

	// 1) Allowed email (case-insensitive) without invite code.
	rec := postMagicLinkJSON(t, srv, map[string]string{"email": "founder@example.com"}, "198.51.100.30:1111")
	if rec.Code != http.StatusOK {
		t.Fatalf("allowed email expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	vRec := verifyMagicLinkToken(t, srv, mailer.links[len(mailer.links)-1].url)
	if vRec.Code != http.StatusOK {
		t.Fatalf("allowed email verify expected 200, got %d: %s", vRec.Code, vRec.Body.String())
	}

	// 2) Static invite code is reusable across multiple users.
	for _, em := range []string{"static1@example.com", "static2@example.com"} {
		rec := postMagicLinkJSON(t, srv, map[string]string{
			"email":       em,
			"invite_code": "STATIC-BETA-2026",
		}, "198.51.100.31:1111")
		if rec.Code != http.StatusOK {
			t.Fatalf("static code for %s expected 200, got %d: %s", em, rec.Code, rec.Body.String())
		}
		vRec := verifyMagicLinkToken(t, srv, mailer.links[len(mailer.links)-1].url)
		if vRec.Code != http.StatusOK {
			t.Fatalf("static code verify for %s expected 200, got %d: %s", em, vRec.Code, vRec.Body.String())
		}
	}

	// 3) DB invite with max_uses=1: two different users request magic links before either verifies.
	// Request does NOT consume the invite; verify consumes it atomically so only the first succeeds.
	if err := store.CreateInvite(ctx, BetaInvite{
		Code:      "ONE-SHOT-42",
		MaxUses:   1,
		CreatedAt: *now,
	}); err != nil {
		t.Fatalf("CreateInvite: %v", err)
	}

	r1 := postMagicLinkJSON(t, srv, map[string]string{
		"email":       "race1@example.com",
		"invite_code": "ONE-SHOT-42",
	}, "198.51.100.32:1111")
	if r1.Code != http.StatusOK {
		t.Fatalf("race1 request expected 200, got %d: %s", r1.Code, r1.Body.String())
	}
	link1 := mailer.links[len(mailer.links)-1].url

	r2 := postMagicLinkJSON(t, srv, map[string]string{
		"email":       "race2@example.com",
		"invite_code": "ONE-SHOT-42",
	}, "198.51.100.33:1111")
	if r2.Code != http.StatusOK {
		t.Fatalf("race2 request expected 200 (not yet consumed on request), got %d: %s", r2.Code, r2.Body.String())
	}
	link2 := mailer.links[len(mailer.links)-1].url

	// First verify succeeds and consumes ONE-SHOT-42.
	v1 := verifyMagicLinkToken(t, srv, link1)
	if v1.Code != http.StatusOK {
		t.Fatalf("race1 verify expected 200, got %d: %s", v1.Code, v1.Body.String())
	}

	// Second verify fails with 403 invalid_invite and does NOT create race2@example.com.
	v2 := verifyMagicLinkToken(t, srv, link2)
	if v2.Code != http.StatusForbidden {
		t.Fatalf("race2 verify expected 403 after max_uses exhausted, got %d: %s", v2.Code, v2.Body.String())
	}
	var errResp map[string]string
	_ = json.Unmarshal(v2.Body.Bytes(), &errResp)
	if errResp["error"] != "invalid_invite" {
		t.Fatalf("expected invalid_invite on exhausted verify, got %q", errResp["error"])
	}
	if _, err := store.GetUserByEmail(ctx, "race2@example.com"); err == nil {
		t.Fatalf("race2@example.com must not be created when invite consumption fails")
	}

	// Subsequent request with ONE-SHOT-42 is immediately rejected at request time.
	r3 := postMagicLinkJSON(t, srv, map[string]string{
		"email":       "race3@example.com",
		"invite_code": "ONE-SHOT-42",
	}, "198.51.100.34:1111")
	if r3.Code != http.StatusForbidden {
		t.Fatalf("race3 request expected 403, got %d: %s", r3.Code, r3.Body.String())
	}
}

func TestInviteOnlyHTMLFormAndLoginPage(t *testing.T) {
	srv, _, mailer, _ := newInviteOnlyStack(t, nil, []string{"FORM-CODE"}, 100, 100)

	// GET /login without ?invite= hides the invite field even in invite_only mode.
	getReq := httptest.NewRequest(http.MethodGet, "/login", nil)
	getRec := httptest.NewRecorder()
	srv.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /login expected 200, got %d", getRec.Code)
	}
	if strings.Contains(getRec.Body.String(), `name="invite_code"`) {
		t.Fatalf("/login must not render the invite_code input without ?invite=")
	}

	// GET /login?invite=BETA-123 shows and prefills the invite field.
	invReq := httptest.NewRequest(http.MethodGet, "/login?invite=BETA-123", nil)
	invRec := httptest.NewRecorder()
	srv.ServeHTTP(invRec, invReq)
	if invRec.Code != http.StatusOK {
		t.Fatalf("GET /login?invite= expected 200, got %d", invRec.Code)
	}
	if body := invRec.Body.String(); !strings.Contains(body, `name="invite_code"`) || !strings.Contains(body, `value="BETA-123"`) {
		t.Fatalf("expected /login?invite=BETA-123 to render a prefilled invite_code input: %s", body)
	}

	// POST form without invite_code -> 403 HTML with InviteRequiredMessage.
	form := url.Values{"email": {"formuser@example.com"}}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/magic-link/request", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://mcp.memtwig.com")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("form without invite expected 403, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), InviteRequiredMessage) {
		t.Fatalf("expected HTML error to contain InviteRequiredMessage")
	}
	// The re-rendered form now shows the invite field and keeps the typed email.
	if body := rec.Body.String(); !strings.Contains(body, `name="invite_code"`) || !strings.Contains(body, `value="formuser@example.com"`) {
		t.Fatalf("expected re-rendered form with invite field and preserved email: %s", body)
	}

	// POST form with valid invite_code -> 200 and sends email.
	formOK := url.Values{"email": {"formuser@example.com"}, "invite_code": {"FORM-CODE"}}
	reqOK := httptest.NewRequest(http.MethodPost, "/api/v1/auth/magic-link/request", strings.NewReader(formOK.Encode()))
	reqOK.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqOK.Header.Set("Origin", "https://mcp.memtwig.com")
	recOK := httptest.NewRecorder()
	srv.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("form with invite expected 200, got %d", recOK.Code)
	}
	if len(mailer.links) != 1 {
		t.Fatalf("expected 1 email sent via form, got %d", len(mailer.links))
	}
}

func TestAuthConfigEndpoint(t *testing.T) {
	// Invite-only stack with passkeys enabled.
	srvInvite, _, _, _ := newInviteOnlyStack(t, nil, nil, 100, 100)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/config", nil)
	rec := httptest.NewRecorder()
	srvInvite.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/auth/config expected 200, got %d", rec.Code)
	}
	var cfg struct {
		SignupMode      string `json:"signup_mode"`
		PasskeysEnabled bool   `json:"passkeys_enabled"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &cfg); err != nil {
		t.Fatalf("unmarshal auth config: %v", err)
	}
	if cfg.SignupMode != SignupModeInviteOnly || !cfg.PasskeysEnabled {
		t.Fatalf("unexpected invite_only auth config: %+v", cfg)
	}

	// POST is rejected with 405.
	postReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/config", nil)
	postRec := httptest.NewRecorder()
	srvInvite.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /api/v1/auth/config expected 405, got %d", postRec.Code)
	}

	// Default open stack from newTestStack.
	openStack := newTestStack(t, 40)
	openReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/config", nil)
	openRec := httptest.NewRecorder()
	openStack.server.ServeHTTP(openRec, openReq)
	if openRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/auth/config (open) expected 200, got %d", openRec.Code)
	}
	cfg = struct {
		SignupMode      string `json:"signup_mode"`
		PasskeysEnabled bool   `json:"passkeys_enabled"`
	}{}
	if err := json.Unmarshal(openRec.Body.Bytes(), &cfg); err != nil {
		t.Fatalf("unmarshal open auth config: %v", err)
	}
	if cfg.SignupMode != SignupModeOpen || !cfg.PasskeysEnabled {
		t.Fatalf("unexpected open auth config: %+v", cfg)
	}
}
