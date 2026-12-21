package cloud

import (
	"context"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/memtwig/memtwig/cloud/migrations"
)

func TestRevokeAllImmediatelyInvalidatesExistingJWTs(t *testing.T) {
	ctx := context.Background()
	st := NewMemStore()
	now := time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)

	user, tenant, err := st.CreateUserWithTenant(ctx, "jwt-rev@example.com", "Revoke Test", 10, now)
	if err != nil {
		t.Fatal(err)
	}
	oauth, err := NewOAuthServer(OAuthConfig{
		Issuer:         "https://cloud.memtwig.test",
		ResourceURL:    "https://cloud.memtwig.test/mcp",
		Store:          st,
		AccessTokenTTL: time.Hour,
		Now:            func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Mint JWT before revoke-all: must authenticate cleanly.
	tokBefore, err := oauth.MintAccessToken(user.ID, tenant.ID, "mcp:read mcp:write", "")
	if err != nil {
		t.Fatal(err)
	}
	req1 := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req1.Header.Set("Authorization", "Bearer "+tokBefore)
	if _, err := oauth.Authenticate(req1); err != nil {
		t.Fatalf("expected valid JWT before revoke-all, got %v", err)
	}

	// 2. Call RevokeAllUserSessionsAndTokens: previously minted JWT must be rejected IMMEDIATELY
	// (even within its 60-minute exp window).
	if err := st.RevokeAllUserSessionsAndTokens(ctx, user.ID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := oauth.Authenticate(req1); err == nil {
		t.Fatalf("expected JWT minted before revoke-all to be rejected immediately")
	}

	// 3. Re-sign-in after revoke-all (t + 1s): fresh JWT must authenticate cleanly.
	now = now.Add(time.Second)
	tokAfter, err := oauth.MintAccessToken(user.ID, tenant.ID, "mcp:read mcp:write", "")
	if err != nil {
		t.Fatal(err)
	}
	req2 := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req2.Header.Set("Authorization", "Bearer "+tokAfter)
	if _, err := oauth.Authenticate(req2); err != nil {
		t.Fatalf("expected fresh JWT minted after revoke-all to succeed, got %v", err)
	}
	// Old JWT must still be rejected.
	if _, err := oauth.Authenticate(req1); err == nil {
		t.Fatalf("old JWT remained accepted after fresh login")
	}
}

func TestMigration008TokensRevokedBeforeEmbedded(t *testing.T) {
	b, err := fs.ReadFile(migrations.FS, "008_tokens_revoked_before.sql")
	if err != nil {
		t.Fatalf("missing embedded migration 008: %v", err)
	}
	sql := string(b)
	if !strings.Contains(sql, "tokens_revoked_before") || !strings.Contains(sql, "ALTER TABLE tenants") {
		t.Fatalf("unexpected 008 migration SQL:\n%s", sql)
	}
}
