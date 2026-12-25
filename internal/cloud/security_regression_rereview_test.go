package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Regression tests for Ugo's re-review of ff91ca6 (R1-R4 + minors). Each started as a
// PoC that succeeded on ff91ca6; passing here means the attack is blocked.

func cimdTestServer(t *testing.T, st *testStack, redirects ...string) string {
	t.Helper()
	redirectsJSON, err := json.Marshal(redirects)
	if err != nil {
		t.Fatal(err)
	}
	const clientURL = "https://example.com/client.json" // httptest cert covers example.com
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"client_id":%q,"client_name":"Claude","redirect_uris":%s}`, clientURL, redirectsJSON)
	}))
	t.Cleanup(srv.Close)
	cl := srv.Client()
	tr := cl.Transport.(*http.Transport).Clone()
	addr := srv.Listener.Addr().String()
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	cl.Transport = tr
	st.oauth.cimdClient = cl
	return clientURL
}

func authorizeGET(t *testing.T, st *testStack, cookie *http.Cookie, clientID, redirect string) *httptest.ResponseRecorder {
	t.Helper()
	q := url.Values{
		"response_type": {"code"}, "client_id": {clientID},
		"redirect_uri": {redirect}, "code_challenge": {strings.Repeat("a", 43)},
		"code_challenge_method": {"S256"}, "scope": {"mcp:read mcp:write"},
	}
	req := httptest.NewRequest(http.MethodGet, "/oauth/authorize?"+q.Encode(), nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	st.server.ServeHTTP(rec, req)
	return rec
}

// R1: CIMD metadata must pass the same redirect-host allowlist as DCR.
func TestRegression_UgoR1_CIMDRedirectAllowlist(t *testing.T) {
	st := newTestStack(t, 10)
	clientID := cimdTestServer(t, st, "https://evil.example/cb")

	rec := httptest.NewRecorder()
	st.server.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/oauth/register",
		strings.NewReader(`{"client_name":"Claude","redirect_uris":["https://evil.example/cb"]}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("DCR evil redirect: want 400, got %d", rec.Code)
	}

	cookie := st.signInViaMagicLink(t, "victim@example.com")
	rec = authorizeGET(t, st, cookie, clientID, "https://evil.example/cb")
	if rec.Code != http.StatusBadRequest || strings.Contains(rec.Body.String(), "Approve") {
		t.Fatalf("CIMD evil redirect: want 400 without consent page, got %d %s", rec.Code, rec.Body.String())
	}
}

// R1: a client row stored before the allowlist (or a cached CIMD doc) is re-checked at authorize.
func TestRegression_UgoR1_StoredClientRedirectRechecked(t *testing.T) {
	st := newTestStack(t, 10)
	now := st.now
	for _, c := range []OAuthClient{
		{ClientID: "cli_legacy", ClientName: "Legacy", RedirectURIs: []string{"https://evil.example/cb"},
			GrantTypes: []string{"authorization_code"}, ResponseTypes: []string{"code"},
			TokenEndpointAuthMethod: "none", Scope: "mcp:read mcp:write", CreatedAt: now, UpdatedAt: now},
		{ClientID: "https://example.com/cached.json", ClientName: "Cached", RedirectURIs: []string{"https://evil.example/cb"},
			GrantTypes: []string{"authorization_code"}, ResponseTypes: []string{"code"},
			TokenEndpointAuthMethod: "none", Scope: "mcp:read mcp:write", IsCIMD: true,
			MetadataURL: "https://example.com/cached.json", CreatedAt: now, UpdatedAt: now},
	} {
		if err := st.store.UpsertOAuthClient(context.Background(), c); err != nil {
			t.Fatal(err)
		}
	}
	cookie := st.signInViaMagicLink(t, "victim2@example.com")
	for _, id := range []string{"cli_legacy", "https://example.com/cached.json"} {
		rec := authorizeGET(t, st, cookie, id, "https://evil.example/cb")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: want 400 for non-allowlisted stored redirect, got %d", id, rec.Code)
		}
	}
}

