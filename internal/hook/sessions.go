package hook

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
	"time"
)

// Session state lives in the derived SQLite index (never in Markdown):
//   - hook_sessions: one row per (session, vault, chunk_sha256) already injected,
//     with the turn it was last shown (Stage C dedup + L0 pointer reminders).
//   - hook_session_state: per-session turn counter, last prompt digest (exact retry
//     skip) and decayed recent entities (Stage B coreference expansion).
//
// Both tables are garbage-collected after sessionTTL.

const sessionTTL = 24 * time.Hour

// maxEntityTurns is how many past turns of entities are kept per session.
const maxEntityTurns = 3

// nowFunc is the hook clock (overridden in tests).
var nowFunc = time.Now

const sessionSchema = `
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
CREATE TABLE IF NOT EXISTS hook_session_state (
	session_id TEXT PRIMARY KEY,
	turn_count INTEGER NOT NULL DEFAULT 0,
	last_prompt_sha TEXT NOT NULL DEFAULT '',
	recent_entities_json TEXT NOT NULL DEFAULT '[]',
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_hook_state_gc ON hook_session_state(updated_at);
CREATE TABLE IF NOT EXISTS memory_telemetry (
	vault_id TEXT NOT NULL,
	chunk_sha256 TEXT NOT NULL,
	rel_path TEXT NOT NULL DEFAULT '',
	retrieved_count INTEGER NOT NULL DEFAULT 0,
	injected_count INTEGER NOT NULL DEFAULT 0,
	cited_count INTEGER NOT NULL DEFAULT 0,
	last_retrieved_at TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (vault_id, chunk_sha256)
);
`

var (
	schemaMu    sync.Mutex
	schemaReady = map[*sql.DB]bool{}
)

// EnsureSessionSchema creates the hook session tables (idempotent) and adds the
// memory_telemetry.correction_count column used for IsCorrection penalties.
func EnsureSessionSchema(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return nil
	}
	schemaMu.Lock()
	defer schemaMu.Unlock()
	if schemaReady[db] {
		return nil
	}
	if _, err := db.ExecContext(ctx, sessionSchema); err != nil {
		return err
	}
	if !hasColumn(ctx, db, "memory_telemetry", "correction_count") {
		if _, err := db.ExecContext(ctx, `ALTER TABLE memory_telemetry ADD COLUMN correction_count INTEGER NOT NULL DEFAULT 0`); err != nil && !hasColumn(ctx, db, "memory_telemetry", "correction_count") {
			return err
		}
	}
	schemaReady[db] = true
	return nil
}

// forgetSchema drops the cached "schema ready" flag (the index may have been rebuilt).
func forgetSchema(db *sql.DB) {
	schemaMu.Lock()
	delete(schemaReady, db)
	schemaMu.Unlock()
}

