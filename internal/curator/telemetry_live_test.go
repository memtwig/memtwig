package curator_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/memtwig/memtwig/internal/curator"
	"github.com/memtwig/memtwig/internal/index"
)

func TestRecordUsageExposureThenReadPairsOnNoteRow(t *testing.T) {
	dbFile := filepath.Join(t.TempDir(), "index.db")
	st, err := index.Open(dbFile)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	at := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()
	// Hook injects two chunks of one note: one curator exposure, two chunk counters.
	curator.RecordUsage(ctx, st.DB, []curator.UsageEvent{
		{Vault: "v", RelPath: "projects/a.md", ChunkSHA: "c1", Kind: curator.UsageExposure, Injected: true},
		{Vault: "v", RelPath: "projects/a.md", ChunkSHA: "c2", Kind: curator.UsageExposure, Injected: true},
	}, at)
	curator.RecordUsage(ctx, st.DB, []curator.UsageEvent{{Vault: "v", RelPath: "projects/a.md", ChunkSHA: "c1", Kind: curator.UsageRead}}, at.Add(time.Minute))
	curator.RecordUsage(ctx, st.DB, []curator.UsageEvent{{Vault: "v", RelPath: "projects/a.md", Kind: curator.UsageEdit}}, at.Add(2*time.Minute))
	curator.RecordUsage(ctx, st.DB, []curator.UsageEvent{{Vault: "v", RelPath: "projects/a.md", ChunkSHA: "c2", Kind: curator.UsageCorrection}}, at.Add(3*time.Minute))

	tel, err := curator.OpenTelemetry(dbFile)
	if err != nil {
		t.Fatal(err)
	}
	defer tel.Close()
	r, err := tel.Get("v", "projects/a.md", "")
	if err != nil {
		t.Fatal(err)
	}
	if r.Exposures != 1 || r.Reads != 1 || r.Edits != 1 || r.CorrectionsAfter != 1 || r.Uses != 2 {
		t.Fatalf("note row = exposures %d reads %d edits %d corrections %d uses %d", r.Exposures, r.Reads, r.Edits, r.CorrectionsAfter, r.Uses)
	}
	var injected, retrieved, cited, corr int
	_ = st.DB.QueryRow(`SELECT SUM(injected_count), SUM(retrieved_count), SUM(cited_count), SUM(correction_count) FROM memory_telemetry WHERE chunk_sha256 IN ('c1','c2')`).
		Scan(&injected, &retrieved, &cited, &corr)
	if injected != 2 || retrieved != 2 || cited != 1 || corr != 1 {
		t.Fatalf("chunk counters injected=%d retrieved=%d cited=%d correction=%d", injected, retrieved, cited, corr)
	}
}

// A locked writer, a read-only handle or a nil DB never fail or stall the live feed.
func TestRecordUsageBestEffortUnderLockAndReadOnly(t *testing.T) {
	dbFile := filepath.Join(t.TempDir(), "index.db")
	st, err := index.Open(dbFile)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ev := []curator.UsageEvent{{Vault: "v", RelPath: "a.md", ChunkSHA: "c", Kind: curator.UsageExposure, Injected: true}}
	curator.RecordUsage(context.Background(), nil, ev, time.Time{})

	locker, err := sql.Open("sqlite", "file:"+dbFile+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	defer locker.Close()
	conn, err := locker.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(context.Background(), `BEGIN IMMEDIATE`); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	curator.RecordUsage(context.Background(), st.DB, ev, time.Time{})
	if el := time.Since(start); el > 500*time.Millisecond {
		t.Fatalf("locked index stalled the live feed for %v", el)
	}
	_, _ = conn.ExecContext(context.Background(), `ROLLBACK`)
	conn.Close()
	// The pooled connection's normal busy_timeout is restored afterwards.
	var bt int
	_ = st.DB.QueryRow(`PRAGMA busy_timeout`).Scan(&bt)
	if bt != 5000 {
		t.Fatalf("busy_timeout not restored: %d", bt)
	}

	ro, err := sql.Open("sqlite", "file:"+dbFile+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	start = time.Now()
	curator.RecordUsage(context.Background(), ro, ev, time.Time{})
	if el := time.Since(start); el > 500*time.Millisecond {
		t.Fatalf("read-only index stalled the live feed for %v", el)
	}
	var n int
	_ = st.DB.QueryRow(`SELECT COUNT(*) FROM memory_telemetry`).Scan(&n)
	if n != 0 {
		t.Fatalf("no row may be written while locked or read-only, got %d", n)
	}
}
