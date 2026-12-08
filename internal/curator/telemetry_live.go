package curator

import (
	"context"
	"database/sql"
	"strconv"
	"time"

	"github.com/memtwig/memtwig/internal/index"
)

// Live usage feed from hooks and MCP into the curator's FadeMem/MemRL/ACT-R state.
//
// Hot paths (prompt hooks, memory_read) must never fail or stall because telemetry could
// not be written: RecordUsage is best-effort, runs in one short IMMEDIATE transaction on a
// dedicated connection whose busy_timeout is lowered to LiveBusyTimeout, and swallows
// every error (read-only database, locked writer, missing table, cancelled context).
// Live events are keyed per note ("note:<rel_path>") so an exposure from a hook and a
// later read conversion from MCP update the same MemRL row.

// UsageKind classifies one live usage event.
type UsageKind int

const (
	UsageExposure   UsageKind = iota // surfaced (hook injection, search hit) without evidence of use
	UsageRead                        // opened/cited: memory_read, fetch, get_context
	UsageEdit                        // written or edited
	UsageCorrection                  // the memory was wrong when used (forget, correction prompt)
)

// UsageEvent is one live usage observation.
type UsageEvent struct {
	Vault   string
	RelPath string
	Kind    UsageKind
	// ChunkSHA, when set, also bumps the chunk-level counters hook/MCP have always kept
	// (exposure: retrieved_count [+ injected_count]; read: cited_count; correction:
	// correction_count) in the same transaction.
	ChunkSHA string
	Injected bool // exposure came from a hook injection (injected_count)
}

const (
	legacyExposure = `INSERT INTO memory_telemetry(vault_id, chunk_sha256, rel_path, retrieved_count, injected_count, last_retrieved_at)
VALUES (?, ?, ?, 1, ?, ?)
ON CONFLICT(vault_id, chunk_sha256) DO UPDATE SET retrieved_count = memory_telemetry.retrieved_count + 1,
	injected_count = memory_telemetry.injected_count + excluded.injected_count,
	rel_path = excluded.rel_path, last_retrieved_at = excluded.last_retrieved_at`
	legacyRead = `INSERT INTO memory_telemetry(vault_id, chunk_sha256, rel_path, cited_count)
VALUES (?, ?, ?, 1)
ON CONFLICT(vault_id, chunk_sha256) DO UPDATE SET cited_count = memory_telemetry.cited_count + 1, rel_path = excluded.rel_path`
	legacyCorrection = `INSERT INTO memory_telemetry(vault_id, chunk_sha256, rel_path, correction_count)
VALUES (?, ?, ?, 1)
ON CONFLICT(vault_id, chunk_sha256) DO UPDATE SET correction_count = memory_telemetry.correction_count + 1, rel_path = excluded.rel_path`
)

// LiveBusyTimeout bounds how long a live recorder waits on a locked index.
const LiveBusyTimeout = 25 * time.Millisecond

// liveDeadline caps the whole best-effort batch (acquire + write + commit).
const liveDeadline = 150 * time.Millisecond

// RecordUsage applies events to memory_telemetry, ignoring every error. Duplicate
// (vault, path, kind) events in one batch are collapsed so a hook injecting three chunks of
// one note counts a single exposure.
func RecordUsage(ctx context.Context, db *sql.DB, events []UsageEvent, at time.Time) {
	_ = recordUsage(ctx, db, events, at)
}

func recordUsage(ctx context.Context, db *sql.DB, events []UsageEvent, at time.Time) error {
	if db == nil || len(events) == 0 {
		return nil
	}
	type key struct {
		vault, rel string
		kind       UsageKind
	}
	type chunkKey struct {
		vault, sha string
		kind       UsageKind
	}
	seen := make(map[key]bool, len(events))
	seenChunk := make(map[chunkKey]bool, len(events))
	var notes, chunks []UsageEvent
	for _, ev := range events {
		rel := normalizeRelPath(ev.RelPath)
		if ev.Vault == "" || rel == "" {
			continue
		}
		ev.RelPath = rel
		if ev.ChunkSHA != "" && ev.Kind != UsageEdit {
			if ck := (chunkKey{ev.Vault, ev.ChunkSHA, ev.Kind}); !seenChunk[ck] {
				seenChunk[ck] = true
				chunks = append(chunks, ev)
			}
		}
		if k := (key{ev.Vault, rel, ev.Kind}); !seen[k] {
			seen[k] = true
			notes = append(notes, ev)
		}
	}
	if len(notes) == 0 {
		return nil
	}
	if at.IsZero() {
		at = time.Now()
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, liveDeadline)
	defer cancel()
	if err := index.EnsureTelemetrySchema(ctx, db); err != nil {
		return err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	// Fail fast on a busy writer instead of waiting the index's default 5 s, then restore
	// the pooled connection's normal timeout.
	if _, err := conn.ExecContext(ctx, `PRAGMA busy_timeout = `+strconv.Itoa(int(LiveBusyTimeout/time.Millisecond))); err != nil {
		return err
	}
	defer func() {
		_, _ = conn.ExecContext(context.Background(), `PRAGMA busy_timeout = 5000`)
	}()
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.Background(), `ROLLBACK`)
		}
	}()
	stamp := at.UTC().Format(time.RFC3339)
	for _, ev := range chunks {
		var err error
		switch ev.Kind {
		case UsageExposure:
			injected := 0
			if ev.Injected {
				injected = 1
			}
			_, err = conn.ExecContext(ctx, legacyExposure, ev.Vault, ev.ChunkSHA, ev.RelPath, injected, stamp)
		case UsageRead:
			_, err = conn.ExecContext(ctx, legacyRead, ev.Vault, ev.ChunkSHA, ev.RelPath)
		case UsageCorrection:
			_, err = conn.ExecContext(ctx, legacyCorrection, ev.Vault, ev.ChunkSHA, ev.RelPath)
		}
		if err != nil {
			return err
		}
	}
	t := &Telemetry{q: conn, ctx: ctx, now: time.Now}
	for _, ev := range notes {
		if _, err := t.record(ev.Vault, ev.RelPath, "", int(ev.Kind), at); err != nil {
			return err
		}
	}
	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		return err
	}
	committed = true
	return nil
}
