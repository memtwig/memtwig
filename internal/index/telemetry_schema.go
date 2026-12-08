package index

import (
	"context"
	"database/sql"
	"strings"
	"sync"
)

// memory_telemetry is persistent usage history, NOT a derived object: it cannot be
// reconstructed from Markdown, so schema migrations keep its rows (see derivedObjects).
// Its column set is owned here so index, hook, MCP and curator agree on one shape:
//   - legacy counters (retrieved/injected/cited/correction) written by hook and MCP;
//   - curator FadeMem/MemRL/ACT-R state written through curator.Telemetry.
//
// Rows are keyed (vault_id, chunk_sha256); chunk_sha256 holds either a chunk content hash
// or a note-level key "note:<rel_path>".

// TelemetryColumn is one memory_telemetry column beyond the primary key.
type TelemetryColumn struct{ Name, DDL string }

// TelemetryColumns lists every non-key memory_telemetry column, in creation order.
var TelemetryColumns = []TelemetryColumn{
	{"rel_path", "TEXT NOT NULL DEFAULT ''"},
	{"retrieved_count", "INTEGER NOT NULL DEFAULT 0"},
	{"injected_count", "INTEGER NOT NULL DEFAULT 0"},
	{"cited_count", "INTEGER NOT NULL DEFAULT 0"},
	{"last_retrieved_at", "TEXT NOT NULL DEFAULT ''"},
	{"correction_count", "INTEGER NOT NULL DEFAULT 0"},
	{"tier", "TEXT NOT NULL DEFAULT 'sml'"},
	{"stability_days", "REAL NOT NULL DEFAULT 0"},
	{"q_utility", "REAL NOT NULL DEFAULT 0"},
	{"q_evidence", "INTEGER NOT NULL DEFAULT 0"},
	{"exposures", "INTEGER NOT NULL DEFAULT 0"},
	{"reads", "INTEGER NOT NULL DEFAULT 0"},
	{"edits", "INTEGER NOT NULL DEFAULT 0"},
	{"corrections_after", "INTEGER NOT NULL DEFAULT 0"},
	{"uses", "INTEGER NOT NULL DEFAULT 0"},
	{"first_seen_ts", "INTEGER NOT NULL DEFAULT 0"},
	{"last_used_ts", "INTEGER NOT NULL DEFAULT 0"},
	{"recent_uses_json", "TEXT NOT NULL DEFAULT '[]'"},
}

func telemetryCreateSQL() string {
	var b strings.Builder
	b.WriteString("CREATE TABLE IF NOT EXISTS memory_telemetry (\n\tvault_id TEXT NOT NULL,\n\tchunk_sha256 TEXT NOT NULL,\n")
	for _, c := range TelemetryColumns {
		b.WriteString("\t" + c.Name + " " + c.DDL + ",\n")
	}
	b.WriteString("\tPRIMARY KEY (vault_id, chunk_sha256)\n);\nCREATE INDEX IF NOT EXISTS idx_memtel_path ON memory_telemetry(vault_id, rel_path);\n")
	return b.String()
}

type execQuerier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// ensureTelemetry creates memory_telemetry when missing and adds any column a table
// preserved from an older build lacks. Idempotent.
func ensureTelemetry(ctx context.Context, db execQuerier) error {
	if _, err := db.ExecContext(ctx, telemetryCreateSQL()); err != nil {
		return err
	}
	rows, err := db.QueryContext(ctx, `SELECT name FROM pragma_table_info('memory_telemetry')`)
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for rows.Next() {
		var name string
		if rows.Scan(&name) == nil {
			have[strings.ToLower(name)] = true
		}
	}
	rows.Close()
	for _, c := range TelemetryColumns {
		if have[c.Name] {
			continue
		}
		if _, err := db.ExecContext(ctx, `ALTER TABLE memory_telemetry ADD COLUMN `+c.Name+` `+c.DDL); err != nil {
			return err
		}
	}
	return nil
}

var (
	telemetryMu    sync.Mutex
	telemetryReady = map[*sql.DB]bool{}
)

// EnsureTelemetrySchema makes memory_telemetry complete on db (cached per handle, so hot
// paths such as hooks pay the PRAGMA check once per process).
func EnsureTelemetrySchema(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return nil
	}
	telemetryMu.Lock()
	defer telemetryMu.Unlock()
	if telemetryReady[db] {
		return nil
	}
	if err := ensureTelemetry(ctx, db); err != nil {
		return err
	}
	telemetryReady[db] = true
	return nil
}

// ForgetTelemetrySchema drops the cached readiness flag (the table may have been recreated).
func ForgetTelemetrySchema(db *sql.DB) {
	telemetryMu.Lock()
	delete(telemetryReady, db)
	telemetryMu.Unlock()
}
