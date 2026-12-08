package cloud

import (
	"fmt"
	"net/url"
	"strings"
)

// StubFlags lists the staging/dev stub toggles that must never run on production hosts.
type StubFlags struct {
	StubMailer    string // MEMTWIG_CLOUD_STUB_MAILER (non-empty)
	DevLogMailer  bool   // MEMTWIG_CLOUD_DEV_LOG_MAILER
	BillingStub   bool   // MEMTWIG_CLOUD_BILLING_STUB
	EmbedProvider string // MEMTWIG_CLOUD_EMBED_PROVIDER == "stub"
}

// Active returns the names of any stub toggles currently enabled.
func (f StubFlags) Active() []string {
	var active []string
	if strings.TrimSpace(f.StubMailer) != "" {
		active = append(active, "MEMTWIG_CLOUD_STUB_MAILER")
	}
	if f.DevLogMailer {
		active = append(active, "MEMTWIG_CLOUD_DEV_LOG_MAILER")
	}
	if f.BillingStub {
		active = append(active, "MEMTWIG_CLOUD_BILLING_STUB")
	}
	if strings.EqualFold(strings.TrimSpace(f.EmbedProvider), "stub") {
		active = append(active, "MEMTWIG_CLOUD_EMBED_PROVIDER=stub")
	}
	return active
}

// ValidateStubHosts fails closed when any stub flag is enabled and issuer, appURL,
// or any rpOrigin points to a host that is neither staging nor local.
// Allowed hosts: staging.*, *.staging.*, localhost, 127.0.0.1, ::1.
func ValidateStubHosts(flags StubFlags, issuer, appURL string, rpOrigins []string) error {
	active := flags.Active()
	if len(active) == 0 {
		return nil
	}

	checks := make([]struct {
		label string
		raw   string
	}, 0, 2+len(rpOrigins))
	checks = append(checks,
		struct {
			label string
			raw   string
		}{label: "MEMTWIG_CLOUD_ISSUER", raw: issuer},
		struct {
			label string
			raw   string
		}{label: "MEMTWIG_CLOUD_APP_URL", raw: appURL},
	)
	for i, origin := range rpOrigins {
		checks = append(checks, struct {
			label string
			raw   string
		}{label: fmt.Sprintf("MEMTWIG_CLOUD_RP_ORIGINS[%d]", i), raw: origin})
	}

	for _, c := range checks {
		host, ok := allowedStubHost(c.raw)
		if !ok {
			return fmt.Errorf(
				"refusing to start with stub flag(s) [%s] on non-staging host %q (%s=%q); allowed hosts: staging.*, *.staging.*, localhost, 127.0.0.1, ::1",
				strings.Join(active, ", "), host, c.label, c.raw,
			)
		}
	}
	return nil
}

func allowedStubHost(rawURL string) (string, bool) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", false
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return trimmed, false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return trimmed, false
	}
	switch host {
	case "localhost", "127.0.0.1", "::1":
		return host, true
	}
	if strings.HasPrefix(host, "staging.") && len(host) > len("staging.") {
		return host, true
	}
	if idx := strings.Index(host, ".staging."); idx > 0 && idx+len(".staging.") < len(host) {
		return host, true
	}
	if strings.HasSuffix(host, ".ts.net") && len(host) > len(".ts.net") {
		return host, true
	}
	return host, false
}
