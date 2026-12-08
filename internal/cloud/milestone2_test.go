package cloud

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fxamacker/cbor/v2"
)

type testMailer struct {
	links []struct {
		email   string
		url     string
		purpose string
	}
}

func (m *testMailer) SendMagicLink(_ context.Context, email, linkURL, purpose string) error {
	m.links = append(m.links, struct {
		email   string
		url     string
		purpose string
	}{email: email, url: linkURL, purpose: purpose})
	return nil
}

type fakeEmbedder struct {
	calls int
}

func (f *fakeEmbedder) Name() string { return "fake-test" }
func (f *fakeEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	f.calls++
	out := make([][]float32, len(texts))
	for i := range texts {
		out[i] = []float32{0.5, 0.5, 0.5, 0.5}
	}
	return out, nil
}

type testStack struct {
	store      *MemStore
	tenants    *TenantManager
	sessions   *SessionManager
	passkeys   *PasskeyService
	oauth      *OAuthServer
	billing    *BillingService
	workers    *WorkerPool
	server     *CloudServer
	mailer     *testMailer
	embedder   *fakeEmbedder
	rl         *RateLimiter
	stripeSubs map[string]StripeSubscriptionSnapshot
	now        time.Time
}

func newTestStack(t *testing.T, maxTenants int) *testStack {
	t.Helper()
	st := &testStack{
		store:      NewMemStore(),
		mailer:     &testMailer{},
		embedder:   &fakeEmbedder{},
		stripeSubs: make(map[string]StripeSubscriptionSnapshot),
		now:        time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC),
	}
	nowFn := func() time.Time { return st.now }
	st.rl = NewRateLimiter(nowFn)

	tm, err := NewTenantManager(TenantManagerConfig{
		DataRoot: t.TempDir(),
		MaxOpen:  16,
		Now:      nowFn,
	})
	if err != nil {
		t.Fatalf("NewTenantManager: %v", err)
	}
	t.Cleanup(func() { _ = tm.Close() })
	st.tenants = tm

	sess, err := NewSessionManager(SessionManagerConfig{
		Store:          st.store,
		Tenants:        tm,
		Mailer:         st.mailer,
		RateLimiter:    st.rl,
		AppBaseURL:     "https://mcp.memtwig.com",
		AllowedOrigins: []string{"https://mcp.memtwig.com"},
		SecureCookie:   true,
		MaxTenants:     maxTenants,
		Now:            nowFn,
	})
	if err != nil {
		t.Fatalf("NewSessionManager: %v", err)
	}
	st.sessions = sess

	pk, err := NewPasskeyService(PasskeyConfig{
		Store:         st.store,
		Sessions:      sess,
		Tenants:       tm,
		RateLimiter:   st.rl,
		RPID:          "memtwig.com",
		RPDisplayName: "Memtwig Cloud",
		RPOrigins:     []string{"https://mcp.memtwig.com"},
		Now:           nowFn,
	})
	if err != nil {
		t.Fatalf("NewPasskeyService: %v", err)
	}
	st.passkeys = pk

	oa, err := NewOAuthServer(OAuthConfig{
		Store:        st.store,
		Sessions:     sess,
		RateLimiter:  st.rl,
		Issuer:       "https://mcp.memtwig.com",
		ResourceURL:  "https://mcp.memtwig.com/mcp",
		SecureCookie: true,
		Now:          nowFn,
	})
	if err != nil {
		t.Fatalf("NewOAuthServer: %v", err)
	}
	st.oauth = oa

	bill, err := NewBillingService(BillingConfig{
		Store:                st.store,
		Sessions:             sess,
		StripeSecretKey:      "sk_test_dummy",
		StripeWebhookSecret:  "whsec_test_secret",
		DefaultPricePersonal: "price_personal_mo",
		PricePersonalAnnual:  "price_personal_yr",
		PricePro:             "price_pro_mo",
		FetchSubscription: func(_ context.Context, subID string) (StripeSubscriptionSnapshot, error) {
			if snap, ok := st.stripeSubs[subID]; ok {
				return snap, nil
			}
			return StripeSubscriptionSnapshot{}, ErrNotFound
		},
		Now: nowFn,
	})
	if err != nil {
		t.Fatalf("NewBillingService: %v", err)
	}
	st.billing = bill

	wrk, err := NewWorkerPool(WorkerPoolConfig{
		Store:    st.store,
		Tenants:  tm,
		Embedder: st.embedder,
		Workers:  1,
		Now:      nowFn,
	})
	if err != nil {
		t.Fatalf("NewWorkerPool: %v", err)
	}
	st.workers = wrk

	srv, err := NewCloudServer(ServerConfig{
		Store:    st.store,
		Tenants:  tm,
		Sessions: sess,
		Passkeys: pk,
		OAuth:    oa,
		Billing:  bill,
		Workers:  wrk,
		Version:  "test-m2",
		Now:      nowFn,
	})
	if err != nil {
		t.Fatalf("NewCloudServer: %v", err)
	}
	st.server = srv
	return st
}

// signInViaMagicLink performs the full verified-email signup/login flow (request -> GET confirm -> POST verify).
func (st *testStack) signInViaMagicLink(t *testing.T, email string) *http.Cookie {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/magic-link/request",
		strings.NewReader(fmt.Sprintf(`{"email":%q}`, email)))
	req.RemoteAddr = "198.51.100.10:1234"
	rec := httptest.NewRecorder()
	st.server.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("magic-link request(%s) failed: %d %s", email, rec.Code, rec.Body.String())
	}
	link := st.mailer.links[len(st.mailer.links)-1].url
	u, _ := url.Parse(link)
	tok := u.Query().Get("token")

	postReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/magic-link/verify",
		strings.NewReader(url.Values{"token": {tok}}.Encode()))
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postReq.Header.Set("Origin", "https://mcp.memtwig.com")
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, postReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("magic-link POST verify(%s) failed: %d %s", email, rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatalf("expected session cookie after magic-link verify")
	}
	return cookies[0]
}

