package index

import (
	"context"
	"database/sql"
	"fmt"
)

// SchemaVersion is the current derived-index schema. Any other stored version is
// migrated by dropping and recreating every derived table: index.db is fully
// rebuildable from the Markdown vaults.
const SchemaVersion = "2"

// dsnPragmas tune modernc SQLite for a local, single-writer, read-heavy index.
const dsnPragmas = "?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-16000)"

const schemaV2 = `
CREATE TABLE IF NOT EXISTS index_meta (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
INSERT OR IGNORE INTO index_meta(key, value) VALUES ('data_gen', '0');

CREATE TABLE IF NOT EXISTS documents (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	vault_id TEXT NOT NULL,
	rel_path TEXT NOT NULL,
	sha256 TEXT NOT NULL,
	title TEXT NOT NULL,
	summary TEXT NOT NULL DEFAULT '',
	folder TEXT NOT NULL DEFAULT '',
	hub_rel_path TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT '',
	trust TEXT NOT NULL DEFAULT 'human',
	owner TEXT NOT NULL DEFAULT '',
	tags_text TEXT NOT NULL DEFAULT '',
	valid_from TEXT NOT NULL DEFAULT '0000-01-01',
	valid_until TEXT NOT NULL DEFAULT '9999-12-31',
	updated_at TEXT NOT NULL DEFAULT '',
	ingested_at TEXT NOT NULL DEFAULT '',
	is_archived INTEGER NOT NULL DEFAULT 0,
	size_bytes INTEGER NOT NULL DEFAULT 0,
	UNIQUE(vault_id, rel_path)
);
CREATE INDEX IF NOT EXISTS idx_docs_vault_live ON documents(vault_id, is_archived, status, trust);
CREATE INDEX IF NOT EXISTS idx_docs_temporal ON documents(vault_id, valid_from, valid_until);

CREATE TABLE IF NOT EXISTS chunks (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	doc_id INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
	vault_id TEXT NOT NULL,
	rel_path TEXT NOT NULL,
	title TEXT NOT NULL,
	heading TEXT NOT NULL DEFAULT '',
	heading_path TEXT NOT NULL DEFAULT '',
	tags_text TEXT NOT NULL DEFAULT '',
	content TEXT NOT NULL,
	stems TEXT NOT NULL DEFAULT '',
	line_start INTEGER NOT NULL DEFAULT 0,
	line_end INTEGER NOT NULL DEFAULT 0,
	chunk_sha256 TEXT NOT NULL DEFAULT '',
	source_kind TEXT NOT NULL DEFAULT 'note',
	event_date TEXT NOT NULL DEFAULT '',
	valid_from TEXT NOT NULL DEFAULT '0000-01-01',
	valid_until TEXT NOT NULL DEFAULT '9999-12-31',
	ingested_at TEXT NOT NULL DEFAULT '',
	superseded_at TEXT,
	is_superseded INTEGER NOT NULL DEFAULT 0,
	embedding BLOB,
	emb_sq8 BLOB,
	emb_sq8_scale REAL NOT NULL DEFAULT 0,
	rabitq_code BLOB,
	rabitq_sq_norm REAL NOT NULL DEFAULT 0,
	rabitq_sum_lvl REAL NOT NULL DEFAULT 0,
	rabitq_inv_corr REAL NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_chunks_vault ON chunks(vault_id);
CREATE INDEX IF NOT EXISTS idx_chunks_doc ON chunks(doc_id);
CREATE INDEX IF NOT EXISTS idx_chunks_vault_live ON chunks(vault_id, is_superseded, valid_from, valid_until);
CREATE INDEX IF NOT EXISTS idx_chunks_sha ON chunks(chunk_sha256);
CREATE INDEX IF NOT EXISTS idx_chunks_needcode ON chunks(id) WHERE rabitq_code IS NULL AND (emb_sq8 IS NOT NULL OR embedding IS NOT NULL);

CREATE TABLE IF NOT EXISTS embedding_cache (
	embed_sig TEXT NOT NULL,
	chunk_sha256 TEXT NOT NULL,
	dim INTEGER NOT NULL,
	emb_sq8 BLOB NOT NULL,
	emb_sq8_scale REAL NOT NULL,
	first_seen_at TEXT NOT NULL,
	last_used_at TEXT NOT NULL,
	PRIMARY KEY (embed_sig, chunk_sha256)
);
CREATE INDEX IF NOT EXISTS idx_emb_cache_lru ON embedding_cache(last_used_at);

CREATE VIRTUAL TABLE IF NOT EXISTS chunks_fts USING fts5(
	rel_path, title, heading_path, tags_text, content, stems,
	content='chunks', content_rowid='id',
	tokenize='unicode61 remove_diacritics 2'
);
CREATE TRIGGER IF NOT EXISTS chunks_ai AFTER INSERT ON chunks BEGIN
	INSERT INTO chunks_fts(rowid, rel_path, title, heading_path, tags_text, content, stems)
	VALUES (new.id, new.rel_path, new.title, new.heading_path, new.tags_text, new.content, new.stems);
	UPDATE index_meta SET value = CAST(value AS INTEGER) + 1 WHERE key = 'data_gen';
END;
CREATE TRIGGER IF NOT EXISTS chunks_ad AFTER DELETE ON chunks BEGIN
	INSERT INTO chunks_fts(chunks_fts, rowid, rel_path, title, heading_path, tags_text, content, stems)
	VALUES ('delete', old.id, old.rel_path, old.title, old.heading_path, old.tags_text, old.content, old.stems);
	UPDATE index_meta SET value = CAST(value AS INTEGER) + 1 WHERE key = 'data_gen';
END;
CREATE TRIGGER IF NOT EXISTS chunks_au_text AFTER UPDATE OF rel_path, title, heading_path, tags_text, content, stems ON chunks BEGIN
	INSERT INTO chunks_fts(chunks_fts, rowid, rel_path, title, heading_path, tags_text, content, stems)
	VALUES ('delete', old.id, old.rel_path, old.title, old.heading_path, old.tags_text, old.content, old.stems);
	INSERT INTO chunks_fts(rowid, rel_path, title, heading_path, tags_text, content, stems)
	VALUES (new.id, new.rel_path, new.title, new.heading_path, new.tags_text, new.content, new.stems);
END;
-- External writers (cloud worker: UPDATE chunks SET embedding = ?) bump data_gen so
-- the in-RAM hot plane is rebuilt coherently.
CREATE TRIGGER IF NOT EXISTS chunks_au_vec AFTER UPDATE OF embedding, emb_sq8, is_superseded ON chunks BEGIN
	UPDATE index_meta SET value = CAST(value AS INTEGER) + 1 WHERE key = 'data_gen';
END;
-- A new legacy float32 vector invalidates the derived SQ8 / RaBitQ copies.
CREATE TRIGGER IF NOT EXISTS chunks_au_legacy AFTER UPDATE OF embedding ON chunks
WHEN new.embedding IS NOT old.embedding BEGIN
	UPDATE chunks SET emb_sq8 = NULL, emb_sq8_scale = 0, rabitq_code = NULL WHERE id = new.id;
END;

CREATE VIRTUAL TABLE IF NOT EXISTS docs_trigram USING fts5(
	rel_path, title, tags_text, summary,
	content='documents', content_rowid='id',
	tokenize='trigram'
);
CREATE TRIGGER IF NOT EXISTS docs_ai AFTER INSERT ON documents BEGIN
	INSERT INTO docs_trigram(rowid, rel_path, title, tags_text, summary)
	VALUES (new.id, new.rel_path, new.title, new.tags_text, new.summary);
END;
CREATE TRIGGER IF NOT EXISTS docs_ad AFTER DELETE ON documents BEGIN
	INSERT INTO docs_trigram(docs_trigram, rowid, rel_path, title, tags_text, summary)
	VALUES ('delete', old.id, old.rel_path, old.title, old.tags_text, old.summary);
END;
CREATE TRIGGER IF NOT EXISTS docs_au AFTER UPDATE OF rel_path, title, tags_text, summary ON documents BEGIN
	INSERT INTO docs_trigram(docs_trigram, rowid, rel_path, title, tags_text, summary)
	VALUES ('delete', old.id, old.rel_path, old.title, old.tags_text, old.summary);
	INSERT INTO docs_trigram(rowid, rel_path, title, tags_text, summary)
	VALUES (new.id, new.rel_path, new.title, new.tags_text, new.summary);
END;

CREATE TABLE IF NOT EXISTS graph_nodes (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	vault_id TEXT NOT NULL,
	node_key TEXT NOT NULL,
	kind TEXT NOT NULL,
	doc_id INTEGER REFERENCES documents(id) ON DELETE SET NULL,
	label TEXT NOT NULL DEFAULT '',
	degree INTEGER NOT NULL DEFAULT 0,
	UNIQUE(vault_id, node_key)
);
CREATE INDEX IF NOT EXISTS idx_gnodes_doc ON graph_nodes(doc_id);
CREATE INDEX IF NOT EXISTS idx_gnodes_label ON graph_nodes(vault_id, kind, label);

CREATE TABLE IF NOT EXISTS graph_edges (
	src_id INTEGER NOT NULL REFERENCES graph_nodes(id) ON DELETE CASCADE,
	dst_id INTEGER NOT NULL REFERENCES graph_nodes(id) ON DELETE CASCADE,
	owner_doc_id INTEGER NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
	vault_id TEXT NOT NULL,
	kind TEXT NOT NULL,
	weight REAL NOT NULL,
	event_date TEXT NOT NULL DEFAULT '',
	valid_until TEXT NOT NULL DEFAULT '9999-12-31',
	PRIMARY KEY (src_id, dst_id, kind)
);
CREATE INDEX IF NOT EXISTS idx_gedges_src ON graph_edges(vault_id, src_id, dst_id, weight, kind);
CREATE INDEX IF NOT EXISTS idx_gedges_dst ON graph_edges(vault_id, dst_id, src_id, weight, kind);
CREATE INDEX IF NOT EXISTS idx_gedges_owner ON graph_edges(owner_doc_id);
CREATE TRIGGER IF NOT EXISTS gedges_ai AFTER INSERT ON graph_edges BEGIN
	UPDATE index_meta SET value = CAST(value AS INTEGER) + 1 WHERE key = 'data_gen';
END;
CREATE TRIGGER IF NOT EXISTS gedges_ad AFTER DELETE ON graph_edges BEGIN
	UPDATE index_meta SET value = CAST(value AS INTEGER) + 1 WHERE key = 'data_gen';
END;

CREATE TABLE IF NOT EXISTS hook_sessions (
	session_id TEXT NOT NULL,
	vault_id TEXT NOT NULL,
	rel_path TEXT NOT NULL,
	heading TEXT NOT NULL DEFAULT '',
	chunk_sha256 TEXT NOT NULL,
	turn_num INTEGER NOT NULL DEFAULT 0,
	injected_at TEXT NOT NULL,
	PRIMARY KEY (session_id, vault_id, chunk_sha256)
);
CREATE INDEX IF NOT EXISTS idx_hook_sessions_gc ON hook_sessions(injected_at);

CREATE TABLE IF NOT EXISTS episodes (
	vault_id TEXT NOT NULL,
	scope TEXT NOT NULL,
	idx INTEGER NOT NULL,
	date TEXT NOT NULL DEFAULT '',
	text TEXT NOT NULL,
	created_at TEXT NOT NULL DEFAULT '',
	forgotten INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (vault_id, scope, idx)
);
CREATE INDEX IF NOT EXISTS idx_episodes_vault_scope ON episodes(vault_id, scope, idx);

CREATE TABLE IF NOT EXISTS episode_nodes (
	vault_id TEXT NOT NULL,
	scope TEXT NOT NULL,
	start_idx INTEGER NOT NULL,
	end_idx INTEGER NOT NULL,
	summary TEXT NOT NULL,
	updated_at TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (vault_id, scope, start_idx, end_idx)
);
CREATE INDEX IF NOT EXISTS idx_episode_nodes_vault_scope ON episode_nodes(vault_id, scope, start_idx, end_idx);
`

