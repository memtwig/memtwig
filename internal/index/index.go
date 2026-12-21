// Package index maintains memtwig's derived, fully rebuildable SQLite index (v2):
// documents, AST chunks, 6-column BM25F FTS5, metadata trigram index, the
// content-addressed embedding cache (SQ8), Extended RaBitQ codes, and the
// Markdown link graph. Markdown files stay the only source of truth.
package index

import (
	"context"
	"database/sql"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"

	"github.com/memtwig/memtwig/internal/config"
)

// Store is an open index database plus its in-RAM hot plane (RaBitQ codes and
// the CSR graph), rebuilt lazily whenever the DB data generation changes.
type Store struct {
	DB   *sql.DB
	Path string

	writeMu sync.Mutex
	hotMu   sync.Mutex
	hot     atomic.Pointer[HotState]
}

// Stats reports one indexing pass.
type Stats struct {
	Vaults      int
	Indexed     int
	Skipped     int
	Removed     int
	Chunks      int
	Embeds      int // chunks with a vector after this pass (cache hits + fresh embeds + carry-over)
	CacheHits   int // vectors served by embedding_cache or carried over from the previous version
	EmbedCalls  int // provider HTTP batches issued
	EmbedErrors int // batches that failed (those chunks stay BM25/graph-only until next pass)
	Archived    int // cold archive/ documents indexed
}

// Chunk is one indexed chunk (kept for sibling packages; v2 fields are additive).
type Chunk struct {
	ID           int64
	DocID        int64
	VaultID      string
	RelPath      string
	Title        string
	Heading      string
	HeadingPath  string
	Content      string
	LineStart    int
	LineEnd      int
	EventDate    string
	ValidFrom    string
	ValidUntil   string
	IsSuperseded bool
	IsArchived   bool
	Embedding    []float32
}

// Open opens (creating and migrating when needed) the index database.
func Open(dbPath string) (*Store, error) {
	if dbPath == "" {
		var err error
		dbPath, err = config.DefaultDBPath()
		if err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dbPath+dsnPragmas)
	if err != nil {
		return nil, err
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{DB: db, Path: dbPath}, nil
}

// Close closes the database.
func (s *Store) Close() error {
	if s == nil || s.DB == nil {
		return nil
	}
	ForgetTelemetrySchema(s.DB)
	return s.DB.Close()
}

// EnsureFresh performs a fast incremental update so searches and hooks always see recent note edits.
func (s *Store) EnsureFresh(ctx context.Context, cfg *config.Config) (Stats, error) {
	return s.RebuildOrUpdate(ctx, cfg, false)
}

// DeleteDocument removes a single note (and its cascaded chunks, FTS5 entries and graph edges).
func (s *Store) DeleteDocument(vaultID, relPath string) error {
	rel := filepath.ToSlash(strings.TrimPrefix(relPath, "/"))
	if !strings.HasSuffix(strings.ToLower(rel), ".md") {
		rel += ".md"
	}
	_, err := s.DB.Exec(`DELETE FROM documents WHERE vault_id = ? AND rel_path = ?`, vaultID, rel)
	return err
}

// Watch polls the vaults and re-indexes changed notes.
func (s *Store) Watch(ctx context.Context, cfg *config.Config, interval time.Duration, onChange func(Stats)) error {
	if interval <= 0 {
		interval = 3 * time.Second
	}
	if stats, err := s.EnsureFresh(ctx, cfg); err == nil && (stats.Indexed > 0 || stats.Removed > 0) && onChange != nil {
		onChange(stats)
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			stats, err := s.EnsureFresh(ctx, cfg)
			if err == nil && (stats.Indexed > 0 || stats.Removed > 0) && onChange != nil {
				onChange(stats)
			}
		}
	}
}

// DataGeneration returns the monotonically increasing data generation bumped by
// triggers on every chunk / vector / graph mutation (including external writers).
func (s *Store) DataGeneration(ctx context.Context) int64 {
	g, _ := s.DataGenerationErr(ctx)
	return g
}

// DataGenerationErr returns the current data generation or an error if the query
// failed (e.g. context cancelled or SQLITE_BUSY).
func (s *Store) DataGenerationErr(ctx context.Context) (int64, error) {
	var g int64
	if err := s.DB.QueryRowContext(ctx, `SELECT CAST(value AS INTEGER) FROM index_meta WHERE key = 'data_gen'`).Scan(&g); err != nil {
		return 0, err
	}
	return g, nil
}

// Meta reads an index_meta value ("" when missing).
func (s *Store) Meta(key string) string {
	var v string
	_ = s.DB.QueryRow(`SELECT value FROM index_meta WHERE key = ?`, key).Scan(&v)
	return v
}

func (s *Store) setMeta(ex execer, key, value string) error {
	_, err := ex.Exec(`INSERT INTO index_meta(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

// EncodeFloat32s serializes a float32 vector little-endian (legacy chunks.embedding format).
func EncodeFloat32s(v []float32) []byte {
	if len(v) == 0 {
		return nil
	}
	b := make([]byte, len(v)*4)
	for i, f := range v {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(f))
	}
	return b
}

// DecodeFloat32s parses EncodeFloat32s output (nil on malformed input).
func DecodeFloat32s(b []byte) []float32 {
	if len(b) == 0 || len(b)%4 != 0 {
		return nil
	}
	n := len(b) / 4
	out := make([]float32, n)
	for i := 0; i < n; i++ {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:]))
	}
	return out
}

func sqrt(x float64) float64 { return math.Sqrt(x) }