// --- 1. Beta Capacity Cap (40 verified tenants) + Trial Starts on First Connect ---

func TestBetaCapacityCap40Tenants(t *testing.T) {
	st := newTestStack(t, DefaultMaxTenants)
	ctx := context.Background()

	var firstTenant Tenant
	for i := 0; i < 40; i++ {
		_, tenant, err := st.store.CreateUserWithTenant(ctx, fmt.Sprintf("user%d@example.com", i), "User", DefaultMaxTenants, st.now)
		if err != nil {
			t.Fatalf("create tenant %d: %v", i, err)
		}
		if i == 0 {
			firstTenant = tenant
			if tenant.Plan != "trial" || tenant.Status != "active" || tenant.TrialEndsAt != nil {
				t.Fatalf("expected trial/active with trial_ends_at=nil until first connect, got %+v", tenant)
			}
		}
	}

	// 41st must fail with ErrBetaCapacityReached at store layer.
	if _, _, err := st.store.CreateUserWithTenant(ctx, "overflow@example.com", "Overflow", DefaultMaxTenants, st.now); err != ErrBetaCapacityReached {
		t.Fatalf("expected ErrBetaCapacityReached, got %v", err)
	}

	// HTTP magic-link request for new user must return 503 beta_capacity_reached.
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/auth/magic-link/request", strings.NewReader(`{"email":"overflow3@example.com"}`))
	rec2 := httptest.NewRecorder()
	st.server.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 on magic-link at beta cap, got %d (%s)", rec2.Code, rec2.Body.String())
	}

	// Suspending one tenant frees one slot.
	if err := st.store.UpdateTenantPlanStatus(ctx, firstTenant.ID, "", "suspended", nil, st.now); err != nil {
		t.Fatalf("suspend tenant: %v", err)
	}
	if _, _, err := st.store.CreateUserWithTenant(ctx, "slot40@example.com", "Slot40", DefaultMaxTenants, st.now); err != nil {
		t.Fatalf("expected freed slot to succeed, got %v", err)
	}
}

// --- 2. Passkey WebAuthn (requires verified session; real ES256 attestation & assertion, sign_count, clone warning) ---

type softAuthenticator struct {
	priv   *ecdsa.PrivateKey
	credID []byte
	rpID   string
	origin string
	userID []byte
}

func newSoftAuthenticator(t *testing.T, rpID, origin string) *softAuthenticator {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	credID := make([]byte, 32)
	_, _ = rand.Read(credID)
	return &softAuthenticator{priv: priv, credID: credID, rpID: rpID, origin: origin}
}

func (a *softAuthenticator) makeRegistrationResponse(t *testing.T, challenge string, userID []byte) []byte {
	t.Helper()
	a.userID = append([]byte(nil), userID...)

	clientData, _ := json.Marshal(map[string]any{
		"type":      "webauthn.create",
		"challenge": challenge,
		"origin":    a.origin,
	})

	xBytes := make([]byte, 32)
	yBytes := make([]byte, 32)
	a.priv.PublicKey.X.FillBytes(xBytes)
	a.priv.PublicKey.Y.FillBytes(yBytes)
	coseKey, err := cbor.Marshal(map[int]any{
		1:  2,
		3:  -7,
		-1: 1,
		-2: xBytes,
		-3: yBytes,
	})
	if err != nil {
		t.Fatalf("marshal cose key: %v", err)
	}

	rpHash := sha256.Sum256([]byte(a.rpID))
	var authData bytes.Buffer
	authData.Write(rpHash[:])
	authData.WriteByte(0x01 | 0x04 | 0x08 | 0x10 | 0x40)
	_ = binary.Write(&authData, binary.BigEndian, uint32(0))
	authData.Write(make([]byte, 16))
	_ = binary.Write(&authData, binary.BigEndian, uint16(len(a.credID)))
	authData.Write(a.credID)
	authData.Write(coseKey)

	attObj, err := cbor.Marshal(map[string]any{
		"fmt":      "none",
		"attStmt":  map[string]any{},
		"authData": authData.Bytes(),
	})
	if err != nil {
		t.Fatalf("marshal attObj: %v", err)
	}

	b64 := base64.RawURLEncoding.EncodeToString
	resp, _ := json.Marshal(map[string]any{
		"id":    b64(a.credID),
		"rawId": b64(a.credID),
		"type":  "public-key",
		"response": map[string]any{
			"clientDataJSON":    b64(clientData),
			"attestationObject": b64(attObj),
			"transports":        []string{"internal"},
		},
	})
	return resp
}

func (a *softAuthenticator) makeAssertionResponse(t *testing.T, challenge string, signCount uint32) []byte {
	t.Helper()
	clientData, _ := json.Marshal(map[string]any{
		"type":      "webauthn.get",
		"challenge": challenge,
		"origin":    a.origin,
	})
	clientHash := sha256.Sum256(clientData)

	rpHash := sha256.Sum256([]byte(a.rpID))
	var authData bytes.Buffer
	authData.Write(rpHash[:])
	authData.WriteByte(0x01 | 0x04 | 0x08 | 0x10)
	_ = binary.Write(&authData, binary.BigEndian, signCount)

	toSign := append(append([]byte(nil), authData.Bytes()...), clientHash[:]...)
	digest := sha256.Sum256(toSign)
	sig, err := ecdsa.SignASN1(rand.Reader, a.priv, digest[:])
	if err != nil {
		t.Fatalf("SignASN1: %v", err)
	}

	b64 := base64.RawURLEncoding.EncodeToString
	resp, _ := json.Marshal(map[string]any{
		"id":    b64(a.credID),
		"rawId": b64(a.credID),
		"type":  "public-key",
		"response": map[string]any{
			"clientDataJSON":    b64(clientData),
			"authenticatorData": b64(authData.Bytes()),
			"signature":         b64(sig),
			"userHandle":        b64(a.userID),
		},
	})
	return resp
}

