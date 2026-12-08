-- Memtwig Cloud control plane schema (PostgreSQL)
-- Idempotent migration 007: allow the cold-start distillation "ready_preview" import status
-- (Stage 2 committed profile/projects while Stage 3 still runs in the background).

BEGIN;

ALTER TABLE import_jobs DROP CONSTRAINT IF EXISTS import_jobs_status_check;
ALTER TABLE import_jobs ADD CONSTRAINT import_jobs_status_check
    CHECK (status IN ('queued', 'running', 'ready_preview', 'completed', 'failed'));

COMMIT;
