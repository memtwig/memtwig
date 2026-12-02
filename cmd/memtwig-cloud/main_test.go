package main

import (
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