// derivedObjects lists every table/trigger dropped when migrating from an older schema.
// memory_telemetry is deliberately absent: usage history is not reconstructible from
// Markdown, so its rows survive migrations (ensureTelemetry upgrades its columns).
var derivedObjects = []string{
	"TRIGGER chunks_ai", "TRIGGER chunks_ad", "TRIGGER chunks_au_text", "TRIGGER chunks_au_vec", "TRIGGER chunks_au_legacy", "TRIGGER chunks_au",
	"TRIGGER docs_ai", "TRIGGER docs_ad", "TRIGGER docs_au", "TRIGGER gedges_ai", "TRIGGER gedges_ad",
	"TABLE chunks_fts", "TABLE docs_trigram", "TABLE graph_edges", "TABLE graph_nodes",
	"TABLE chunks", "TABLE documents", "TABLE embedding_cache",
	"TABLE episodes", "TABLE episode_nodes",
	"TABLE hook_sessions", "TABLE hook_session_state", "TABLE vec_clusters", "TABLE chunk_telemetry",
}

// migrate brings any database to SchemaVersion. Older derived tables are dropped
// (Markdown is canonical; the next RebuildOrUpdate re-indexes everything). It runs
// under BEGIN IMMEDIATE so concurrent processes (hook, MCP server, watcher) cannot
// interleave a half-migrated schema.
func migrate(db *sql.DB) error {
	ctx := context.Background()
	var cur string
	if db.QueryRowContext(ctx, `SELECT value FROM index_meta WHERE key = 'schema_version'`).Scan(&cur) == nil && cur == SchemaVersion {
		if _, err := db.ExecContext(ctx, schemaV2); err != nil { // idempotent: adds objects introduced later in v2
			return err
		}
		return EnsureTelemetrySchema(ctx, db)
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(ctx, `ROLLBACK`)
		}
	}()
	var hasMeta, hasDocs int
	_ = conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='index_meta'`).Scan(&hasMeta)
	_ = conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name IN ('documents','chunks')`).Scan(&hasDocs)
	version := ""
	if hasMeta > 0 {
		_ = conn.QueryRowContext(ctx, `SELECT value FROM index_meta WHERE key = 'schema_version'`).Scan(&version)
	}
	if version != SchemaVersion && (hasDocs > 0 || hasMeta > 0) {
		for _, obj := range derivedObjects {
			sp := indexOfSpace(obj)
			if _, err := conn.ExecContext(ctx, "DROP "+obj[:sp]+" IF EXISTS "+obj[sp+1:]); err != nil {
				return fmt.Errorf("migrate: drop %s: %w", obj, err)
			}
		}
		if hasMeta > 0 {
			if _, err := conn.ExecContext(ctx, `DELETE FROM index_meta`); err != nil {
				return err
			}
		}
	}
	if _, err := conn.ExecContext(ctx, schemaV2); err != nil {
		return err
	}
	if err := ensureTelemetry(ctx, conn); err != nil {
		return fmt.Errorf("migrate: memory_telemetry: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO index_meta(key, value) VALUES('schema_version', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, SchemaVersion); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		return err
	}
	committed = true
	return nil
}

func indexOfSpace(s string) int {
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' {
			return i
		}
	}
	return len(s)
}