func TestPasskeyRegisterLoginSignCountAndCloneWarning(t *testing.T) {
	st := newTestStack(t, DefaultMaxTenants)
	auth := newSoftAuthenticator(t, "memtwig.com", "https://mcp.memtwig.com")

	// Unauthenticated register/begin MUST be rejected (401) — C2 fix.
	unauthRec := httptest.NewRecorder()
	st.server.ServeHTTP(unauthRec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/passkey/register/begin",
		strings.NewReader(`{"email":"alice@example.com"}`)))
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated passkey register/begin, got %d", unauthRec.Code)
	}

	// Bootstrap verified session via magic link first.
	sessCookie := st.signInViaMagicLink(t, "alice@example.com")
	if sessCookie.Name != "__Host-memtwig_session" || !sessCookie.HttpOnly || !sessCookie.Secure || sessCookie.Domain != "" || sessCookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("unexpected __Host- cookie flags: %+v", sessCookie)
	}

	// 1. Register begin with authenticated session
	regBeginReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/passkey/register/begin", strings.NewReader(`{}`))
	regBeginReq.AddCookie(sessCookie)
	regBeginReq.Header.Set("Origin", "https://mcp.memtwig.com")
	rec := httptest.NewRecorder()
	st.server.ServeHTTP(rec, regBeginReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("register/begin failed: %d %s", rec.Code, rec.Body.String())
	}
	var regBegin struct {
		ChallengeID string `json:"challenge_id"`
		Options     struct {
			PublicKey struct {
				Challenge string `json:"challenge"`
				User      struct {
					ID string `json:"id"`
				} `json:"user"`
			} `json:"publicKey"`
		} `json:"options"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &regBegin); err != nil {
		t.Fatalf("decode register/begin: %v", err)
	}
	userIDBytes, err := base64.RawURLEncoding.DecodeString(regBegin.Options.PublicKey.User.ID)
	if err != nil {
		t.Fatalf("decode user.id: %v", err)
	}

	// 2. Register finish
	attResp := auth.makeRegistrationResponse(t, regBegin.Options.PublicKey.Challenge, userIDBytes)
	finishBody, _ := json.Marshal(map[string]any{
		"challenge_id": regBegin.ChallengeID,
		"label":        "MacBook Touch ID",
		"response":     json.RawMessage(attResp),
	})
	finReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/passkey/register/finish", bytes.NewReader(finishBody))
	finReq.AddCookie(sessCookie)
	finReq.Header.Set("Origin", "https://mcp.memtwig.com")
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, finReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("register/finish failed: %d %s", rec.Code, rec.Body.String())
	}
	var regFinish struct {
		Credential struct {
			ID string `json:"id"`
		} `json:"credential"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &regFinish)

	// Verify /api/v1/auth/me
	meReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	meReq.AddCookie(sessCookie)
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, meReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"passkeys_count":1`) {
		t.Fatalf("/api/v1/auth/me failed: %d %s", rec.Code, rec.Body.String())
	}

	doLogin := func(email string, signCount uint32) *httptest.ResponseRecorder {
		body := `{}`
		if email != "" {
			body = fmt.Sprintf(`{"email":%q}`, email)
		}
		r1 := httptest.NewRecorder()
		st.server.ServeHTTP(r1, httptest.NewRequest(http.MethodPost, "/api/v1/auth/passkey/login/begin", strings.NewReader(body)))
		if r1.Code != http.StatusOK {
			t.Fatalf("login/begin failed: %d %s", r1.Code, r1.Body.String())
		}
		var lb struct {
			ChallengeID string `json:"challenge_id"`
			Options     struct {
				PublicKey struct {
					Challenge string `json:"challenge"`
				} `json:"publicKey"`
			} `json:"options"`
		}
		_ = json.Unmarshal(r1.Body.Bytes(), &lb)
		assertResp := auth.makeAssertionResponse(t, lb.Options.PublicKey.Challenge, signCount)
		finBody, _ := json.Marshal(map[string]any{
			"challenge_id": lb.ChallengeID,
			"response":     json.RawMessage(assertResp),
		})
		r2 := httptest.NewRecorder()
		st.server.ServeHTTP(r2, httptest.NewRequest(http.MethodPost, "/api/v1/auth/passkey/login/finish", bytes.NewReader(finBody)))
		return r2
	}

	// 3. Login with email, sign_count = 1
	rLogin1 := doLogin("alice@example.com", 1)
	if rLogin1.Code != http.StatusOK || !strings.Contains(rLogin1.Body.String(), `"sign_count":1`) {
		t.Fatalf("login #1 failed: %d %s", rLogin1.Code, rLogin1.Body.String())
	}

	// 4. Discoverable (resident) login without email, sign_count = 5
	rLogin2 := doLogin("", 5)
	if rLogin2.Code != http.StatusOK || !strings.Contains(rLogin2.Body.String(), `"sign_count":5`) {
		t.Fatalf("discoverable login #2 failed: %d %s", rLogin2.Code, rLogin2.Body.String())
	}

	// 5. Cloned authenticator: sign_count rolls back from 5 to 3 -> 403 passkey_clone_warning
	rClone := doLogin("alice@example.com", 3)
	if rClone.Code != http.StatusForbidden || !strings.Contains(rClone.Body.String(), "passkey_clone_warning") {
		t.Fatalf("expected 403 passkey_clone_warning on counter rollback, got %d %s", rClone.Code, rClone.Body.String())
	}

	// 6. Delete passkey
	delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/auth/passkeys/"+regFinish.Credential.ID, nil)
	delReq.AddCookie(sessCookie)
	delReq.Header.Set("Origin", "https://mcp.memtwig.com")
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, delReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete passkey failed: %d %s", rec.Code, rec.Body.String())
	}
}

func TestMagicLinkBootstrapAndLogout(t *testing.T) {
	st := newTestStack(t, DefaultMaxTenants)

	rec := httptest.NewRecorder()
	st.server.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/magic-link/request",
		strings.NewReader(`{"email":"bob@example.com"}`)))
	if rec.Code != http.StatusOK || len(st.mailer.links) != 1 {
		t.Fatalf("magic-link request failed: %d %s links=%d", rec.Code, rec.Body.String(), len(st.mailer.links))
	}
	// Anti-enumeration: response must NOT leak purpose (signup vs login)
	if strings.Contains(rec.Body.String(), "purpose") {
		t.Fatalf("magic-link response leaked purpose: %s", rec.Body.String())
	}

	u, _ := url.Parse(st.mailer.links[0].url)
	tok := u.Query().Get("token")

	// GET does NOT consume the token (mail scanner protection)
	getRec := httptest.NewRecorder()
	st.server.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, u.RequestURI(), nil))
	if getRec.Code != http.StatusOK || !strings.Contains(getRec.Body.String(), `<form method="POST"`) {
		t.Fatalf("GET magic-link verify should render POST form, got %d %s", getRec.Code, getRec.Body.String())
	}

	// POST consumes atomically and sets session cookie
	postReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/magic-link/verify",
		strings.NewReader(url.Values{"token": {tok}}.Encode()))
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postReq.Header.Set("Origin", "https://mcp.memtwig.com")
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, postReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST magic-link verify failed: %d %s", rec.Code, rec.Body.String())
	}
	sessCookie := rec.Result().Cookies()[0]

	// Replay POST must fail
	postReplay := httptest.NewRequest(http.MethodPost, "/api/v1/auth/magic-link/verify",
		strings.NewReader(url.Values{"token": {tok}}.Encode()))
	postReplay.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postReplay.Header.Set("Origin", "https://mcp.memtwig.com")
	rec2 := httptest.NewRecorder()
	st.server.ServeHTTP(rec2, postReplay)
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("replayed magic-link must fail, got %d", rec2.Code)
	}

	// Logout revokes session
	loReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", nil)
	loReq.AddCookie(sessCookie)
	loReq.Header.Set("Origin", "https://mcp.memtwig.com")
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, loReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("logout failed: %d", rec.Code)
	}
	meReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	meReq.AddCookie(sessCookie)
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, meReq)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after logout, got %d", rec.Code)
	}
}

// --- 3. OAuth 2.1 (Discovery + /mcp alias, DCR allowlist, CIMD SSRF guard, PKCE S256, refresh grace + family revocation, JWT aud) ---

func TestOAuth21FullFlowAndSecurity(t *testing.T) {
	st := newTestStack(t, DefaultMaxTenants)
	ctx := context.Background()

	// Discovery endpoints including /mcp alias (Vera #15)
	for _, path := range []string{
		"/.well-known/oauth-protected-resource",
		"/.well-known/oauth-protected-resource/mcp",
		"/.well-known/oauth-authorization-server",
		"/.well-known/jwks.json",
	} {
		rec := httptest.NewRecorder()
		st.server.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d", path, rec.Code)
		}
	}

	// DCR rejects non-allowlisted host and invalid scope (Ugo A3)
	rec := httptest.NewRecorder()
	st.server.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/oauth/register",
		strings.NewReader(`{"client_name":"Bad","redirect_uris":["https://evil.example/cb"]}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-allowlisted redirect host, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/oauth/register",
		strings.NewReader(`{"client_name":"BadScope","redirect_uris":["https://claude.ai/api/mcp/auth_callback"],"scope":"admin:all"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid scope, got %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/oauth/register",
		strings.NewReader(`{"client_name":"Claude","redirect_uris":["https://claude.ai/api/mcp/auth_callback","http://127.0.0.1:8765/cb"]}`)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("DCR failed: %d %s", rec.Code, rec.Body.String())
	}
	var dcrResp struct {
		ClientID string `json:"client_id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &dcrResp)

	// CIMD SSRF guard checks including expanded IPv4/IPv6 ranges (Ugo M6)
	ssrfTargets := []string{
		"http://example.com/client.json",
		"https://127.0.0.1/client.json",
		"https://0.0.0.0/client.json",
		"https://10.0.0.5/client.json",
		"https://169.254.169.254/latest/meta-data",
		"https://192.0.0.1/client.json",
		"https://198.18.0.1/client.json",
		"https://240.0.0.1/client.json",
		"https://[::1]/client.json",
		"https://[::ffff:127.0.0.1]/client.json",
		"https://[64:ff9b::1]/client.json",
		"https://[2002::1]/client.json",
		"https://localhost/client.json",
		"https://100.64.0.1/client.json",
	}
	for _, target := range ssrfTargets {
		if err := validateCIMDTargetURL(target); err == nil {
			t.Fatalf("SSRF guard failed to block %s", target)
		}
	}

	// Create user + web session for authorize
	u, tenant, err := st.store.CreateUserWithTenant(ctx, "carol@example.com", "Carol", DefaultMaxTenants, st.now)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	sessRec := httptest.NewRecorder()
	if _, _, err := st.sessions.CreateSession(ctx, sessRec, u.ID, tenant.ID); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	sessCookie := sessRec.Result().Cookies()[0]

	verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk-extra-entropy-12345"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	authQuery := url.Values{
		"response_type":         {"code"},
		"client_id":             {dcrResp.ClientID},
		"redirect_uri":          {"https://claude.ai/api/mcp/auth_callback"},
		"scope":                 {"mcp:read mcp:write"},
		"state":                 {"xyz123"},
		"resource":              {"https://mcp.memtwig.com/mcp"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}
	authGet := httptest.NewRequest(http.MethodGet, "/oauth/authorize?"+authQuery.Encode(), nil)
	authGet.AddCookie(sessCookie)
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, authGet)
	if body := rec.Body.String(); rec.Code != http.StatusOK || !strings.Contains(body, "claude.ai") ||
		strings.Contains(body, "Unverified app") ||
		!strings.Contains(body, `class="verified-label">Verified</span>`) ||
		!strings.Contains(body, "Read and search your notes") ||
		!strings.Contains(body, "Create and update notes") ||
		!strings.Contains(body, "<!--email_off-->carol@example.com<!--/email_off-->") {
		t.Fatalf("GET /oauth/authorize failed: %d %s", rec.Code, body)
	}

	// Non-official redirect host (loopback) keeps the amber caution banner.
	authQuery.Set("redirect_uri", "http://127.0.0.1:8765/cb")
	unofficialGet := httptest.NewRequest(http.MethodGet, "/oauth/authorize?"+authQuery.Encode(), nil)
	unofficialGet.AddCookie(sessCookie)
	unofficialRec := httptest.NewRecorder()
	st.server.ServeHTTP(unofficialRec, unofficialGet)
	if body := unofficialRec.Body.String(); unofficialRec.Code != http.StatusOK ||
		!strings.Contains(body, "Unverified app") || strings.Contains(body, `class="verified-label"`) ||
		!strings.Contains(body, "127.0.0.1:8765") {
		t.Fatalf("unofficial consent page wrong: %d %s", unofficialRec.Code, body)
	}
	authQuery.Set("redirect_uri", "https://claude.ai/api/mcp/auth_callback")
	var csrfCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == oauthCSRFCookieName {
			csrfCookie = c
		}
	}
	if csrfCookie == nil {
		t.Fatalf("expected CSRF cookie on GET /oauth/authorize")
	}

	form := url.Values{
		"csrf_token":            {csrfCookie.Value},
		"decision":              {"approve"},
		"response_type":         {"code"},
		"client_id":             {dcrResp.ClientID},
		"redirect_uri":          {"https://claude.ai/api/mcp/auth_callback"},
		"scope":                 {"mcp:read mcp:write"},
		"state":                 {"xyz123"},
		"resource":              {"https://mcp.memtwig.com/mcp"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}
	authPost := httptest.NewRequest(http.MethodPost, "/oauth/authorize", strings.NewReader(form.Encode()))
	authPost.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	authPost.Header.Set("Origin", "https://mcp.memtwig.com")
	authPost.AddCookie(sessCookie)
	authPost.AddCookie(csrfCookie)
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, authPost)
	if rec.Code != http.StatusFound {
		t.Fatalf("POST /oauth/authorize failed: %d %s", rec.Code, rec.Body.String())
	}
	loc, _ := url.Parse(rec.Header().Get("Location"))
	authCode := loc.Query().Get("code")
	// RFC 9207: the authorization response names its issuer.
	if iss := loc.Query().Get("iss"); iss != "https://mcp.memtwig.com" {
		t.Fatalf("expected iss=https://mcp.memtwig.com in redirect, got %q", iss)
	}

	// Trial must still be pending BEFORE token exchange
	beforeTok, _ := st.store.GetTenantByID(ctx, tenant.ID)
	if beforeTok.TrialEndsAt != nil {
		t.Fatalf("trial should not start before first connect, got %v", beforeTok.TrialEndsAt)
	}

	// Exchange code with valid PKCE S256
	tokForm := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {authCode},
		"client_id":     {dcrResp.ClientID},
		"redirect_uri":  {"https://claude.ai/api/mcp/auth_callback"},
		"code_verifier": {verifier},
		"resource":      {"https://mcp.memtwig.com/mcp"},
	}
	tokReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(tokForm.Encode()))
	tokReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, tokReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("token exchange failed: %d %s", rec.Code, rec.Body.String())
	}
	var tokResp struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int    `json:"expires_in"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &tokResp)

	// Trial MUST now be started (14d from connect)
	afterTok, _ := st.store.GetTenantByID(ctx, tenant.ID)
	if afterTok.TrialEndsAt == nil || !afterTok.TrialEndsAt.Equal(st.now.Add(14*24*time.Hour)) {
		t.Fatalf("expected trial_ends_at = now+14d after first connect, got %v", afterTok.TrialEndsAt)
	}

	// Single-use auth code replay must fail
	tokReqReplay := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(tokForm.Encode()))
	tokReqReplay.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, tokReqReplay)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("replayed auth code must fail, got %d", rec.Code)
	}

	// Resource mismatch on refresh MUST NOT burn rt1 (Vera #11)
	rt1 := tokResp.RefreshToken
	badResForm := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {rt1},
		"client_id":     {dcrResp.ClientID},
		"resource":      {"https://wrong.example/mcp"},
	}
	badResReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(badResForm.Encode()))
	badResReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, badResReq)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on resource mismatch, got %d", rec.Code)
	}

	// Refresh rotation: rt1 -> rt2 still succeeds!
	refForm := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {rt1},
		"client_id":     {dcrResp.ClientID},
	}
	refReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(refForm.Encode()))
	refReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, refReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("refresh rotation failed: %d %s", rec.Code, rec.Body.String())
	}
	var tokResp2 struct {
		RefreshToken string `json:"refresh_token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &tokResp2)
	rt2 := tokResp2.RefreshToken

	// Parallel refresh within the 30s grace window replays the same pair (idempotent 200)
	// WITHOUT revoking the family (Ugo M3 + consumer resilience).
	st.now = st.now.Add(5 * time.Second)
	graceReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(refForm.Encode()))
	graceReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, graceReq)
	var graceResp struct {
		RefreshToken string `json:"refresh_token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &graceResp)
	if rec.Code != http.StatusOK || graceResp.RefreshToken != rt2 {
		t.Fatalf("expected idempotent 200 replay of rt2 in grace window, got %d %s", rec.Code, rec.Body.String())
	}

	// Advance past the 30s grace window -> replaying rt1 triggers family revocation!
	st.now = st.now.Add(30 * time.Second)
	reuseReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(refForm.Encode()))
	reuseReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, reuseReq)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "reuse") {
		t.Fatalf("expected reuse detection 400 after grace window, got %d %s", rec.Code, rec.Body.String())
	}

	// Now rt2 must also be rejected because the whole family was revoked.
	refForm2 := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {rt2},
		"client_id":     {dcrResp.ClientID},
	}
	refReq2 := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(refForm2.Encode()))
	refReq2.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, refReq2)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected rt2 to be revoked after family reuse detection, got %d %s", rec.Code, rec.Body.String())
	}
}

// --- 4. Stripe Webhook HMAC + Idempotency + Trial Expiry Readonly Enforcement ---

func signStripePayload(payload []byte, secret string, ts time.Time) string {
	tStr := strconv.FormatInt(ts.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(tStr))
	mac.Write([]byte("."))
	mac.Write(payload)
	return fmt.Sprintf("t=%s,v1=%s", tStr, hex.EncodeToString(mac.Sum(nil)))
}

func TestStripeWebhookIdempotencyAndReadonlyDowngrade(t *testing.T) {
	st := newTestStack(t, DefaultMaxTenants)
	ctx := context.Background()

	u, tenant, err := st.store.CreateUserWithTenant(ctx, "dave@example.com", "Dave", DefaultMaxTenants, st.now)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	if err := st.tenants.EnsureTenant(ctx, tenant.ID); err != nil {
		t.Fatalf("EnsureTenant: %v", err)
	}
	err = st.tenants.WithTenant(ctx, tenant.ID, TenantOptions{}, func(tc *TenantContext) error {
		if err := os.WriteFile(filepath.Join(tc.VaultDir, "hello.md"), []byte("# Hello\n\nSecond brain note.\n"), 0o644); err != nil {
			return err
		}
		_, err := tc.Store.EnsureFresh(ctx, tc.Cfg)
		return err
	})
	if err != nil {
		t.Fatalf("seed note: %v", err)
	}

	// Set live Stripe subscription snapshot to active
	st.stripeSubs["sub_123"] = StripeSubscriptionSnapshot{
		ID:       "sub_123",
		Customer: "cus_123",
		Status:   "active",
		Metadata: map[string]string{"tenant_id": tenant.ID},
	}

	// 1. Unpaid checkout.session.completed MUST NOT activate (Ugo A1)
	evUnpaid := []byte(fmt.Sprintf(`{"id":"evt_unpaid","type":"checkout.session.completed","data":{"object":{"client_reference_id":%q,"customer":"cus_123","subscription":"sub_123","payment_status":"unpaid"}}}`, tenant.ID))
	reqUnpaid := httptest.NewRequest(http.MethodPost, "/webhooks/stripe", bytes.NewReader(evUnpaid))
	reqUnpaid.Header.Set("Stripe-Signature", signStripePayload(evUnpaid, "whsec_test_secret", st.now))
	rec := httptest.NewRecorder()
	st.server.ServeHTTP(rec, reqUnpaid)
	if rec.Code != http.StatusOK {
		t.Fatalf("unpaid webhook failed: %d", rec.Code)
	}
	stillTrial, _ := st.store.GetTenantByID(ctx, tenant.ID)
	if stillTrial.Plan != "trial" {
		t.Fatalf("unpaid checkout must not upgrade plan, got %+v", stillTrial)
	}

	// 2. Paid checkout.session.completed upgrades tenant to personal/active
	evCheckout := []byte(fmt.Sprintf(`{"id":"evt_1","type":"checkout.session.completed","data":{"object":{"client_reference_id":%q,"customer":"cus_123","subscription":"sub_123","payment_status":"paid"}}}`, tenant.ID))
	reqOK := httptest.NewRequest(http.MethodPost, "/webhooks/stripe", bytes.NewReader(evCheckout))
	reqOK.Header.Set("Stripe-Signature", signStripePayload(evCheckout, "whsec_test_secret", st.now))
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, reqOK)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"duplicate":false`) {
		t.Fatalf("checkout webhook failed: %d %s", rec.Code, rec.Body.String())
	}
	updated, _ := st.store.GetTenantByID(ctx, tenant.ID)
	if updated.Plan != "personal" || updated.Status != "active" {
		t.Fatalf("expected personal/active, got %+v", updated)
	}

	// 3. Replay same event_id -> idempotent duplicate=true
	reqReplay := httptest.NewRequest(http.MethodPost, "/webhooks/stripe", bytes.NewReader(evCheckout))
	reqReplay.Header.Set("Stripe-Signature", signStripePayload(evCheckout, "whsec_test_secret", st.now))
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, reqReplay)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"duplicate":true`) {
		t.Fatalf("expected idempotent duplicate=true, got %d %s", rec.Code, rec.Body.String())
	}

	// 4. Subscription deleted -> downgrade to readonly
	st.stripeSubs["sub_123"] = StripeSubscriptionSnapshot{
		ID:       "sub_123",
		Customer: "cus_123",
		Status:   "canceled",
		Metadata: map[string]string{"tenant_id": tenant.ID},
	}
	evDel := []byte(`{"id":"evt_2","type":"customer.subscription.deleted","data":{"object":{"id":"sub_123","customer":"cus_123","status":"canceled"}}}`)
	reqDel := httptest.NewRequest(http.MethodPost, "/webhooks/stripe", bytes.NewReader(evDel))
	reqDel.Header.Set("Stripe-Signature", signStripePayload(evDel, "whsec_test_secret", st.now))
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, reqDel)
	if rec.Code != http.StatusOK {
		t.Fatalf("subscription.deleted webhook failed: %d %s", rec.Code, rec.Body.String())
	}
	downgraded, _ := st.store.GetTenantByID(ctx, tenant.ID)
	if downgraded.Plan != "readonly" || downgraded.Status != "readonly" {
		t.Fatalf("expected readonly/readonly after cancel, got %+v", downgraded)
	}

	// 5. Verify readonly enforcement: MCP write blocked, MCP search allowed, ZIP export allowed!
	tok, _ := st.oauth.MintAccessToken(u.ID, tenant.ID, "mcp:read mcp:write", "https://mcp.memtwig.com/mcp")

	writeRPC := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"memory_write","arguments":{"vault":"personal","path":"blocked.md","content":"# Blocked"}}}`
	wReq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(writeRPC))
	wReq.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, wReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"isError":true`) {
		t.Fatalf("expected MCP write to be blocked in readonly mode, got %d %s", rec.Code, rec.Body.String())
	}

	readRPC := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"memory_search","arguments":{"query":"Second brain"}}}`
	rReq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(readRPC))
	rReq.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, rReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "hello.md") {
		t.Fatalf("expected MCP search to succeed in readonly mode, got %d %s", rec.Code, rec.Body.String())
	}

	zipReq := httptest.NewRequest(http.MethodGet, "/api/v1/export.zip", nil)
	zipReq.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, zipReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected ZIP export to succeed in readonly mode, got %d", rec.Code)
	}
	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil || len(zr.File) == 0 {
		t.Fatalf("expected valid non-empty ZIP, err=%v files=%d", err, len(zr.File))
	}

	// 6. Trial expiry sweep: tenant that never connected does NOT expire; tenant that connected DOES expire after 14d!
	_, neverConnected, _ := st.store.CreateUserWithTenant(ctx, "idle-trial@example.com", "Idle", DefaultMaxTenants, st.now)
	_, connectedTrial, _ := st.store.CreateUserWithTenant(ctx, "trial@example.com", "Trial", DefaultMaxTenants, st.now)
	_ = st.store.ActivateTrialIfPending(ctx, connectedTrial.ID, st.now)

	st.now = st.now.Add(15 * 24 * time.Hour)
	n, err := st.billing.SweepExpiredTrials(ctx)
	if err != nil || n != 1 {
		t.Fatalf("SweepExpiredTrials = (%d, %v), want (1, nil)", n, err)
	}
	stillActive, _ := st.store.GetTenantByID(ctx, neverConnected.ID)
	if stillActive.Status != "active" || stillActive.TrialEndsAt != nil {
		t.Fatalf("never-connected trial must stay active with nil trial_ends_at, got %+v", stillActive)
	}
	expired, _ := st.store.GetTenantByID(ctx, connectedTrial.ID)
	if expired.Status != "readonly" || expired.Plan != "readonly" {
		t.Fatalf("expected expired connected trial to be readonly, got %+v", expired)
	}
}