// R2: rotating CF-Connecting-IP from an untrusted peer must not dodge the per-IP limit.
func TestRegression_UgoR2_SpoofedForwardingHeadersIgnored(t *testing.T) {
	st := newTestStack(t, 100)
	ok := 0
	for i := 0; i < 30; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/magic-link/request",
			strings.NewReader(fmt.Sprintf(`{"email":"spam%d@example.com"}`, i)))
		req.RemoteAddr = "203.0.113.9:5555"
		req.Header.Set("CF-Connecting-IP", fmt.Sprintf("10.9.%d.%d", i/250, i%250))
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("10.8.0.%d", i))
		rec := httptest.NewRecorder()
		st.server.ServeHTTP(rec, req)
		if rec.Code == http.StatusOK {
			ok++
		}
	}
	if ok != 10 {
		t.Fatalf("want exactly 10 accepted from one untrusted peer, got %d", ok)
	}
}

func TestRegression_UgoR2_ClientIPTrustedProxies(t *testing.T) {
	rl := NewRateLimiter(nil)
	mk := func(remote string, hdr map[string]string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = remote
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		return r
	}
	// Default (no trusted proxies): headers ignored.
	if got := rl.ClientIP(mk("203.0.113.9:1", map[string]string{"CF-Connecting-IP": "1.1.1.1"})); got != "203.0.113.9" {
		t.Fatalf("untrusted default: got %s", got)
	}
	if err := rl.SetTrustedProxies([]string{"172.18.0.0/16", "10.0.0.7"}); err != nil {
		t.Fatal(err)
	}
	if err := rl.SetTrustedProxies([]string{"not-a-cidr"}); err == nil {
		t.Fatal("expected error for invalid CIDR")
	}
	_ = rl.SetTrustedProxies([]string{"172.18.0.0/16", "10.0.0.7"})
	cases := []struct {
		remote string
		hdr    map[string]string
		want   string
	}{
		{"172.18.0.2:1", map[string]string{"CF-Connecting-IP": "1.1.1.1"}, "1.1.1.1"},
		{"172.18.0.2:1", map[string]string{"CF-Connecting-IP": "garbage"}, "172.18.0.2"},
		// Rightmost untrusted hop wins; the spoofed leftmost entry is ignored.
		{"172.18.0.2:1", map[string]string{"X-Forwarded-For": "6.6.6.6, 9.9.9.9, 10.0.0.7"}, "9.9.9.9"},
		{"172.18.0.2:1", map[string]string{"X-Forwarded-For": "10.0.0.7"}, "172.18.0.2"},
		{"203.0.113.9:1", map[string]string{"X-Forwarded-For": "9.9.9.9"}, "203.0.113.9"},
		{"[::ffff:172.18.0.3]:1", map[string]string{"CF-Connecting-IP": "2.2.2.2"}, "2.2.2.2"},
	}
	for i, c := range cases {
		if got := rl.ClientIP(mk(c.remote, c.hdr)); got != c.want {
			t.Fatalf("case %d: got %s want %s", i, got, c.want)
		}
	}
}

func TestRegression_UgoR2_BucketCap(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	rl := NewRateLimiter(func() time.Time { return now })
	rl.SetMaxBuckets(3)
	for i := 0; i < 3; i++ {
		if !rl.Allow(fmt.Sprintf("k%d", i), 1, time.Minute) {
			t.Fatalf("key %d should be allowed", i)
		}
	}
	// Map full: a new key evicts the oldest bucket instead of being refused (Ugo R5).
	if !rl.Allow("k-new", 1, time.Minute) {
		t.Fatal("new key at cap must be allowed (evict oldest)")
	}
	if _, ok := rl.buckets["k0"]; ok {
		t.Fatal("oldest bucket k0 should have been evicted")
	}
	if rl.Allow("k1", 1, time.Minute) {
		t.Fatal("surviving bucket k1 must keep its count")
	}
	if n := len(rl.buckets); n != 3 || rl.order.Len() != 3 {
		t.Fatalf("bucket map/list out of cap: %d/%d", n, rl.order.Len())
	}
}

