-- Memtwig Cloud control plane schema (PostgreSQL)
-- Idempotent migration 006: Cold-start import jobs + extend jobs.kind with 'import'.

BEGIN;

ALTER TABLE jobs DROP CONSTRAINT IF EXISTS jobs_kind_check;
ALTER TABLE jobs ADD CONSTRAINT jobs_kind_check
    CHECK (kind IN ('embed', 'curate', 'export', 'github_sync', 'import'));

CREATE TABLE IF NOT EXISTS import_jobs (
    id             TEXT PRIMARY KEY,
    tenant_id      TEXT NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    job_id         TEXT REFERENCES jobs(id) ON DELETE SET NULL,
    source_kind    TEXT NOT NULL,
    filename       TEXT NOT NULL DEFAULT '',
    status         TEXT NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'running', 'completed', 'failed')),
    files_total    INT NOT NULL DEFAULT 0,
    notes_imported INT NOT NULL DEFAULT 0,
    notes_skipped  INT NOT NULL DEFAULT 0,
    bytes_written  BIGINT NOT NULL DEFAULT 0,
    warnings       JSONB NOT NULL DEFAULT '[]'::jsonb,
    error_message  TEXT NOT NULL DEFAULT '',
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    finished_at    TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_import_jobs_tenant_created
    ON import_jobs(tenant_id, created_at DESC);

COMMIT;