// --- 5. Worker embed + selective curate + git revert (preserves user notes + double revert safe) ---

func TestWorkerEmbedSelectiveCurateAndRevert(t *testing.T) {
	st := newTestStack(t, DefaultMaxTenants)
	ctx := context.Background()

	uActive, tActive, _ := st.store.CreateUserWithTenant(ctx, "active@example.com", "Active", DefaultMaxTenants, st.now)
	_, tClean, _ := st.store.CreateUserWithTenant(ctx, "clean@example.com", "Clean", DefaultMaxTenants, st.now)
	_, tReadOnly, _ := st.store.CreateUserWithTenant(ctx, "ro@example.com", "RO", DefaultMaxTenants, st.now)
	_ = st.store.UpdateTenantPlanStatus(ctx, tReadOnly.ID, "readonly", "readonly", nil, st.now)
	_ = st.store.MarkTenantDirty(ctx, tReadOnly.ID, st.now)

	// MCP write on tActive -> triggers OnTenantMutated (dirty_since + embed job).
	tok, _ := st.oauth.MintAccessToken(uActive.ID, tActive.ID, "mcp:read mcp:write", "https://mcp.memtwig.com/mcp")
	writeRPC := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"memory_write","arguments":{"vault":"personal","path":"projects/alpha.md","content":"# Alpha\nstatus: active\nUpdated: 2025-01-01\n\nImportant project details.\n"}}}`
	wReq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(writeRPC))
	wReq.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	st.server.ServeHTTP(rec, wReq)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"isError":true`) {
		t.Fatalf("MCP write failed: %d %s", rec.Code, rec.Body.String())
	}

	gotActive, _ := st.store.GetTenantByID(ctx, tActive.ID)
	if gotActive.DirtySince == nil {
		t.Fatalf("expected dirty_since to be set after MCP write")
	}
	processed, err := st.workers.ProcessOnce(ctx, "w1")
	if err != nil || !processed {
		t.Fatalf("embed job ProcessOnce = (%v, %v)", processed, err)
	}
	if st.embedder.calls == 0 {
		t.Fatalf("expected fakeEmbedder to be invoked")
	}

	var embeddedChunks int
	err = st.tenants.WithTenant(ctx, tActive.ID, TenantOptions{ReadOnly: true}, func(tc *TenantContext) error {
		return tc.Store.DB.QueryRow(`SELECT COUNT(*) FROM chunks WHERE embedding IS NOT NULL`).Scan(&embeddedChunks)
	})
	if err != nil || embeddedChunks == 0 {
		t.Fatalf("expected embedded chunks > 0, got %d (err=%v)", embeddedChunks, err)
	}

	// EnqueueDirtyCurateJobs must ONLY enqueue tActive (skipping tClean and tReadOnly).
	enq, err := st.workers.EnqueueDirtyCurateJobs(ctx)
	if err != nil || enq != 1 {
		t.Fatalf("EnqueueDirtyCurateJobs = (%d, %v), want (1, nil)", enq, err)
	}
	_ = tClean

	processed, err = st.workers.ProcessOnce(ctx, "w1")
	if err != nil || !processed {
		t.Fatalf("curate job ProcessOnce = (%v, %v)", processed, err)
	}

	gotActive, _ = st.store.GetTenantByID(ctx, tActive.ID)
	if gotActive.DirtySince != nil || gotActive.LastCuratedAt == nil {
		t.Fatalf("expected dirty_since cleared and last_curated_at set, got %+v", gotActive)
	}
	runs, _ := st.store.ListCuratorRuns(ctx, tActive.ID, 10)
	if len(runs) != 1 || runs[0].Status != "completed" || runs[0].CommitSHA == "" {
		t.Fatalf("unexpected curator runs: %+v", runs)
	}

	// Write a second user note AFTER curator ran (Vera #1: must survive revert!).
	writeRPC2 := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"memory_write","arguments":{"vault":"personal","path":"projects/after-curate.md","content":"# After\n\nPost-curate note.\n"}}}`
	wReq2 := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(writeRPC2))
	wReq2.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, wReq2)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"isError":true`) {
		t.Fatalf("post-curate MCP write failed: %d %s", rec.Code, rec.Body.String())
	}

	// Revert via POST /api/v1/curator/revert
	revReq := httptest.NewRequest(http.MethodPost, "/api/v1/curator/revert", nil)
	revReq.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, revReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"reverted"`) {
		t.Fatalf("curator revert failed: %d %s", rec.Code, rec.Body.String())
	}

	// Verify BOTH pre-curate and post-curate user notes SURVIVED the revert (Vera #1)!
	err = st.tenants.WithTenant(ctx, tActive.ID, TenantOptions{ReadOnly: true}, func(tc *TenantContext) error {
		if _, err := os.Stat(filepath.Join(tc.VaultDir, "projects/alpha.md")); err != nil {
			return fmt.Errorf("projects/alpha.md was lost on curator revert: %w", err)
		}
		if _, err := os.Stat(filepath.Join(tc.VaultDir, "projects/after-curate.md")); err != nil {
			return fmt.Errorf("projects/after-curate.md was lost on curator revert: %w", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Second revert on already-reverted run MUST return 404 (never 500!) (Vera #1).
	revReq2 := httptest.NewRequest(http.MethodPost, "/api/v1/curator/revert", nil)
	revReq2.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, revReq2)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on second revert, got %d %s", rec.Code, rec.Body.String())
	}

	runsReq := httptest.NewRequest(http.MethodGet, "/api/v1/curator/runs", nil)
	runsReq.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, runsReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"reverted"`) {
		t.Fatalf("curator runs failed: %d %s", rec.Code, rec.Body.String())
	}
}