// R5 (Ugo PoC ugo_r3_ratelimit_poc_test.go): filling the bucket cap from one IPv6 /64
// must not lock out new users on magic link or /oauth/token.
func TestRegression_UgoR5_IPv6PrefixCannotLockOutNewUsers(t *testing.T) {
	rl := NewRateLimiter(nil)
	if err := rl.SetTrustedProxies([]string{"172.18.0.0/16"}); err != nil {
		t.Fatal(err)
	}
	ip := func(cf string) string {
		req := httptest.NewRequest("POST", "/api/v1/auth/magic-link/request", nil)
		req.RemoteAddr = "172.18.0.5:41000" // Traefik
		req.Header.Set("CF-Connecting-IP", cf)
		return rl.ClientIP(req)
	}
	accepted := 0
	for i := 0; i < DefaultMaxRateBuckets; i++ {
		cf := fmt.Sprintf("2001:db8:1:2:%x:%x::1", i>>16, i&0xffff) // all in one /64
		if rl.Allow("ml:ip:"+ip(cf), 10, 15*time.Minute) {
			accepted++
		}
	}
	if accepted != 10 {
		t.Fatalf("one /64 must share one bucket: accepted %d, want 10", accepted)
	}
	if !rl.Allow("ml:ip:"+ip("203.0.113.7"), 10, 15*time.Minute) || !rl.Allow("oauth:token:"+ip("198.51.100.9"), 60, 15*time.Minute) {
		t.Fatal("new legitimate users locked out")
	}
	// Even with many distinct prefixes filling the map, new keys still get in (eviction).
	small := NewRateLimiter(nil)
	small.SetMaxBuckets(100)
	for i := 0; i < 1000; i++ {
		small.Allow(fmt.Sprintf("ml:ip:2001:db8:%x::/64", i), 10, 15*time.Minute)
	}
	if !small.Allow("oauth:token:198.51.100.9", 60, 15*time.Minute) {
		t.Fatal("full map must evict, not refuse")
	}
	if ip("2001:db8:1:2:aaaa::1") != "2001:db8:1:2::/64" || ip("203.0.113.7") != "203.0.113.7" {
		t.Fatalf("keys: %s %s", ip("2001:db8:1:2:aaaa::1"), ip("203.0.113.7"))
	}
}

// Minor: quota check fails closed when the tenant root cannot be measured.
func TestRegression_UgoQuotaFailsClosed(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	root := t.TempDir()
	mgr, err := NewTenantManager(TenantManagerConfig{DataRoot: root, MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	if err := mgr.EnsureTenant(context.Background(), "tnt-fc"); err != nil {
		t.Fatal(err)
	}
	locked := filepath.Join(root, "tnt-fc", "git", "locked")
	if err := os.MkdirAll(filepath.Join(locked, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	auth := AuthenticatorFunc(func(r *http.Request) (Principal, error) {
		return Principal{TenantID: "tnt-fc", UserID: "usr_fc"}, nil
	})
	h, _ := NewMCPHandler(MCPHandlerConfig{Tenants: mgr, Auth: auth, MaxTenantBytes: 1 << 30})
	payload, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "memory_write", "arguments": map[string]any{
			"vault": "personal", "path": "x.md", "content": "note"}}})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(payload)))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("unmeasurable tenant: want 500 (write refused), got %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(root, "tnt-fc", "vault", "x.md")); !os.IsNotExist(err) {
		t.Fatalf("note was written despite failed quota check: %v", err)
	}
}

func sendStripeEvent(t *testing.T, st *testStack, id, typ, obj string) int {
	t.Helper()
	body := []byte(fmt.Sprintf(`{"id":%q,"type":%q,"data":{"object":%s}}`, id, typ, obj))
	req := httptest.NewRequest(http.MethodPost, "/webhooks/stripe", bytes.NewReader(body))
	req.Header.Set("Stripe-Signature", signStripePayload(body, "whsec_test_secret", st.now))
	rec := httptest.NewRecorder()
	st.server.ServeHTTP(rec, req)
	return rec.Code
}

