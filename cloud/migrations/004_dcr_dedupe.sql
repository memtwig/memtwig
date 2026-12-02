-- Memtwig Cloud control plane schema (PostgreSQL)
-- Idempotent migration 004: DCR dedupe + cleanup of never-used clients (Ugo R7).

BEGIN;

ALTER TABLE oauth_clients ADD COLUMN IF NOT EXISTS registration_hash TEXT;
ALTER TABLE oauth_clients ADD COLUMN IF NOT EXISTS last_used_at TIMESTAMPTZ;

CREATE INDEX IF NOT EXISTS idx_oauth_clients_registration_hash
    ON oauth_clients(registration_hash)
    WHERE registration_hash IS NOT NULL;

-- Clients created before this migration that already issued codes or hold refresh
-- tokens count as used, so the 24h cleanup never deletes a live connector.
UPDATE oauth_clients c
   SET last_used_at = c.updated_at
 WHERE c.last_used_at IS NULL
   AND (EXISTS (SELECT 1 FROM oauth_refresh_tokens t WHERE t.client_id = c.client_id)
        OR EXISTS (SELECT 1 FROM oauth_auth_codes a WHERE a.client_id = c.client_id));

COMMIT;
