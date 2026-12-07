package cloud

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func signStandardWebhook(t *testing.T, webhookID string, ts int64, body []byte, key []byte) string {
	t.Helper()
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(webhookID))
	mac.Write([]byte("."))
	mac.Write([]byte(strconv.FormatInt(ts, 10)))
	mac.Write([]byte("."))
	mac.Write(body)
	return "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func setupPolarTestEnv(t *testing.T, polarBase, webhookSecret string, now time.Time) (*MemStore, *SessionManager, *BillingService, User, Tenant, string) {
	t.Helper()
	nowFn := func() time.Time { return now }
	store := NewMemStore()
	tm, err := NewTenantManager(TenantManagerConfig{DataRoot: t.TempDir(), MaxOpen: 8, Now: nowFn})
	if err != nil {
		t.Fatalf("NewTenantManager: %v", err)
	}
	t.Cleanup(func() { _ = tm.Close() })

	origin := "https://mcp.memtwig.com"
	sessions, err := NewSessionManager(SessionManagerConfig{
		Store:          store,
		Tenants:        tm,
		Mailer:         LogMailer{},
		AppBaseURL:     origin,
		AllowedOrigins: []string{origin},
		SecureCookie:   true,
		Now:            nowFn,
	})
	if err != nil {
		t.Fatalf("NewSessionManager: %v", err)
	}

	u, tenant, err := store.CreateUserWithTenant(context.Background(), "polar-user@example.com", "Polar User", 40, now)
	if err != nil {
		t.Fatalf("CreateUserWithTenant: %v", err)
	}
	rawTok := randomToken(32)
	if err := store.CreateWebSession(context.Background(), WebSession{
		TokenHash:  hashToken(rawTok),
		UserID:     u.ID,
		TenantID:   tenant.ID,
		ExpiresAt:  now.Add(24 * time.Hour),
		CreatedAt:  now,
		LastSeenAt: now,
	}); err != nil {
		t.Fatalf("CreateWebSession: %v", err)
	}

	billing, err := NewBillingService(BillingConfig{
		Store:                      store,
		Sessions:                   sessions,
		PolarAccessToken:           "polar_oat_test_secret",
		PolarWebhookSecret:         webhookSecret,
		PolarProductPersonal:       "prod_polar_personal",
		PolarProductPersonalAnnual: "prod_polar_personal_annual",
		PolarProductPro:            "prod_polar_pro",
		PolarAPIBase:               polarBase,
		SuccessURL:                 origin + "/billing?status=success",
		PortalReturnURL:            origin + "/billing",
		Now:                        nowFn,
	})
	if err != nil {
		t.Fatalf("NewBillingService: %v", err)
	}
	return store, sessions, billing, u, tenant, rawTok
}

func TestPolarAPIBaseDefaults(t *testing.T) {
	store := NewMemStore()

	prodBilling, err := NewBillingService(BillingConfig{
		Store:            store,
		PolarAccessToken: "tok",
	})
	if err != nil {
		t.Fatalf("NewBillingService prod: %v", err)
	}
	if prodBilling.polarAPIBase != defaultPolarAPIBase {
		t.Fatalf("prod polarAPIBase = %q, want %q", prodBilling.polarAPIBase, defaultPolarAPIBase)
	}

	sandboxBilling, err := NewBillingService(BillingConfig{
		Store:            store,
		PolarAccessToken: "tok",
		PolarSandbox:     true,
	})
	if err != nil {
		t.Fatalf("NewBillingService sandbox: %v", err)
	}
	if sandboxBilling.polarAPIBase != defaultPolarSandboxAPIBase {
		t.Fatalf("sandbox polarAPIBase = %q, want %q", sandboxBilling.polarAPIBase, defaultPolarSandboxAPIBase)
	}
}