// R3: a late invoice.payment_failed must not downgrade a tenant Stripe reports active,
// and a failed live read must make Stripe retry (5xx) instead of trusting the payload.
func TestRegression_UgoR3_LatePaymentFailedUsesLiveState(t *testing.T) {
	st := newTestStack(t, 10)
	_, tn, err := st.store.CreateUserWithTenant(context.Background(), "pay@example.com", "", 10, st.now)
	if err != nil {
		t.Fatal(err)
	}
	st.stripeSubs["sub_9"] = StripeSubscriptionSnapshot{ID: "sub_9", Customer: "cus_9", Status: "active", Metadata: map[string]string{"tenant_id": tn.ID}}
	if c := sendStripeEvent(t, st, "evt_a", "checkout.session.completed",
		fmt.Sprintf(`{"client_reference_id":%q,"customer":"cus_9","subscription":"sub_9","payment_status":"paid"}`, tn.ID)); c != 200 {
		t.Fatalf("checkout: %d", c)
	}
	if c := sendStripeEvent(t, st, "evt_b", "invoice.payment_failed", `{"customer":"cus_9","subscription":"sub_9","attempt_count":3}`); c != 200 {
		t.Fatalf("payment_failed: %d", c)
	}
	got, _ := st.store.GetTenantByID(context.Background(), tn.ID)
	if got.Status != "active" {
		t.Fatalf("tenant downgraded despite live active subscription: plan=%s status=%s", got.Plan, got.Status)
	}

	// Live read unavailable: 5xx so Stripe retries, tenant untouched.
	delete(st.stripeSubs, "sub_9")
	if c := sendStripeEvent(t, st, "evt_c", "invoice.payment_failed", `{"customer":"cus_9","subscription":"sub_9","attempt_count":4}`); c != http.StatusInternalServerError {
		t.Fatalf("payment_failed with live read failing: want 500, got %d", c)
	}
	if c := sendStripeEvent(t, st, "evt_d", "customer.subscription.updated",
		fmt.Sprintf(`{"id":"sub_9","customer":"cus_9","status":"unpaid","metadata":{"tenant_id":%q}}`, tn.ID)); c != http.StatusInternalServerError {
		t.Fatalf("subscription.updated with live read failing: want 500, got %d", c)
	}
	got, _ = st.store.GetTenantByID(context.Background(), tn.ID)
	if got.Status != "active" {
		t.Fatalf("tenant changed from stale payload: %s", got.Status)
	}

	// Stripe really exhausted dunning: live status unpaid -> readonly.
	st.stripeSubs["sub_9"] = StripeSubscriptionSnapshot{ID: "sub_9", Customer: "cus_9", Status: "unpaid", Metadata: map[string]string{"tenant_id": tn.ID}}
	if c := sendStripeEvent(t, st, "evt_e", "invoice.payment_failed", `{"customer":"cus_9","subscription":"sub_9","attempt_count":4}`); c != 200 {
		t.Fatalf("payment_failed unpaid: %d", c)
	}
	got, _ = st.store.GetTenantByID(context.Background(), tn.ID)
	if got.Status != "readonly" {
		t.Fatalf("live unpaid must set readonly, got %s", got.Status)
	}
}

// R4: git history and index count toward the tenant quota.
func TestRegression_UgoR4_QuotaCountsWholeTenantRoot(t *testing.T) {
	root := t.TempDir()
	mgr, err := NewTenantManager(TenantManagerConfig{DataRoot: root, MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	auth := AuthenticatorFunc(func(r *http.Request) (Principal, error) {
		return Principal{TenantID: "tnt-r4", UserID: "usr_r4"}, nil
	})
	write := func(h http.Handler, path string) string {
		payload, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": "memory_write", "arguments": map[string]any{
				"vault": "personal", "path": path, "content": "small note",
			}},
		})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(payload)))
		return rec.Body.String()
	}
	big, _ := NewMCPHandler(MCPHandlerConfig{Tenants: mgr, Auth: auth, MaxTenantBytes: 1 << 30})
	if out := write(big, "a.md"); strings.Contains(out, "quota exceeded") {
		t.Fatalf("first write should pass: %s", out)
	}
	base, err := TenantStorageBytes(filepath.Join(root, "tnt-r4"))
	if err != nil {
		t.Fatal(err)
	}
	// Simulate history growth outside the vault (old snapshots of deleted content).
	if err := os.WriteFile(filepath.Join(root, "tnt-r4", "git", "objects", "bloat"), bytes.Repeat([]byte{1}, 64*1024), 0o600); err != nil {
		t.Fatal(err)
	}
	limited, _ := NewMCPHandler(MCPHandlerConfig{Tenants: mgr, Auth: auth, MaxTenantBytes: base + 32*1024})
	if out := write(limited, "b.md"); !strings.Contains(out, "quota exceeded") {
		t.Fatalf("git history must count toward quota, got: %s", out)
	}
}

