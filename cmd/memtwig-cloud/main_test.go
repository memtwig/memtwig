package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBuildMailerFromEnvFailClosed(t *testing.T) {
	t.Setenv("RESEND_API_KEY", "")
	t.Setenv("MEMTWIG_CLOUD_DEV_LOG_MAILER", "")
	if _, err := buildMailerFromEnv(); err == nil {
		t.Fatalf("expected fail-closed error when RESEND_API_KEY and dev flag are both unset")
	}

	t.Setenv("MEMTWIG_CLOUD_DEV_LOG_MAILER", "true")
	if _, err := buildMailerFromEnv(); err != nil {
		t.Fatalf("expected dev log mailer when explicitly enabled, got %v", err)
	}

	t.Setenv("RESEND_API_KEY", "re_live_dummy")
	if _, err := buildMailerFromEnv(); err != nil {
		t.Fatalf("expected ResendMailer when RESEND_API_KEY is set, got %v", err)
	}
}

func TestValidateAuthHostCoherence(t *testing.T) {
	if err := validateAuthHostCoherence("https://mcp.memtwig.com", "https://mcp.memtwig.com"); err != nil {
		t.Fatalf("same host should pass: %v", err)
	}
	if err := validateAuthHostCoherence("https://mcp.memtwig.com", "https://app.memtwig.com"); err == nil {
		t.Fatalf("mismatched issuer/app hosts must fail to prevent OAuth redirect loop with __Host- cookies")
	}
}

func TestWithCanonicalHostRedirect(t *testing.T) {
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	h := withCanonicalHostRedirect(okHandler, "https://app.memtwig.com", []string{"mcp.memtwig.com", "app.memtwig.com"})

	t.Run("GET legacy host redirects 301 preserving path and query", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "https://mcp.memtwig.com/login?invite=BETA-123", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusMovedPermanently {
			t.Fatalf("status = %d, want 301", rec.Code)
		}
		if got := rec.Header().Get("Location"); got != "https://app.memtwig.com/login?invite=BETA-123" {
			t.Fatalf("Location = %q", got)
		}
	})

	t.Run("POST legacy host redirects 308 preserving method", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "https://mcp.memtwig.com/mcp", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusPermanentRedirect {
			t.Fatalf("status = %d, want 308", rec.Code)
		}
		if got := rec.Header().Get("Location"); got != "https://app.memtwig.com/mcp" {
			t.Fatalf("Location = %q", got)
		}
	})

	t.Run("health endpoints pass through", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "https://mcp.memtwig.com/readyz", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})

	t.Run("canonical host never redirects even if listed", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "https://app.memtwig.com/", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

func TestDefaultCloudEmbedDimensions(t *testing.T) {
	if got := defaultCloudEmbedDimensions("@cf/qwen/qwen3-embedding-0.6b"); got != 512 {
		t.Fatalf("qwen3 default dimensions = %d, want 512", got)
	}
	if got := defaultCloudEmbedDimensions("@cf/baai/bge-m3"); got != 0 {
		t.Fatalf("bge-m3 default dimensions = %d, want 0 (never truncated)", got)
	}
	t.Setenv("MEMTWIG_CLOUD_EMBED_DIMENSIONS", "256")
	if got := envInt("MEMTWIG_CLOUD_EMBED_DIMENSIONS", defaultCloudEmbedDimensions("@cf/qwen/qwen3-embedding-0.6b")); got != 256 {
		t.Fatalf("explicit env override = %d, want 256", got)
	}
}
