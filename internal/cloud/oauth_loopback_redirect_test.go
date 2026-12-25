package cloud

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// Claude Code publishes a CIMD document whose loopback redirect_uris carry no port and then
// authorizes with http://localhost:<random port>/callback. RFC 8252 section 7.3 requires the
// authorization server to accept any port for loopback redirects.

// approveConsent runs authorize GET + consent POST and returns the redirect Location.
func approveConsent(t *testing.T, st *testStack, cookie *http.Cookie, clientID, redirect, challenge string) *url.URL {
	t.Helper()
	q := url.Values{
		"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {redirect},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"},
		"scope": {"mcp:read mcp:write"}, "state": {"st-1"},
	}
	req := httptest.NewRequest(http.MethodGet, "/oauth/authorize?"+q.Encode(), nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	st.server.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("authorize GET %s: want 200, got %d %s", redirect, rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `name="redirect_uri" value="`+redirect+`"`) {
		t.Fatalf("consent form must carry the full redirect_uri %s", redirect)
	}
	ru, err := url.Parse(redirect)
	if err != nil {
		t.Fatal(err)
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "form-action 'self' http://"+ru.Host+";") {
		t.Fatalf("CSP form-action must allow the requested port, got %q", csp)
	}

	var csrf *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == oauthCSRFCookieName {
			csrf = c
		}
	}
	if csrf == nil {
		t.Fatal("missing CSRF cookie")
	}
	q.Set("csrf_token", csrf.Value)
	q.Set("decision", "approve")
	req = httptest.NewRequest(http.MethodPost, "/oauth/authorize", strings.NewReader(q.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://mcp.memtwig.com")
	req.AddCookie(cookie)
	req.AddCookie(csrf)
	rec = httptest.NewRecorder()
	st.server.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("consent POST: want 302, got %d %s", rec.Code, rec.Body.String())
	}
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func exchangeCode(st *testStack, clientID, redirect, code, verifier string) *httptest.ResponseRecorder {
	form := url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "client_id": {clientID},
		"redirect_uri": {redirect}, "code_verifier": {verifier},
	}
	req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	st.server.ServeHTTP(rec, req)
	return rec
}