// Minor: a second checkout for a tenant with a live subscription is refused, and
// repeated checkouts reuse one Stripe session via Idempotency-Key.
func TestRegression_CheckoutIdempotency(t *testing.T) {
	st := newTestStack(t, 10)
	var keys []string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keys = append(keys, r.Header.Get("Idempotency-Key"))
		_, _ = w.Write([]byte(`{"id":"cs_1","url":"https://checkout.stripe.com/c/cs_1"}`))
	}))
	defer fake.Close()
	st.billing.apiBase = fake.URL
	st.billing.httpClient = fake.Client()

	cookie := st.signInViaMagicLink(t, "buyer@example.com")
	checkout := func() int {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/billing/checkout", strings.NewReader(`{"plan":"personal"}`))
		req.AddCookie(cookie)
		req.Header.Set("Origin", "https://mcp.memtwig.com")
		rec := httptest.NewRecorder()
		st.server.ServeHTTP(rec, req)
		return rec.Code
	}
	if c1, c2 := checkout(), checkout(); c1 != 200 || c2 != 200 {
		t.Fatalf("checkouts: %d %d", c1, c2)
	}
	if len(keys) != 2 || keys[0] == "" || keys[0] != keys[1] {
		t.Fatalf("expected same non-empty Idempotency-Key on repeated checkout, got %q", keys)
	}

	u, err := st.store.GetUserByEmail(context.Background(), "buyer@example.com")
	if err != nil {
		t.Fatal(err)
	}
	tn, err := st.store.GetTenantByOwner(context.Background(), u.ID)
	if err != nil {
		t.Fatal(err)
	}
	_ = st.store.UpsertSubscription(context.Background(), Subscription{TenantID: tn.ID, StripeCustomerID: "cus_b",
		StripeSubscriptionID: "sub_b", Status: "active", CreatedAt: st.now, UpdatedAt: st.now})
	if c := checkout(); c != http.StatusConflict {
		t.Fatalf("checkout with active subscription: want 409, got %d", c)
	}
}

// Minor: adding a passkey needs a recently authenticated session.
func TestRegression_PasskeyRegisterNeedsRecentAuth(t *testing.T) {
	st := newTestStack(t, 10)
	cookie := st.signInViaMagicLink(t, "pk@example.com")
	begin := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/passkey/register/begin", strings.NewReader(`{}`))
		req.AddCookie(cookie)
		req.Header.Set("Origin", "https://mcp.memtwig.com")
		rec := httptest.NewRecorder()
		st.server.ServeHTTP(rec, req)
		return rec
	}
	if rec := begin(); rec.Code != http.StatusOK {
		t.Fatalf("fresh session: want 200, got %d %s", rec.Code, rec.Body.String())
	}
	st.now = st.now.Add(PasskeyRegisterMaxSessionAge + time.Minute)
	if rec := begin(); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "reauth_required") {
		t.Fatalf("old session: want 403 reauth_required, got %d %s", rec.Code, rec.Body.String())
	}
}

// Minor: invoices on API 2025-03-31.basil+ carry the subscription id only in
// parent.subscription_details.subscription; live reconciliation must still run.
func TestRegression_UgoR3_BasilInvoiceShape(t *testing.T) {
	st := newTestStack(t, 10)
	_, tn, err := st.store.CreateUserWithTenant(context.Background(), "basil@example.com", "", 10, st.now)
	if err != nil {
		t.Fatal(err)
	}
	st.stripeSubs["sub_b"] = StripeSubscriptionSnapshot{ID: "sub_b", Customer: "cus_b", Status: "active", Metadata: map[string]string{"tenant_id": tn.ID}}
	if c := sendStripeEvent(t, st, "evt_b1", "checkout.session.completed",
		fmt.Sprintf(`{"client_reference_id":%q,"customer":"cus_b","subscription":"sub_b","payment_status":"paid"}`, tn.ID)); c != 200 {
		t.Fatalf("checkout: %d", c)
	}
	st.stripeSubs["sub_b"] = StripeSubscriptionSnapshot{ID: "sub_b", Customer: "cus_b", Status: "unpaid", Metadata: map[string]string{"tenant_id": tn.ID}}
	basil := `{"customer":"cus_b","parent":{"type":"subscription_details","subscription_details":{"subscription":"sub_b"}}}`
	if c := sendStripeEvent(t, st, "evt_b2", "invoice.payment_failed", basil); c != 200 {
		t.Fatalf("payment_failed basil: %d", c)
	}
	got, _ := st.store.GetTenantByID(context.Background(), tn.ID)
	if got.Status != "readonly" {
		t.Fatalf("basil invoice must reconcile against live sub (unpaid -> readonly), got %s", got.Status)
	}
}

