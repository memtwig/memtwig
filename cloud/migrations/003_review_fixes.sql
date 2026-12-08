-- Memtwig Cloud control plane schema (PostgreSQL)
-- Idempotent migration 003: review hardening (partial unique dedupe_key on queued jobs, BIGINT sign_count).

BEGIN;

ALTER TABLE jobs DROP CONSTRAINT IF EXISTS uq_jobs_dedupe_key;
CREATE UNIQUE INDEX IF NOT EXISTS uq_jobs_dedupe_queued
    ON jobs(dedupe_key)
    WHERE status = 'queued' AND dedupe_key IS NOT NULL;

ALTER TABLE webauthn_credentials
    ALTER COLUMN sign_count TYPE BIGINT;

COMMIT;