func TestPolarCheckoutCreation(t *testing.T) {
	now := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)

	var gotAuth string
	var gotPath string
	var gotBody struct {
		Products      []string          `json:"products"`
		SuccessURL    string            `json:"success_url"`
		CustomerEmail string            `json:"customer_email"`
		Metadata      map[string]string `json:"metadata"`
	}

	polarSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode polar request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"id":  "chk_polar_123",
			"url": "https://buy.polar.sh/polar_cl_123",
		})
	}))
	defer polarSrv.Close()

	_, _, billing, u, tenant, sessionTok := setupPolarTestEnv(t, polarSrv.URL, "polar_whs_test", now)

	// Test personal annual checkout
	req := httptest.NewRequest(http.MethodPost, "/api/v1/billing/checkout", strings.NewReader(`{"plan":"personal","annual":true}`))
	req.Header.Set("Origin", "https://mcp.memtwig.com")
	req.AddCookie(&http.Cookie{Name: DefaultSessionCookieName, Value: sessionTok})
	rec := httptest.NewRecorder()
	billing.HandleCreateCheckout(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("checkout status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if gotAuth != "Bearer polar_oat_test_secret" {
		t.Fatalf("Authorization = %q, want Bearer polar_oat_test_secret", gotAuth)
	}
	if gotPath != "/v1/checkouts/" {
		t.Fatalf("path = %q, want /v1/checkouts/", gotPath)
	}
	if len(gotBody.Products) != 1 || gotBody.Products[0] != "prod_polar_personal_annual" {
		t.Fatalf("products = %v, want [prod_polar_personal_annual]", gotBody.Products)
	}
	if gotBody.SuccessURL != "https://mcp.memtwig.com/billing?status=success" {
		t.Fatalf("success_url = %q", gotBody.SuccessURL)
	}
	if gotBody.CustomerEmail != u.Email {
		t.Fatalf("customer_email = %q, want %q", gotBody.CustomerEmail, u.Email)
	}
	if gotBody.Metadata["tenant_id"] != tenant.ID || gotBody.Metadata["plan"] != "personal_annual" {
		t.Fatalf("metadata = %v", gotBody.Metadata)
	}

	var resp map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp["checkout_id"] != "chk_polar_123" || resp["session_id"] != "chk_polar_123" || resp["url"] != "https://buy.polar.sh/polar_cl_123" {
		t.Fatalf("unexpected checkout response: %v", resp)
	}

	// Verify pro plan resolution
	reqPro := httptest.NewRequest(http.MethodPost, "/api/v1/billing/checkout", strings.NewReader(`{"plan":"pro"}`))
	reqPro.Header.Set("Origin", "https://mcp.memtwig.com")
	reqPro.AddCookie(&http.Cookie{Name: DefaultSessionCookieName, Value: sessionTok})
	recPro := httptest.NewRecorder()
	billing.HandleCreateCheckout(recPro, reqPro)
	if recPro.Code != http.StatusOK {
		t.Fatalf("pro checkout status = %d, body = %s", recPro.Code, recPro.Body.String())
	}
	if len(gotBody.Products) != 1 || gotBody.Products[0] != "prod_polar_pro" {
		t.Fatalf("pro products = %v, want [prod_polar_pro]", gotBody.Products)
	}

	// Verify invalid plan rejected
	reqBad := httptest.NewRequest(http.MethodPost, "/api/v1/billing/checkout", strings.NewReader(`{"plan":"enterprise_hack"}`))
	reqBad.Header.Set("Origin", "https://mcp.memtwig.com")
	reqBad.AddCookie(&http.Cookie{Name: DefaultSessionCookieName, Value: sessionTok})
	recBad := httptest.NewRecorder()
	billing.HandleCreateCheckout(recBad, reqBad)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("invalid plan status = %d, want 400", recBad.Code)
	}
}