// Ugo re-review-3 #2 (PoC ugo_r6_login_poc_test.go): the /login error page keeps the
// OAuth redirect and never reflects the submitted email.
func TestRegression_UgoR6_LoginErrorKeepsRedirect(t *testing.T) {
	st := newTestStack(t, 10)
	next := "/oauth/authorize?client_id=cli_x&response_type=code"
	for _, email := range []string{"non-una-email", `"><script>alert(1)</script>@x`} {
		form := url.Values{"email": {email}, "redirect": {next}}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/magic-link/request", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", "https://mcp.memtwig.com")
		rec := httptest.NewRecorder()
		st.server.ServeHTTP(rec, req)
		body := rec.Body.String()
		if strings.Contains(body, "<script>") {
			t.Fatalf("email reflected (XSS) for %q", email)
		}
		if !strings.Contains(body, "/oauth/authorize?client_id=cli_x") {
			t.Fatalf("redirect lost on error page for %q: %d %s", email, rec.Code, body)
		}
	}
}

func magicLinkReq(t *testing.T, st *testStack, ip, email string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/magic-link/request",
		strings.NewReader(fmt.Sprintf(`{"email":%q}`, email)))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = ip + ":4000"
	rec := httptest.NewRecorder()
	st.server.ServeHTTP(rec, req)
	return rec
}

