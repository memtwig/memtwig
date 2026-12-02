package cloud

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"
)

// OutboxMailer is a staging-only Mailer: each magic link is written as a 0600 file in
// Dir (0700) on the data volume, readable by whoever operates the server, and only the
// file path is logged. The token never reaches stdout. Enabled with
// MEMTWIG_CLOUD_STUB_MAILER=outbox and refused on production hosts (ValidateStubHosts).
type OutboxMailer struct {
	Dir string
	Now func() time.Time
}

// NewOutboxMailer creates the outbox directory with owner-only permissions.
func NewOutboxMailer(dir string) (*OutboxMailer, error) {
	if dir == "" {
		return nil, errors.New("outbox dir is required")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create outbox dir: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, fmt.Errorf("chmod outbox dir: %w", err)
	}
	return &OutboxMailer{Dir: dir, Now: time.Now}, nil
}

func (m *OutboxMailer) SendMagicLink(_ context.Context, email, linkURL, purpose string) error {
	now := time.Now
	if m.Now != nil {
		now = m.Now
	}
	ts := now().UTC()
	subject := "Sign in to Memtwig Cloud"
	if purpose == "signup" {
		subject = "Confirm your email for Memtwig Cloud"
	}
	name := fmt.Sprintf("%s-%s.txt", ts.Format("20060102T150405.000000000Z"), randomID("mail"))
	path := filepath.Join(m.Dir, name)
	body := fmt.Sprintf("Date: %s\nTo: %s\nSubject: %s\nPurpose: %s\nLink: %s\n",
		ts.Format(time.RFC3339), email, subject, purpose, linkURL)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("write outbox: %w", err)
	}
	if _, err := f.WriteString(body); err != nil {
		_ = f.Close()
		return fmt.Errorf("write outbox: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("write outbox: %w", err)
	}
	log.Printf("[cloud-stub-mailer] purpose=%s magic link written to %s (token not logged)", purpose, path)
	return nil
}