func TestPolarCustomerPortalCreation(t *testing.T) {
	now := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)

	var gotAuth string
	var gotPath string
	var gotBody map[string]string

	polarSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode polar portal request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"id":                  "csess_polar_456",
			"customer_portal_url": "https://polar.sh/memtwig/portal?customer_session_token=tok_abc",
		})
	}))
	defer polarSrv.Close()

	store, _, billing, _, tenant, sessionTok := setupPolarTestEnv(t, polarSrv.URL, "polar_whs_test", now)

	// Without a customer ID -> 404
	reqMissing := httptest.NewRequest(http.MethodPost, "/api/v1/billing/portal", nil)
	reqMissing.Header.Set("Origin", "https://mcp.memtwig.com")
	reqMissing.AddCookie(&http.Cookie{Name: DefaultSessionCookieName, Value: sessionTok})
	recMissing := httptest.NewRecorder()
	billing.HandleCreatePortal(recMissing, reqMissing)
	if recMissing.Code != http.StatusNotFound {
		t.Fatalf("portal without customer status = %d, want 404", recMissing.Code)
	}

	// Store Polar customer ID in subscription
	if err := store.UpsertSubscription(context.Background(), Subscription{
		TenantID:             tenant.ID,
		StripeCustomerID:     "cus_polar_789",
		StripeSubscriptionID: "sub_polar_789",
		StripePriceID:        "prod_polar_personal",
		Status:               "active",
		CreatedAt:            now,
		UpdatedAt:            now,
	}); err != nil {
		t.Fatalf("UpsertSubscription: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/billing/portal", nil)
	req.Header.Set("Origin", "https://mcp.memtwig.com")
	req.AddCookie(&http.Cookie{Name: DefaultSessionCookieName, Value: sessionTok})
	rec := httptest.NewRecorder()
	billing.HandleCreatePortal(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("portal status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if gotAuth != "Bearer polar_oat_test_secret" {
		t.Fatalf("Authorization = %q", gotAuth)
	}
	if gotPath != "/v1/customer-sessions/" {
		t.Fatalf("path = %q, want /v1/customer-sessions/", gotPath)
	}
	if gotBody["customer_id"] != "cus_polar_789" {
		t.Fatalf("customer_id = %q, want cus_polar_789", gotBody["customer_id"])
	}

	var resp map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode portal response: %v", err)
	}
	if resp["url"] != "https://polar.sh/memtwig/portal?customer_session_token=tok_abc" {
		t.Fatalf("portal url = %q", resp["url"])
	}
	if resp["session_id"] != "csess_polar_456" {
		t.Fatalf("portal session_id = %q", resp["session_id"])
	}
}