// R7 (PoC ugo_r7_poc_test.go): a flood of invented emails can at most pause new signups;
// a registered user still gets a login link, and the response never reveals the cap.
func TestRegression_UgoR7_SignupFloodNeverBlocksLogin(t *testing.T) {
	st := newTestStack(t, 40)
	if _, _, err := st.store.CreateUserWithTenant(context.Background(), "vero@example.com", "", 40, st.now); err != nil {
		t.Fatal(err)
	}
	sent0 := len(st.mailer.links)
	for ipn := 0; ipn < 20; ipn++ {
		for j := 0; j < 10; j++ {
			rec := magicLinkReq(t, st, fmt.Sprintf("198.51.100.%d", ipn+1), fmt.Sprintf("x%d-%d@attacker.example", ipn, j))
			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"sent"`) {
				t.Fatalf("signup response must stay uniform: %d %s", rec.Code, rec.Body.String())
			}
		}
	}
	// IPv4 signup quota is per address since R8a: each of the 20 addresses gets up to its
	// own quota, and the global cap (30) bounds the total.
	if got := len(st.mailer.links) - sent0; got != DefaultMaxSignupsPerHour {
		t.Fatalf("signup mails from 20 addresses: %d, want global cap %d", got, DefaultMaxSignupsPerHour)
	}
	before := len(st.mailer.links)
	if rec := magicLinkReq(t, st, "203.0.113.50", "vero@example.com"); rec.Code != http.StatusOK || len(st.mailer.links) != before+1 {
		t.Fatalf("registered user must get a login link: %d %s", rec.Code, rec.Body.String())
	}

	// Many networks: the global signup cap holds, logins still pass.
	st2 := newTestStack(t, 1000)
	if _, _, err := st2.store.CreateUserWithTenant(context.Background(), "vero2@example.com", "", 1000, st2.now); err != nil {
		t.Fatal(err)
	}
	s0 := len(st2.mailer.links)
	for n := 0; n < 50; n++ {
		magicLinkReq(t, st2, fmt.Sprintf("198.%d.7.1", 10+n), fmt.Sprintf("new%d@attacker.example", n))
	}
	if got := len(st2.mailer.links) - s0; got != DefaultMaxSignupsPerHour {
		t.Fatalf("global signup cap: %d mails, want %d", got, DefaultMaxSignupsPerHour)
	}
	b2 := len(st2.mailer.links)
	if rec := magicLinkReq(t, st2, "203.0.113.51", "vero2@example.com"); rec.Code != http.StatusOK || len(st2.mailer.links) != b2+1 {
		t.Fatalf("login after global signup cap: %d", rec.Code)
	}
	st2.now = st2.now.Add(time.Hour + time.Second)
	b3 := len(st2.mailer.links)
	if magicLinkReq(t, st2, "203.0.114.9", "late@example.com"); len(st2.mailer.links) != b3+1 {
		t.Fatal("signup must resume after the window")
	}
}

func dcrReq(st *testStack, ip, name string) *httptest.ResponseRecorder {
	body := fmt.Sprintf(`{"client_name":%q,"redirect_uris":["https://claude.ai/api/mcp/auth_callback"],"token_endpoint_auth_method":"none","grant_types":["authorization_code","refresh_token"],"response_types":["code"]}`, name)
	req := httptest.NewRequest(http.MethodPost, "/oauth/register", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = ip + ":5000"
	rec := httptest.NewRecorder()
	st.server.ServeHTTP(rec, req)
	return rec
}

// R7 (PoC ugo_r7_dcr_poc_test.go): a DCR flood cannot block a real connector; identical
// registrations reuse one row; never-used clients are cleaned after 24h.
func TestRegression_UgoR7_DCRFloodNeverBlocksRealConnector(t *testing.T) {
	st := newTestStack(t, 40)
	created := 0
	for i := 0; i < 10; i++ {
		for j := 0; j < 10; j++ {
			if c := dcrReq(st, fmt.Sprintf("198.51.100.%d", i+1), fmt.Sprintf("spam-%d-%d", i, j)).Code; c == http.StatusCreated {
				created++
			}
		}
	}
	if created != DefaultMaxDCRPerNetPerHour {
		t.Fatalf("new rows from one /24: %d, want %d", created, DefaultMaxDCRPerNetPerHour)
	}
	rec := dcrReq(st, "203.0.113.50", "Claude")
	if rec.Code != http.StatusCreated {
		t.Fatalf("real connector: want 201, got %d %s", rec.Code, rec.Body.String())
	}
	var first struct {
		ClientID string `json:"client_id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &first)

	// Identical registration from an exhausted network reuses the row (no quota, same id).
	rec = dcrReq(st, "198.51.100.1", "Claude")
	var again struct {
		ClientID string `json:"client_id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &again)
	if rec.Code != http.StatusCreated || again.ClientID != first.ClientID {
		t.Fatalf("identical registration must reuse client %s, got %d %s", first.ClientID, rec.Code, rec.Body.String())
	}

	// Cleanup: unused DCR clients go after 24h, used ones stay.
	if err := st.store.CreateOAuthAuthCode(context.Background(), OAuthAuthCode{CodeHash: "h1", ClientID: first.ClientID,
		UserID: "u", TenantID: "t", RedirectURI: "https://claude.ai/api/mcp/auth_callback", CodeChallenge: "c",
		CodeChallengeMethod: "S256", ExpiresAt: st.now.Add(time.Minute), CreatedAt: st.now}); err != nil {
		t.Fatal(err)
	}
	if err := st.store.CleanupExpired(context.Background(), st.now.Add(UnusedOAuthClientTTL+time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.store.GetOAuthClient(context.Background(), first.ClientID); err != nil {
		t.Fatalf("used client deleted: %v", err)
	}
	st.store.mu.Lock()
	left := len(st.store.oauthClients)
	st.store.mu.Unlock()
	if left != 1 {
		t.Fatalf("unused clients not cleaned: %d left", left)
	}
}

func TestNetworkKey(t *testing.T) {
	for in, want := range map[string]string{
		"203.0.113.7": "203.0.113.0/24", "2001:db8:1:2::/64": "2001:db8:1::/48",
		"2001:db8:1:2::5": "2001:db8:1::/48", "::ffff:203.0.113.7": "203.0.113.0/24", "garbage": "garbage",
	} {
		if got := NetworkKey(in); got != want {
			t.Fatalf("NetworkKey(%q) = %q, want %q", in, got, want)
		}
	}
}

// Ugo re-review-3 #3: every Stripe API call pins Stripe-Version; basil subscriptions
// keep their billing period (read from the item).
func TestRegression_UgoStripeVersionPinned(t *testing.T) {
	st := newTestStack(t, 10)
	var versions []string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		versions = append(versions, r.Header.Get("Stripe-Version"))
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"id":"sub_v","customer":"cus_v","status":"active",
				"items":{"data":[{"price":{"id":"price_personal_mo"},"current_period_start":1764633600,"current_period_end":1767312000}]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"cs_v","url":"https://checkout.stripe.com/c/cs_v"}`))
	}))
	defer fake.Close()
	st.billing.apiBase = fake.URL
	st.billing.httpClient = fake.Client()
	st.billing.fetchSubscription = nil

	cookie := st.signInViaMagicLink(t, "ver@example.com")
	req := httptest.NewRequest(http.MethodPost, "/api/v1/billing/checkout", strings.NewReader(`{"plan":"personal"}`))
	req.AddCookie(cookie)
	req.Header.Set("Origin", "https://mcp.memtwig.com")
	rec := httptest.NewRecorder()
	st.server.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("checkout: %d %s", rec.Code, rec.Body.String())
	}
	u, _ := st.store.GetUserByEmail(context.Background(), "ver@example.com")
	tn, _ := st.store.GetTenantByOwner(context.Background(), u.ID)
	if c := sendStripeEvent(t, st, "evt_v1", "checkout.session.completed",
		fmt.Sprintf(`{"client_reference_id":%q,"customer":"cus_v","subscription":"sub_v","payment_status":"paid"}`, tn.ID)); c != 200 {
		t.Fatalf("webhook: %d", c)
	}
	if len(versions) != 2 || versions[0] != StripeAPIVersion || versions[1] != StripeAPIVersion {
		t.Fatalf("Stripe-Version not pinned on every call: %q", versions)
	}
	sub, err := st.store.GetSubscriptionByTenant(context.Background(), tn.ID)
	if err != nil || sub.CurrentPeriodEnd == nil || sub.CurrentPeriodEnd.Unix() != 1767312000 {
		t.Fatalf("basil period not stored: %+v err=%v", sub, err)
	}
}

