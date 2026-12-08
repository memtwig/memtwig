package cloud

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Connector hosts that send a browser-style Origin must pass the /mcp Origin check
// (otherwise a valid bearer token still gets 403 origin_not_allowed before auth).
func TestMCPOriginAllowlist(t *testing.T) {
	mgr, err := NewTenantManager(TenantManagerConfig{DataRoot: t.TempDir(), MaxOpen: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	auth := AuthenticatorFunc(func(r *http.Request) (Principal, error) { return Principal{}, ErrUnauthorized })
	h, err := NewMCPHandler(MCPHandlerConfig{Tenants: mgr, Auth: auth})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		origin string
		want   int
	}{
		{"", http.StatusUnauthorized},
		{"https://agent.meta.ai", http.StatusUnauthorized},
		{"https://claude.ai", http.StatusUnauthorized},
		{"http://agent.meta.ai", http.StatusForbidden},
		{"https://evil.example.com", http.StatusForbidden},
	}
	for _, c := range cases {
		req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		if c.origin != "" {
			req.Header.Set("Origin", c.origin)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != c.want {
			t.Errorf("Origin %q: got %d, want %d", c.origin, rec.Code, c.want)
		}
	}
}