func TestIsKnownOfficialClientAndDescribeScopes(t *testing.T) {
	for _, h := range []string{"claude.ai", "CLAUDE.com", "chatgpt.com", "chat.openai.com", "gemini.google.com",
		"vertexaisearch.cloud.google.com", "oauth-redirect.googleusercontent.com", "oauth-redirect.google.com",
		"oauth-redirect-abc.googleusercontent.com"} {
		if !isKnownOfficialClient(h) {
			t.Errorf("%s should be official", h)
		}
	}
	for _, h := range []string{"localhost", "127.0.0.1", "evil.example", "claude.ai.evil.example", "notclaude.ai", ""} {
		if isKnownOfficialClient(h) {
			t.Errorf("%s should not be official", h)
		}
	}
	got := describeScopes("mcp:read mcp:write custom:scope")
	want := []string{"Read and search your notes", "Create and update notes", "custom:scope"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("describeScopes = %v, want %v", got, want)
	}
}

func TestOfficialClientKind(t *testing.T) {
	cases := []struct {
		host     string
		official bool
		want     string
	}{
		{"claude.ai", true, "claude"},
		{"CLAUDE.com", true, "claude"},
		{"chatgpt.com", true, "chatgpt"},
		{"chat.openai.com", true, "chatgpt"},
		{"gemini.google.com", true, "gemini"},
		{"oauth-redirect.googleusercontent.com", true, "gemini"},
		{"oauth-redirect-abc.googleusercontent.com", true, "gemini"},
		{"claude.ai", false, "app"},
		{"127.0.0.1", false, "app"},
		{"evil.example", true, "app"},
	}
	for _, c := range cases {
		if got := officialClientKind(c.host, c.official); got != c.want {
			t.Errorf("officialClientKind(%q, %v) = %q, want %q", c.host, c.official, got, c.want)
		}
	}
}