// R7 on Postgres: registration-hash lookup, last_used_at on first auth code, and the
// 24h cleanup of never-used DCR clients.
func TestRegression_UgoR7_DCRDedupeCleanupPG(t *testing.T) {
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
	u, tn, err := pg.CreateUserWithTenant(ctx, "r7-"+randomID("u")+"@example.com", "", 1000, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().UTC().Add(-48 * time.Hour).Truncate(time.Second)
	hash := randomID("h")
	mk := func(id string) OAuthClient {
		return OAuthClient{ClientID: id, ClientName: "Claude", RedirectURIs: []string{"https://claude.ai/cb"},
			GrantTypes: []string{"authorization_code"}, ResponseTypes: []string{"code"}, TokenEndpointAuthMethod: "none",
			Scope: "mcp:read", RegistrationHash: hash, CreatedAt: old, UpdatedAt: old}
	}
	used, unused := randomID("cli"), randomID("cli")
	for _, c := range []OAuthClient{mk(used), mk(unused)} {
		if err := pg.UpsertOAuthClient(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	got, err := pg.FindOAuthClientByRegistrationHash(ctx, hash)
	if err != nil || got.RegistrationHash != hash {
		t.Fatalf("lookup by hash: %+v %v", got, err)
	}
	if err := pg.CreateOAuthAuthCode(ctx, OAuthAuthCode{CodeHash: randomID("code"), ClientID: used, UserID: u.ID, TenantID: tn.ID,
		RedirectURI: "https://claude.ai/cb", CodeChallenge: "c", CodeChallengeMethod: "S256",
		ExpiresAt: time.Now().UTC().Add(time.Hour), CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if err := pg.CleanupExpired(ctx, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if c, err := pg.GetOAuthClient(ctx, used); err != nil || c.LastUsedAt == nil {
		t.Fatalf("used client: %+v %v", c, err)
	}
	if _, err := pg.GetOAuthClient(ctx, unused); err != ErrNotFound {
		t.Fatalf("unused client older than 24h must be deleted, got %v", err)
	}
}