func hasColumn(ctx context.Context, db *sql.DB, table, col string) bool {
	rows, err := db.QueryContext(ctx, `SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if rows.Scan(&name) == nil && strings.EqualFold(name, col) {
			return true
		}
	}
	return false
}

// recentEntity is one salient term remembered for coreference expansion.
type recentEntity struct {
	Term   string  `json:"t"`
	Turn   int     `json:"n"`
	Weight float64 `json:"w"`
}

// sessionState is the per-conversation rolling state.
type sessionState struct {
	Turn          int
	LastPromptSHA string
	Entities      []recentEntity
}

// sessions wraps the SQLite session tables for one conversation.
type sessions struct {
	db  *sql.DB
	sid string
}

func openSessions(ctx context.Context, db *sql.DB, sid string) *sessions {
	if db == nil || strings.TrimSpace(sid) == "" {
		return nil
	}
	if err := EnsureSessionSchema(ctx, db); err != nil {
		forgetSchema(db)
		return nil
	}
	return &sessions{db: db, sid: sid}
}

func (s *sessions) load(ctx context.Context) sessionState {
	var st sessionState
	var ents string
	err := s.db.QueryRowContext(ctx, `SELECT turn_count, last_prompt_sha, recent_entities_json FROM hook_session_state WHERE session_id = ?`, s.sid).
		Scan(&st.Turn, &st.LastPromptSHA, &ents)
	if err != nil {
		if err != sql.ErrNoRows {
			// The index may have been rebuilt under us: recreate tables next time.
			forgetSchema(s.db)
		}
		return sessionState{}
	}
	_ = json.Unmarshal([]byte(ents), &st.Entities)
	return st
}

func (s *sessions) save(ctx context.Context, st sessionState) error {
	// Keep only the last maxEntityTurns turns of entities.
	kept := st.Entities[:0:0]
	for _, e := range st.Entities {
		if st.Turn-e.Turn < maxEntityTurns {
			kept = append(kept, e)
		}
	}
	b, _ := json.Marshal(kept)
	_, err := s.db.ExecContext(ctx, `INSERT INTO hook_session_state(session_id, turn_count, last_prompt_sha, recent_entities_json, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(session_id) DO UPDATE SET turn_count = excluded.turn_count, last_prompt_sha = excluded.last_prompt_sha,
		recent_entities_json = excluded.recent_entities_json, updated_at = excluded.updated_at`,
		s.sid, st.Turn, st.LastPromptSHA, string(b), stamp(nowFunc()))
	return err
}

// injectedTurn returns the turn a chunk was last injected in this session.
func (s *sessions) injectedTurn(ctx context.Context, vault, sha string) (int, bool) {
	var turn int
	err := s.db.QueryRowContext(ctx, `SELECT turn_num FROM hook_sessions WHERE session_id = ? AND vault_id = ? AND chunk_sha256 = ?`, s.sid, vault, sha).Scan(&turn)
	if err != nil {
		return 0, false
	}
	return turn, true
}

type injectedChunk struct {
	Vault, Rel, Heading, SHA string
}

func (s *sessions) markInjected(ctx context.Context, turn int, items []injectedChunk) {
	now := stamp(nowFunc())
	for _, it := range items {
		_, _ = s.db.ExecContext(ctx, `INSERT INTO hook_sessions(session_id, vault_id, rel_path, heading, chunk_sha256, turn_num, injected_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(session_id, vault_id, chunk_sha256) DO UPDATE SET turn_num = excluded.turn_num, injected_at = excluded.injected_at,
			rel_path = excluded.rel_path, heading = excluded.heading`,
			s.sid, it.Vault, it.Rel, it.Heading, it.SHA, turn, now)
	}
}

// injectedAt returns the chunks injected at a given turn.
func (s *sessions) injectedAt(ctx context.Context, turn int) []injectedChunk {
	rows, err := s.db.QueryContext(ctx, `SELECT vault_id, rel_path, heading, chunk_sha256 FROM hook_sessions WHERE session_id = ? AND turn_num = ? ORDER BY vault_id, rel_path, chunk_sha256`, s.sid, turn)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []injectedChunk
	for rows.Next() {
		var it injectedChunk
		if rows.Scan(&it.Vault, &it.Rel, &it.Heading, &it.SHA) == nil {
			out = append(out, it)
		}
	}
	return out
}

// gc drops session rows older than sessionTTL (all sessions).
func (s *sessions) gc(ctx context.Context) {
	cutoff := stamp(nowFunc().Add(-sessionTTL))
	_, _ = s.db.ExecContext(ctx, `DELETE FROM hook_sessions WHERE injected_at < ?`, cutoff)
	_, _ = s.db.ExecContext(ctx, `DELETE FROM hook_session_state WHERE updated_at < ?`, cutoff)
}

// recordExposure counts hook injections in memory_telemetry (zero Markdown writes).
func recordExposure(ctx context.Context, db *sql.DB, items []injectedChunk) {
	if db == nil {
		return
	}
	now := stamp(nowFunc())
	for _, it := range items {
		_, _ = db.ExecContext(ctx, `INSERT INTO memory_telemetry(vault_id, chunk_sha256, rel_path, retrieved_count, injected_count, last_retrieved_at)
			VALUES (?, ?, ?, 1, 1, ?)
			ON CONFLICT(vault_id, chunk_sha256) DO UPDATE SET retrieved_count = retrieved_count + 1,
			injected_count = injected_count + 1, rel_path = excluded.rel_path, last_retrieved_at = excluded.last_retrieved_at`,
			it.Vault, it.SHA, it.Rel, now)
	}
}

// recordCorrection penalizes chunks injected on the turn the user is correcting.
func recordCorrection(ctx context.Context, db *sql.DB, items []injectedChunk) {
	if db == nil {
		return
	}
	for _, it := range items {
		_, _ = db.ExecContext(ctx, `INSERT INTO memory_telemetry(vault_id, chunk_sha256, rel_path, correction_count)
			VALUES (?, ?, ?, 1)
			ON CONFLICT(vault_id, chunk_sha256) DO UPDATE SET correction_count = correction_count + 1`,
			it.Vault, it.SHA, it.Rel)
	}
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func promptDigest(prompt string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(prompt)))
	return hex.EncodeToString(sum[:])[:16]
}