func TestPolarWebhookSignatureAndLifecycle(t *testing.T) {
	now := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)
	rawSecretBytes := []byte("super-secret-polar-signing-key-32b")
	webhookSecret := "whsec_" + base64.StdEncoding.EncodeToString(rawSecretBytes)

	store, _, billing, _, tenant, _ := setupPolarTestEnv(t, "https://sandbox-api.polar.sh", webhookSecret, now)

	periodEnd := now.AddDate(0, 1, 0).Format(time.RFC3339)
	activePayload, _ := json.Marshal(map[string]any{
		"type": "subscription.active",
		"data": map[string]any{
			"id":                   "sub_polar_001",
			"status":               "active",
			"customer_id":          "cus_polar_001",
			"product_id":           "prod_polar_pro",
			"current_period_start": now.Format(time.RFC3339),
			"current_period_end":   periodEnd,
			"cancel_at_period_end": false,
			"metadata": map[string]any{
				"tenant_id": tenant.ID,
				"plan":      "pro",
			},
		},
	})

	sendWebhook := func(id string, ts int64, sig string, body []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/webhooks/polar", bytes.NewReader(body))
		if id != "" {
			req.Header.Set("webhook-id", id)
		}
		if ts != 0 {
			req.Header.Set("webhook-timestamp", strconv.FormatInt(ts, 10))
		}
		if sig != "" {
			req.Header.Set("webhook-signature", sig)
		}
		rec := httptest.NewRecorder()
		billing.HandlePolarWebhook(rec, req)
		return rec
	}

	// 1. Invalid signature -> 401
	recBadSig := sendWebhook("msg_bad_sig", now.Unix(), "v1,aW52YWxpZA==", activePayload)
	if recBadSig.Code != http.StatusUnauthorized {
		t.Fatalf("invalid signature status = %d, want 401", recBadSig.Code)
	}

	// 2. Stale timestamp (>5m old) -> 401
	staleTS := now.Add(-6 * time.Minute).Unix()
	staleSig := signStandardWebhook(t, "msg_stale", staleTS, activePayload, rawSecretBytes)
	recStale := sendWebhook("msg_stale", staleTS, staleSig, activePayload)
	if recStale.Code != http.StatusUnauthorized {
		t.Fatalf("stale timestamp status = %d, want 401", recStale.Code)
	}

	// 3. Valid Standard Webhooks signature (with multiple space-separated v1 signatures) -> activates tenant
	validSig := "v1,aW52YWxpZA== " + signStandardWebhook(t, "msg_active_1", now.Unix(), activePayload, rawSecretBytes)
	recOK := sendWebhook("msg_active_1", now.Unix(), validSig, activePayload)
	if recOK.Code != http.StatusOK {
		t.Fatalf("valid webhook status = %d, body = %s", recOK.Code, recOK.Body.String())
	}
	var okResp map[string]any
	_ = json.Unmarshal(recOK.Body.Bytes(), &okResp)
	if okResp["received"] != true || okResp["duplicate"] != false {
		t.Fatalf("unexpected okResp: %v", okResp)
	}

	gotTenant, err := store.GetTenantByID(context.Background(), tenant.ID)
	if err != nil {
		t.Fatalf("GetTenantByID: %v", err)
	}
	if gotTenant.Plan != "pro" || gotTenant.Status != "active" {
		t.Fatalf("tenant after subscription.active = (plan=%s, status=%s), want (pro, active)", gotTenant.Plan, gotTenant.Status)
	}
	gotSub, err := store.GetSubscriptionByTenant(context.Background(), tenant.ID)
	if err != nil {
		t.Fatalf("GetSubscriptionByTenant: %v", err)
	}
	if gotSub.StripeCustomerID != "cus_polar_001" || gotSub.StripeSubscriptionID != "sub_polar_001" || gotSub.StripePriceID != "prod_polar_pro" || gotSub.Status != "active" {
		t.Fatalf("unexpected stored subscription: %+v", gotSub)
	}
	if gotSub.CurrentPeriodEnd == nil || !gotSub.CurrentPeriodEnd.Equal(now.AddDate(0, 1, 0)) {
		t.Fatalf("current_period_end = %v, want %v", gotSub.CurrentPeriodEnd, now.AddDate(0, 1, 0))
	}

	// 4. Duplicate webhook-id -> idempotent 200
	recDup := sendWebhook("msg_active_1", now.Unix(), validSig, activePayload)
	if recDup.Code != http.StatusOK {
		t.Fatalf("duplicate webhook status = %d, want 200", recDup.Code)
	}
	var dupResp map[string]any
	_ = json.Unmarshal(recDup.Body.Bytes(), &dupResp)
	if dupResp["duplicate"] != true {
		t.Fatalf("expected duplicate=true, got %v", dupResp)
	}

	// 5. subscription.updated with past_due (resolved via subscription ID without metadata.tenant_id)
	pastDuePayload, _ := json.Marshal(map[string]any{
		"type": "subscription.updated",
		"data": map[string]any{
			"id":          "sub_polar_001",
			"status":      "past_due",
			"customer_id": "cus_polar_001",
			"product_id":  "prod_polar_pro",
		},
	})
	pastDueSig := signStandardWebhook(t, "msg_past_due_1", now.Unix(), pastDuePayload, rawSecretBytes)
	recPastDue := sendWebhook("msg_past_due_1", now.Unix(), pastDueSig, pastDuePayload)
	if recPastDue.Code != http.StatusOK {
		t.Fatalf("past_due webhook status = %d, body = %s", recPastDue.Code, recPastDue.Body.String())
	}
	gotSub, _ = store.GetSubscriptionByTenant(context.Background(), tenant.ID)
	if gotSub.Status != "past_due" {
		t.Fatalf("subscription status = %q, want past_due", gotSub.Status)
	}

	// 6. subscription.revoked -> updates subscription to canceled and tenant to readonly
	revokedPayload, _ := json.Marshal(map[string]any{
		"type": "subscription.revoked",
		"data": map[string]any{
			"id":          "sub_polar_001",
			"status":      "canceled",
			"customer_id": "cus_polar_001",
			"product_id":  "prod_polar_pro",
		},
	})
	revokedSig := signStandardWebhook(t, "msg_revoked_1", now.Unix(), revokedPayload, rawSecretBytes)
	recRevoked := sendWebhook("msg_revoked_1", now.Unix(), revokedSig, revokedPayload)
	if recRevoked.Code != http.StatusOK {
		t.Fatalf("revoked webhook status = %d, body = %s", recRevoked.Code, recRevoked.Body.String())
	}
	gotSub, _ = store.GetSubscriptionByTenant(context.Background(), tenant.ID)
	if gotSub.Status != "canceled" {
		t.Fatalf("subscription status after revoked = %q, want canceled", gotSub.Status)
	}
	gotTenant, _ = store.GetTenantByID(context.Background(), tenant.ID)
	if gotTenant.Plan != "readonly" || gotTenant.Status != "readonly" {
		t.Fatalf("tenant after revoked = (plan=%s, status=%s), want (readonly, readonly)", gotTenant.Plan, gotTenant.Status)
	}
}

