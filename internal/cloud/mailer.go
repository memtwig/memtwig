package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	defaultResendEndpoint = "https://api.resend.com/emails"
	defaultMailFrom       = "Memtwig <noreply@mail.memtwig.com>"
)

// Mailer delivers transactional authentication emails (magic links for bootstrap/recovery).
type Mailer interface {
	SendMagicLink(ctx context.Context, email, linkURL, purpose string) error
}

// ResendMailer sends transactional magic-link emails via the Resend HTTP API (pure-Go stdlib).
type ResendMailer struct {
	apiKey     string
	from       string
	endpoint   string
	httpClient *http.Client
}

type ResendMailerConfig struct {
	APIKey     string
	From       string
	Endpoint   string
	HTTPClient *http.Client
}

func NewResendMailer(cfg ResendMailerConfig) (*ResendMailer, error) {
	key := strings.TrimSpace(cfg.APIKey)
	if key == "" {
		return nil, errors.New("RESEND_API_KEY is required")
	}
	from := strings.TrimSpace(cfg.From)
	if from == "" {
		from = defaultMailFrom
	}
	endpoint := strings.TrimSpace(cfg.Endpoint)
	if endpoint == "" {
		endpoint = defaultResendEndpoint
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	return &ResendMailer{
		apiKey:     key,
		from:       from,
		endpoint:   endpoint,
		httpClient: client,
	}, nil
}

func (m *ResendMailer) SendMagicLink(ctx context.Context, email, linkURL, purpose string) error {
	subject := "Sign in to Memtwig Cloud"
	if purpose == "signup" {
		subject = "Confirm your email for Memtwig Cloud"
	}
	textBody := fmt.Sprintf(
		"Use this one-time link to sign in to Memtwig Cloud (expires in %d minutes):\n\n%s\n\nIf you did not request this link, you can ignore this email.\n",
		int(DefaultMagicLinkTTL/time.Minute), linkURL,
	)
	payload, err := json.Marshal(map[string]any{
		"from":    m.from,
		"to":      []string{email},
		"subject": subject,
		"text":    textBody,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+m.apiKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("resend HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

// LogMailer is an explicit dev-only fallback mailer. It never logs raw tokens by default.
type LogMailer struct {
	AllowTokenLog bool
}

func (m LogMailer) SendMagicLink(_ context.Context, email, linkURL, purpose string) error {
	if m.AllowTokenLog {
		log.Printf("[cloud-dev-mailer] purpose=%s email=%s url=%s", purpose, email, linkURL)
		return nil
	}
	host := ""
	if u, err := url.Parse(linkURL); err == nil {
		host = u.Host
	}
	log.Printf("[cloud-dev-mailer] purpose=%s email=%s host=%s (token redacted)", purpose, email, host)
	return nil
}
