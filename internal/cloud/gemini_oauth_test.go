package cloud

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestGeminiOAuthRedirectHosts_DCRAndAuthorize(t *testing.T) {
	st := newTestStack(t, 10)
	ctx := context.Background()

	geminiRedirects := []string{
		"https://oauth-redirect.googleusercontent.com/r/memtwig-test",
		"https://oauth-redirect-sandbox.googleusercontent.com/r/memtwig-test",
		"https://vertexaisearch.cloud.google.com/oauth-redirect",
	}

	payload, err := json.Marshal(map[string]any{
		"client_name":                "Gemini",
		"redirect_uris":              geminiRedirects,
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
	})
	if err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	st.server.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/oauth/register", strings.NewReader(string(payload))))
	if rec.Code != http.StatusCreated {
		t.Fatalf("Gemini DCR failed: %d %s", rec.Code, rec.Body.String())
	}

	var dcr struct {
		ClientID     string   `json:"client_id"`
		RedirectURIs []string `json:"redirect_uris"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &dcr); err != nil {
		t.Fatalf("decode DCR response: %v", err)
	}
	if dcr.ClientID == "" {
		t.Fatal("expected non-empty client_id")
	}
	if len(dcr.RedirectURIs) != len(geminiRedirects) {
		t.Fatalf("got %d redirect_uris, want %d", len(dcr.RedirectURIs), len(geminiRedirects))
	}

	u, tenant, err := st.store.CreateUserWithTenant(ctx, "gemini@example.com", "Gemini", DefaultMaxTenants, st.now)
	if err != nil {
		t.Fatal(err)
	}
	sessRec := httptest.NewRecorder()
	if _, _, err := st.sessions.CreateSession(ctx, sessRec, u.ID, tenant.ID); err != nil {
		t.Fatal(err)
	}
	sessCookie := sessRec.Result().Cookies()[0]

	for _, redir := range geminiRedirects {
		q := url.Values{
			"response_type":         {"code"},
			"client_id":             {dcr.ClientID},
			"redirect_uri":          {redir},
			"scope":                 {"mcp:read mcp:write"},
			"state":                 {"gem-state"},
			"resource":              {"https://mcp.memtwig.com/mcp"},
			"code_challenge":        {"E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"},
			"code_challenge_method": {"S256"},
		}
		req := httptest.NewRequest(http.MethodGet, "/oauth/authorize?"+q.Encode(), nil)
		req.AddCookie(sessCookie)
		arec := httptest.NewRecorder()
		st.server.ServeHTTP(arec, req)
		if arec.Code != http.StatusOK {
			t.Fatalf("authorize for %s: got %d %s", redir, arec.Code, arec.Body.String())
		}
		ru, _ := url.Parse(redir)
		wantCSP := "form-action 'self' https://" + ru.Host + " https://*.google.com https://*.googleusercontent.com;"
		if csp := arec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, wantCSP) {
			t.Fatalf("authorize CSP for %s = %q, want %q", redir, csp, wantCSP)
		}
	}

	// Unlisted googleusercontent subdomain must still be rejected.
	badRec := httptest.NewRecorder()
	st.server.ServeHTTP(badRec, httptest.NewRequest(http.MethodPost, "/oauth/register",
		strings.NewReader(`{"client_name":"Evil","redirect_uris":["https://evil.googleusercontent.com/cb"]}`)))
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unlisted googleusercontent host, got %d %s", badRec.Code, badRec.Body.String())
	}
}
