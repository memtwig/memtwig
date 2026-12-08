package cloud

import (
	"testing"
)

func TestValidateAllowedRedirectURI_GoogleGeminiHosts(t *testing.T) {
	st := newTestStack(t, 10)

	allowed := []string{
		"https://oauth-redirect.googleusercontent.com/r/memtwig",
		"https://oauth-redirect-sandbox.googleusercontent.com/r/memtwig",
		"https://oauth-redirect-test.googleusercontent.com/r/memtwig",
		"https://oauth-redirect-staging.googleusercontent.com/r/memtwig",
		"https://oauth-redirect-eval.googleusercontent.com/r/memtwig",
		"https://oauth-redirect-foo.googleusercontent.com/r/memtwig",
		"https://oauth-redirect.google.com/r/memtwig",
		"https://oauth-redirect-sandbox.google.com/r/memtwig",
		"https://oauth-redirect-foo.google.com/r/memtwig",
		"https://gemini.google.com/oauth/callback",
		"https://vertexaisearch.cloud.google.com/oauth-redirect",
	}
	for _, raw := range allowed {
		if err := st.oauth.ValidateAllowedRedirectURI(raw); err != nil {
			t.Errorf("expected %q to be allowed, got error: %v", raw, err)
		}
	}

	rejected := []string{
		"https://evil.googleusercontent.com/cb",
		"https://evil.google.com/cb",
		"https://evil.com/cb",
		"https://oauth-redirect-.googleusercontent.com/cb",
		"https://oauth-redirect-.google.com/cb",
		"https://oauth-redirect-foo.bar.googleusercontent.com/cb",
		"https://oauth-redirect-foo.bar.google.com/cb",
		"https://sub.oauth-redirect-foo.googleusercontent.com/cb",
		"https://oauth-redirect-foo.googleusercontent.com.evil.com/cb",
		"http://oauth-redirect-test.googleusercontent.com/cb",
	}
	for _, raw := range rejected {
		if err := st.oauth.ValidateAllowedRedirectURI(raw); err == nil {
			t.Errorf("expected %q to be rejected, got nil", raw)
		}
	}
}

func TestValidateAllowedRedirectURI_WildcardRequiresGoogleAllowlistEntry(t *testing.T) {
	st := newTestStack(t, 10)
	oauthSrv, err := NewOAuthServer(OAuthConfig{
		Store:                st.store,
		AllowedRedirectHosts: []string{"claude.ai"},
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := oauthSrv.ValidateAllowedRedirectURI("https://claude.ai/api/mcp/auth_callback"); err != nil {
		t.Fatalf("expected claude.ai to be allowed: %v", err)
	}
	if err := oauthSrv.ValidateAllowedRedirectURI("https://oauth-redirect-foo.googleusercontent.com/r/memtwig"); err == nil {
		t.Fatal("expected oauth-redirect-foo.googleusercontent.com to be rejected when oauth-redirect.googleusercontent.com is not allowlisted")
	}
	if err := oauthSrv.ValidateAllowedRedirectURI("https://oauth-redirect-foo.google.com/r/memtwig"); err == nil {
		t.Fatal("expected oauth-redirect-foo.google.com to be rejected when oauth-redirect.googleusercontent.com is not allowlisted")
	}
}
