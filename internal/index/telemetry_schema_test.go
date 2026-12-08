package index

import (
	"database/sql"
	"path/filepath"
	"testing"
)

// memory_telemetry is non-reconstructible usage history: a schema migration (which drops
// and recreates every derived table) must keep its rows and upgrade its columns.
func TestMemoryTelemetrySurvivesSchemaMigration(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "index.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO memory_telemetry(vault_id, chunk_sha256, rel_path, retrieved_count, injected_count, exposures, reads, q_utility)
		VALUES ('v', 'note:projects/a.md', 'projects/a.md', 3, 2, 5, 1, 0.42)`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO embedding_cache(embed_sig, chunk_sha256, dim, emb_sq8, emb_sq8_scale, first_seen_at, last_used_at)
		VALUES ('sig', 'abc', 1, x'00', 1, '', '')`); err != nil {
		t.Fatal(err)
	}
	// Force the next Open to run the full migration path (drop + recreate derived objects).
	if _, err := st.DB.Exec(`UPDATE index_meta SET value = '1' WHERE key = 'schema_version'`); err != nil {
		t.Fatal(err)
	}
	ForgetTelemetrySchema(st.DB)
	st.Close()

	st, err = Open(dbPath)
	if err != nil {
		t.Fatalf("migration failed: %v", err)
	}
	defer st.Close()
	if st.Meta("schema_version") != SchemaVersion {
		t.Fatalf("schema_version = %q", st.Meta("schema_version"))
	}
	var retrieved, injected, exposures, reads int
	var q float64
	if err := st.DB.QueryRow(`SELECT retrieved_count, injected_count, exposures, reads, q_utility FROM memory_telemetry
		WHERE vault_id = 'v' AND chunk_sha256 = 'note:projects/a.md'`).Scan(&retrieved, &injected, &exposures, &reads, &q); err != nil {
		t.Fatalf("memory_telemetry row lost across migration: %v", err)
	}
	if retrieved != 3 || injected != 2 || exposures != 5 || reads != 1 || q != 0.42 {
		t.Fatalf("telemetry row changed: retrieved=%d injected=%d exposures=%d reads=%d q=%v", retrieved, injected, exposures, reads, q)
	}
	var cache int
	_ = st.DB.QueryRow(`SELECT COUNT(*) FROM embedding_cache`).Scan(&cache)
	if cache != 0 {
		t.Fatalf("embedding_cache is derived and must still be dropped on migration, got %d rows", cache)
	}
}

// A memory_telemetry table preserved from an older build (legacy hook/MCP counters only)
// gains every curator column on migration, keeping its rows.
func TestMemoryTelemetryLegacyColumnsUpgraded(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "index.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE index_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
		INSERT INTO index_meta VALUES ('schema_version', '1');
		CREATE TABLE memory_telemetry (vault_id TEXT NOT NULL, chunk_sha256 TEXT NOT NULL, rel_path TEXT NOT NULL DEFAULT '',
			retrieved_count INTEGER NOT NULL DEFAULT 0, injected_count INTEGER NOT NULL DEFAULT 0,
			cited_count INTEGER NOT NULL DEFAULT 0, last_retrieved_at TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (vault_id, chunk_sha256));
		INSERT INTO memory_telemetry(vault_id, chunk_sha256, rel_path, cited_count) VALUES ('v', 'sha1', 'a.md', 7);`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	st, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var cited int
	if err := st.DB.QueryRow(`SELECT cited_count FROM memory_telemetry WHERE chunk_sha256 = 'sha1'`).Scan(&cited); err != nil || cited != 7 {
		t.Fatalf("legacy row lost: cited=%d err=%v", cited, err)
	}
	for _, c := range TelemetryColumns {
		var n int
		_ = st.DB.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('memory_telemetry') WHERE name = ?`, c.Name).Scan(&n)
		if n != 1 {
			t.Fatalf("memory_telemetry.%s missing after migration", c.Name)
		}
	}
}