func TestVerifyPolarWebhookSecretFormats(t *testing.T) {
	now := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)
	body := []byte(`{"type":"subscription.created","data":{}}`)
	id := "msg_fmt_1"
	ts := now.Unix()
	tsStr := strconv.FormatInt(ts, 10)

	// 1. Raw secret
	rawSecret := "my-plain-webhook-secret"
	sigRaw := signStandardWebhook(t, id, ts, body, []byte(rawSecret))
	if err := VerifyPolarWebhookSignature(body, id, tsStr, sigRaw, rawSecret, now); err != nil {
		t.Fatalf("raw secret verify failed: %v", err)
	}

	// 2. polar_whs_ signed with full secret string (Polar SDK style)
	polarSecret := "polar_whs_" + base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	sigPolarFull := signStandardWebhook(t, id, ts, body, []byte(polarSecret))
	if err := VerifyPolarWebhookSignature(body, id, tsStr, sigPolarFull, polarSecret, now); err != nil {
		t.Fatalf("polar_whs_ full-string verify failed: %v", err)
	}

	// 3. polar_whs_ signed with base64-decoded suffix (Standard Webhooks style)
	sigPolarDecoded := signStandardWebhook(t, id, ts, body, []byte("0123456789abcdef0123456789abcdef"))
	if err := VerifyPolarWebhookSignature(body, id, tsStr, sigPolarDecoded, polarSecret, now); err != nil {
		t.Fatalf("polar_whs_ base64-decoded verify failed: %v", err)
	}

	// 4. whsec_ signed with base64-decoded suffix
	whsecSecret := "whsec_" + base64.StdEncoding.EncodeToString([]byte("fedcba9876543210fedcba9876543210"))
	sigWhsec := signStandardWebhook(t, id, ts, body, []byte("fedcba9876543210fedcba9876543210"))
	if err := VerifyPolarWebhookSignature(body, id, tsStr, sigWhsec, whsecSecret, now); err != nil {
		t.Fatalf("whsec_ verify failed: %v", err)
	}
}

func TestCloudServerRegistersPolarWebhookRoute(t *testing.T) {
	now := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)
	nowFn := func() time.Time { return now }
	secret := "polar_whs_route_test_secret"
	store, sessions, billing, _, tenant, _ := setupPolarTestEnv(t, "https://sandbox-api.polar.sh", secret, now)

	key, err := ParseOrGenerateEd25519Key("")
	if err != nil {
		t.Fatalf("ParseOrGenerateEd25519Key: %v", err)
	}
	oauthSrv, err := NewOAuthServer(OAuthConfig{
		Store:       store,
		Sessions:    sessions,
		Issuer:      "https://mcp.memtwig.com",
		ResourceURL: "https://mcp.memtwig.com/mcp",
		LoginURL:    "https://mcp.memtwig.com/login",
		SigningKey:  key,
		Now:         nowFn,
	})
	if err != nil {
		t.Fatalf("NewOAuthServer: %v", err)
	}
	srv, err := NewCloudServer(ServerConfig{
		Store:    store,
		Tenants:  sessions.tenants,
		Sessions: sessions,
		OAuth:    oauthSrv,
		Billing:  billing,
		Now:      nowFn,
	})
	if err != nil {
		t.Fatalf("NewCloudServer: %v", err)
	}

	body, _ := json.Marshal(map[string]any{
		"type": "subscription.canceled",
		"data": map[string]any{
			"id":          "sub_polar_route",
			"status":      "canceled",
			"customer_id": "cus_polar_route",
			"product_id":  "prod_polar_personal",
			"metadata":    map[string]any{"tenant_id": tenant.ID},
		},
	})
	sig := signStandardWebhook(t, "msg_route_1", now.Unix(), body, []byte(secret))
	req := httptest.NewRequest(http.MethodPost, "/webhooks/polar", bytes.NewReader(body))
	req.Header.Set("webhook-id", "msg_route_1")
	req.Header.Set("webhook-timestamp", strconv.FormatInt(now.Unix(), 10))
	req.Header.Set("webhook-signature", sig)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("POST /webhooks/polar status = %d, body = %s", rec.Code, rec.Body.String())
	}
	gotTenant, err := store.GetTenantByID(context.Background(), tenant.ID)
	if err != nil {
		t.Fatalf("GetTenantByID: %v", err)
	}
	if gotTenant.Status != "readonly" {
		t.Fatalf("tenant status = %q, want readonly", gotTenant.Status)
	}
}
