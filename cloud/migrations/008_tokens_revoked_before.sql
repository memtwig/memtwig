-- Memtwig Cloud control plane schema (PostgreSQL)
-- Idempotent migration 008: record per-tenant JWT revocation watermark so
-- POST /api/v1/auth/revoke-all immediately invalidates stateless Ed25519 access tokens.

BEGIN;

ALTER TABLE tenants
    ADD COLUMN IF NOT EXISTS tokens_revoked_before TIMESTAMPTZ;

COMMIT;
