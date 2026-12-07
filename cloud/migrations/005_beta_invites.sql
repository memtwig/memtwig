-- Memtwig Cloud control plane schema (PostgreSQL)
-- Idempotent migration 005: Closed-beta invite-only signup table + magic_links.invite_code.

BEGIN;

CREATE TABLE IF NOT EXISTS beta_invites (
    code       TEXT PRIMARY KEY,
    email      TEXT NOT NULL DEFAULT '',
    max_uses   INT NOT NULL DEFAULT 1,
    uses_count INT NOT NULL DEFAULT 0,
    expires_at TIMESTAMPTZ,
    note       TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_beta_invites_email ON beta_invites(email) WHERE email <> '';
CREATE INDEX IF NOT EXISTS idx_beta_invites_expires_at ON beta_invites(expires_at) WHERE expires_at IS NOT NULL;

ALTER TABLE magic_links ADD COLUMN IF NOT EXISTS invite_code TEXT NOT NULL DEFAULT '';

COMMIT;