func TestLoopbackRedirect_CIMDRandomPortFullFlow(t *testing.T) {
	verifier := strings.Repeat("v", 50)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	for _, host := range []string{"localhost", "127.0.0.1"} {
		t.Run(host, func(t *testing.T) {
			st := newTestStack(t, 10)
			clientID := cimdTestServer(t, st, "http://localhost/callback", "http://127.0.0.1/callback")
			cookie := st.signInViaMagicLink(t, "claude-code@example.com")
			redirect := "http://" + host + ":53682/callback"

			loc := approveConsent(t, st, cookie, clientID, redirect, challenge)
			if got := loc.Scheme + "://" + loc.Host + loc.Path; got != redirect {
				t.Fatalf("redirected to %s, want %s", got, redirect)
			}
			if loc.Query().Get("state") != "st-1" {
				t.Fatalf("state lost: %s", loc)
			}
			rec := exchangeCode(st, clientID, redirect, loc.Query().Get("code"), verifier)
			if rec.Code != http.StatusOK {
				t.Fatalf("token exchange: want 200, got %d %s", rec.Code, rec.Body.String())
			}
			var tok struct {
				AccessToken string `json:"access_token"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &tok); err != nil || tok.AccessToken == "" {
				t.Fatalf("no access token: err=%v body=%s", err, rec.Body.String())
			}

			// The token endpoint stays exact: neither another port nor the registered
			// port-less URI may redeem a code. Codes are single use, so mint one per case.
			for _, wrong := range []string{"http://" + host + ":53683/callback", "http://" + host + "/callback"} {
				loc = approveConsent(t, st, cookie, clientID, redirect, challenge)
				rec = exchangeCode(st, clientID, wrong, loc.Query().Get("code"), verifier)
				if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "redirect_uri mismatch") {
					t.Fatalf("token exchange with %s: want 400 redirect_uri mismatch, got %d %s", wrong, rec.Code, rec.Body.String())
				}
			}
		})
	}
}

func TestLoopbackRedirect_AuthorizeMatching(t *testing.T) {
	cases := []struct {
		name, registered, requested string
		ok                          bool
	}{
		// Exact match keeps working.
		{"exact loopback without port", "http://localhost/callback", "http://localhost/callback", true},
		{"exact loopback with port", "http://127.0.0.1:8765/cb", "http://127.0.0.1:8765/cb", true},
		{"exact https", "https://claude.ai/api/mcp/auth_callback", "https://claude.ai/api/mcp/auth_callback", true},
		// Loopback: any port.
		{"localhost any port", "http://localhost/callback", "http://localhost:49152/callback", true},
		{"127.0.0.1 any port", "http://127.0.0.1/callback", "http://127.0.0.1:49152/callback", true},
		{"::1 any port", "http://[::1]/callback", "http://[::1]:49152/callback", true},
		{"registered with another port", "http://localhost:3000/callback", "http://localhost:49152/callback", true},
		{"registered with port, requested without", "http://localhost:3000/callback", "http://localhost/callback", true},
		{"same query", "http://localhost/callback?a=1", "http://localhost:49152/callback?a=1", true},

		{"different path", "http://localhost/callback", "http://localhost:49152/other", false},
		{"path prefix", "http://localhost/callback", "http://localhost:49152/callback/x", false},
		{"path case", "http://localhost/callback", "http://localhost:49152/Callback", false},
		{"escaped path differs", "http://localhost/a/b", "http://localhost:49152/a%2Fb", false},
		{"dot segments", "http://localhost/callback", "http://localhost:49152/x/../callback", false},
		{"added query", "http://localhost/callback", "http://localhost:49152/callback?a=1", false},
		{"different query", "http://localhost/callback?a=1", "http://localhost:49152/callback?a=2", false},
		{"empty query marker", "http://localhost/callback", "http://localhost:49152/callback?", false},
		{"localhost registered, 127.0.0.1 requested", "http://localhost/callback", "http://127.0.0.1:49152/callback", false},
		{"127.0.0.1 registered, localhost requested", "http://127.0.0.1/callback", "http://localhost:49152/callback", false},
		{"127.0.0.1 registered, ::1 requested", "http://127.0.0.1/callback", "http://[::1]:49152/callback", false},
		{"other loopback address", "http://127.0.0.1/callback", "http://127.0.0.2:49152/callback", false},
		{"https different port", "https://claude.ai/callback", "https://claude.ai:8443/callback", false},
		{"https loopback different port", "https://localhost/callback", "https://localhost:49152/callback", false},
		{"http registered, https requested", "http://localhost/callback", "https://localhost:49152/callback", false},
		{"non-loopback http different port", "http://app.example/callback", "http://app.example:49152/callback", false},
		{"loopback name as subdomain", "http://localhost/callback", "http://localhost.evil.example:49152/callback", false},
		{"userinfo pointing elsewhere", "http://localhost/callback", "http://localhost@evil.example/callback", false},
		{"userinfo host:port pointing elsewhere", "http://localhost/callback", "http://localhost:49152@evil.example/callback", false},
		{"userinfo on loopback", "http://localhost/callback", "http://user@localhost:49152/callback", false},
		{"empty userinfo", "http://localhost/callback", "http://@localhost:49152/callback", false},
		{"userinfo on registered", "http://user@localhost/callback", "http://localhost:49152/callback", false},
		{"fragment", "http://localhost/callback", "http://localhost:49152/callback#x", false},
		{"empty fragment", "http://localhost/callback", "http://localhost:49152/callback#", false},
		{"fragment on registered", "http://localhost/callback#x", "http://localhost:49152/callback", false},
		{"empty port", "http://localhost/callback", "http://localhost:/callback", false},
		{"port zero", "http://localhost/callback", "http://localhost:0/callback", false},
		{"port out of range", "http://localhost/callback", "http://localhost:65536/callback", false},
		{"port not numeric", "http://localhost/callback", "http://localhost:80a/callback", false},
		{"backslash host confusion", "http://localhost/callback", `http://localhost:49152\@evil.example/callback`, false},
	}

	st := newTestStack(t, 10)
	cookie := st.signInViaMagicLink(t, "matcher@example.com")
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// Stored non-CIMD clients avoid the per-user CIMD fetch limit.
			id := fmt.Sprintf("cli_loopback_%d", i)
			if err := st.store.UpsertOAuthClient(context.Background(), OAuthClient{
				ClientID: id, ClientName: "Loopback", RedirectURIs: []string{c.registered},
				GrantTypes: []string{"authorization_code"}, ResponseTypes: []string{"code"},
				TokenEndpointAuthMethod: "none", Scope: "mcp:read mcp:write", CreatedAt: st.now, UpdatedAt: st.now,
			}); err != nil {
				t.Fatal(err)
			}
			rec := authorizeGET(t, st, cookie, id, c.requested)
			if c.ok {
				if rec.Code != http.StatusOK {
					t.Fatalf("want 200, got %d %s", rec.Code, rec.Body.String())
				}
				return
			}
			// Assert the registration check itself refuses, not only the allowlist re-check after it.
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "does not match registered client") {
				t.Fatalf("want 400 from the registration check, got %d %s", rec.Code, rec.Body.String())
			}
		})
	}
}
