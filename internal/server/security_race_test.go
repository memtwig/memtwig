package server

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/memtwig/memtwig/internal/config"
)

func TestCrossOriginCSRFBlockedOnLocalServer(t *testing.T) {
	srv := &Server{Cfg: config.Default()}
	h := srv.Handler()

	// Evil website sending a no-cors POST to localhost must be rejected with 403.
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8787/api/v1/curate", bytes.NewBufferString("{}"))
	req.Header.Set("Origin", "https://evil.example")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-origin POST, got %d (%s)", rec.Code, rec.Body.String())
	}

	// Same-host localhost Origin is allowed.
	req2 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8787/api/v1/curate", bytes.NewBufferString("{}"))
	req2.Header.Set("Origin", "http://127.0.0.1:8787")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code == http.StatusForbidden {
		t.Fatalf("expected loopback Origin to be allowed, got 403")
	}
}
