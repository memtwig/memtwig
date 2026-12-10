package cloud

import (
	"bytes"
	"container/list"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/embed"
	"github.com/memtwig/memtwig/internal/index"
	"github.com/memtwig/memtwig/internal/mcp"
)

// SQLite DSN pragmas for the split per-tenant pool (modernc.org/sqlite, pure Go).
// The write handle is the only writer (MaxOpenConns 1, BEGIN IMMEDIATE); the read-only
// handle serves concurrent searches under the tenant read lock.
const (
	tenantWritePragmas = "_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)" +
		"&_pragma=synchronous(NORMAL)&_pragma=wal_autocheckpoint(500)&_pragma=journal_size_limit(8388608)" +
		"&_pragma=cache_size(-2000)&_pragma=mmap_size(33554432)&_pragma=temp_store(MEMORY)&_txlock=immediate"
	tenantReadPragmas = "mode=ro&_pragma=busy_timeout(5000)&_pragma=query_only(1)" +
		"&_pragma=cache_size(-1000)&_pragma=mmap_size(33554432)&_pragma=temp_store(MEMORY)"
	tenantReadMaxConns = 4
	// snapshotMaxAge bounds a cached working snapshot: its windows (7-day decisions,
	// handoff freshness) move with the clock even without writes.
	snapshotMaxAge = 5 * time.Minute
)

const (
	DefaultMaxOpenTenants = 128
	DefaultIdleTTL        = 15 * time.Minute
	DefaultVaultName      = "personal"
	DefaultMaxTenantBytes = 100 * 1024 * 1024 // 100 MiB per tenant
)

var (
	ErrInvalidTenantID = errors.New("invalid tenant_id")
	ErrManagerClosed   = errors.New("tenant manager closed")
	tenantIDPattern    = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
)

// ValidateTenantID enforces a strict allowlist to block path traversal and invalid filesystem names.
func ValidateTenantID(id string) error {
	if !tenantIDPattern.MatchString(id) {
		return fmt.Errorf("%w: %q", ErrInvalidTenantID, id)
	}
	return nil
}

type TenantManagerConfig struct {
	DataRoot   string
	MaxOpen    int
	IdleTTL    time.Duration
	Embeddings config.EmbeddingsConfig
	Now        func() time.Time
}

type TenantOptions struct {
	ReadOnly bool
}

// TenantContext holds the isolated filesystem paths, config, and SQLite index store for one tenant.
type TenantContext struct {
	TenantID string
	RootDir  string
	VaultDir string
	GitDir   string
	DBPath   string
	Cfg      *config.Config
	Store    *index.Store
	// IndexFresh is true when the caller may skip EnsureFresh (read path, clean index).
	IndexFresh bool

	entry *poolEntry
	now   func() time.Time
}

// WorkingSnapshot returns the cached get_context snapshot, rebuilding it when stale.
// The snapshot is sanitized so no private/ path reference ever reaches get_context.
func (tc *TenantContext) WorkingSnapshot() string {
	if tc == nil || tc.entry == nil {
		if tc == nil {
			return ""
		}
		return sanitizePrivateLines(mcp.BuildWorkingSnapshot(tc.VaultDir, time.Now()))
	}
	return tc.entry.cachedSnapshot(tc.now())
}

// ProfileSnippet returns the cached persona/profile.md (fallback SOUL.md) snippet.
func (tc *TenantContext) ProfileSnippet() string {
	if tc == nil {
		return ""
	}
	if tc.entry == nil {
		return sanitizePrivateLines(loadTenantProfileSnippet(tc))
	}
	return tc.entry.cachedProfile(tc)
}

type poolEntry struct {
	tenantID     string
	rootDir      string
	vaultDir     string
	gitDir       string
	dbPath       string
	store        *index.Store // write handle (MaxOpenConns 1, _txlock=immediate)
	readStore    *index.Store // read-only handle (mode=ro, MaxOpenConns 4); may equal store
	lastUsed     time.Time
	inUse        int
	closeOnLeave bool
	elem         *list.Element

	// dirtyIndex is set by every exclusive (write) section and cleared after EnsureFresh,
	// so clean reads skip the vault directory walk entirely.
	dirtyIndex atomic.Bool

	cacheMu       sync.Mutex
	snapshot      string
	snapshotAt    time.Time
	snapshotValid bool
	profile       string
	profileValid  bool
}

func (e *poolEntry) invalidateCaches() {
	e.cacheMu.Lock()
	e.snapshotValid = false
	e.profileValid = false
	e.snapshot, e.profile = "", ""
	e.cacheMu.Unlock()
}

func (e *poolEntry) cachedSnapshot(now time.Time) string {
	e.cacheMu.Lock()
	defer e.cacheMu.Unlock()
	if e.snapshotValid && now.Sub(e.snapshotAt) < snapshotMaxAge && !now.Before(e.snapshotAt) {
		return e.snapshot
	}
	e.snapshot = sanitizePrivateLines(mcp.BuildWorkingSnapshot(e.vaultDir, now))
	e.snapshotAt = now
	e.snapshotValid = true
	return e.snapshot
}

func (e *poolEntry) cachedProfile(tc *TenantContext) string {
	e.cacheMu.Lock()
	defer e.cacheMu.Unlock()
	if !e.profileValid {
		e.profile = sanitizePrivateLines(loadTenantProfileSnippet(tc))
		e.profileValid = true
	}
	return e.profile
}

// tenantLock is a per-tenant RWMutex with a reference count so idle entries can be pruned
// without two goroutines ever holding different locks for the same tenant.
type tenantLock struct {
	rw   sync.RWMutex
	refs int
}

// TenantManager manages isolated per-tenant vaults, SQLite WAL indexes, local git repos
// (stored outside the vault directory), per-tenant write locks, and an LRU/TTL pool of open SQLite stores.
type TenantManager struct {
	dataRoot   string
	maxOpen    int
	idleTTL    time.Duration
	embeddings config.EmbeddingsConfig
	now        func() time.Time

	mu     sync.Mutex
	closed bool
	pool   map[string]*poolEntry
	lru    *list.List // front = most recently used, back = least recently used
	locks  map[string]*tenantLock
}

func NewTenantManager(cfg TenantManagerConfig) (*TenantManager, error) {
	if strings.TrimSpace(cfg.DataRoot) == "" {
		return nil, errors.New("DataRoot is required")
	}
	absRoot, err := filepath.Abs(cfg.DataRoot)
	if err != nil {
		return nil, fmt.Errorf("resolve DataRoot: %w", err)
	}
	if err := os.MkdirAll(absRoot, 0o755); err != nil {
		return nil, fmt.Errorf("create DataRoot: %w", err)
	}
	maxOpen := cfg.MaxOpen
	if maxOpen <= 0 {
		maxOpen = DefaultMaxOpenTenants
	}
	idleTTL := cfg.IdleTTL
	if idleTTL <= 0 {
		idleTTL = DefaultIdleTTL
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	emb := cfg.Embeddings
	if emb.Provider == "" {
		emb.Provider = "none"
	}
	if emb.Provider == "stub" && emb.CosineThreshold <= 0 {
		emb.CosineThreshold = embed.StubCosineThreshold
	}
	return &TenantManager{
		dataRoot:   absRoot,
		maxOpen:    maxOpen,
		idleTTL:    idleTTL,
		embeddings: emb,
		now:        nowFn,
		pool:       make(map[string]*poolEntry),
		lru:        list.New(),
		locks:      make(map[string]*tenantLock),
	}, nil
}

// EmbeddingsConfig returns the configured cloud embeddings settings for async worker use.
func (m *TenantManager) EmbeddingsConfig() config.EmbeddingsConfig {
	return m.embeddings
}

func (m *TenantManager) tenantDirs(tenantID string) (rootDir, vaultDir, gitDir, dbPath string, err error) {
	if err := ValidateTenantID(tenantID); err != nil {
		return "", "", "", "", err
	}
	rootDir = filepath.Join(m.dataRoot, tenantID)
	cleanRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return "", "", "", "", err
	}
	if !strings.HasPrefix(cleanRoot, m.dataRoot+string(os.PathSeparator)) {
		return "", "", "", "", fmt.Errorf("%w: path escape", ErrInvalidTenantID)
	}
	vaultDir = filepath.Join(cleanRoot, "vault")
	gitDir = filepath.Join(cleanRoot, "git")
	dbPath = filepath.Join(cleanRoot, "index.db")
	return cleanRoot, vaultDir, gitDir, dbPath, nil
}

// acquireLock returns the tenant's lock with its reference count raised; pair with releaseLock.
func (m *TenantManager) acquireLock(tenantID string) (*tenantLock, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, ErrManagerClosed
	}
	lk, ok := m.locks[tenantID]
	if !ok {
		lk = &tenantLock{}
		m.locks[tenantID] = lk
	}
	lk.refs++
	return lk, nil
}

func (m *TenantManager) releaseLock(lk *tenantLock) {
	m.mu.Lock()
	lk.refs--
	m.mu.Unlock()
}

// pruneLocksLocked drops lock entries nobody references for tenants with no pooled store.
func (m *TenantManager) pruneLocksLocked() {
	for id, lk := range m.locks {
		if lk.refs == 0 {
			if _, open := m.pool[id]; !open {
				delete(m.locks, id)
			}
		}
	}
}

// LockCount returns the number of tracked per-tenant lock entries (for tests and metrics).
func (m *TenantManager) LockCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.locks)
}

func (m *TenantManager) buildTenantConfig(vaultDir string, readOnly bool) *config.Config {
	cfg := config.Default()
	// Embeddings run asynchronously in the embed worker; keep Provider="none" on request-path configs
	// so MCP EnsureFresh never blocks on external embedding HTTP calls.
	// Keep the default cosine threshold: cloud memory_search reuses it with the query provider.
	cfg.Embeddings = config.EmbeddingsConfig{Provider: "none", CosineThreshold: cfg.Embeddings.CosineThreshold}
	writeMode := "direct"
	if readOnly {
		writeMode = "readonly"
	}
	cfg.Vaults[DefaultVaultName] = config.VaultConfig{
		Path:          vaultDir,
		Kind:          "personal",
		DefaultWrite:  writeMode,
		AlwaysInclude: []string{"**"},
		MaxNoteBytes:  8192,
	}
	return cfg
}

// EnsureTenant initializes the tenant's directory, isolated git repository, and SQLite WAL index.
func (m *TenantManager) EnsureTenant(ctx context.Context, tenantID string) error {
	return m.WithTenant(ctx, tenantID, TenantOptions{}, func(_ *TenantContext) error {
		return nil
	})
}

// WithTenant acquires the per-tenant write lock, opens or reuses the tenant's pooled SQLite
// write store, ensures the vault directory and isolated git repo exist, and runs fn.
// Every exclusive section marks the index dirty and drops the cached working snapshot,
// since writes, imports, curation and git reverts all change the vault behind the index.
func (m *TenantManager) WithTenant(ctx context.Context, tenantID string, opts TenantOptions, fn func(*TenantContext) error) error {
	rootDir, vaultDir, gitDir, dbPath, err := m.tenantDirs(tenantID)
	if err != nil {
		return err
	}
	lk, err := m.acquireLock(tenantID)
	if err != nil {
		return err
	}
	defer m.releaseLock(lk)
	lk.rw.Lock()
	defer lk.rw.Unlock()

	entry, err := m.acquireEntry(ctx, tenantID, rootDir, vaultDir, gitDir, dbPath)
	if err != nil {
		return err
	}
	defer m.releaseEntry(entry)
	defer func() {
		entry.dirtyIndex.Store(true)
		entry.invalidateCaches()
	}()
	return fn(m.newTenantContext(entry, opts, entry.store, false))
}

// WithTenantRead runs fn under the tenant's shared read lock with the read-only SQLite handle.
// When the index is dirty (or the tenant is not pooled yet) it first takes the write lock once,
// refreshes the index with the write handle and runs fn there; afterwards reads are lock-shared
// and skip EnsureFresh (TenantContext.IndexFresh=true). fn must not write to the vault.
func (m *TenantManager) WithTenantRead(ctx context.Context, tenantID string, opts TenantOptions, fn func(*TenantContext) error) error {
	rootDir, vaultDir, gitDir, dbPath, err := m.tenantDirs(tenantID)
	if err != nil {
		return err
	}
	lk, err := m.acquireLock(tenantID)
	if err != nil {
		return err
	}
	defer m.releaseLock(lk)

	lk.rw.RLock()
	if entry, ok := m.peekEntry(tenantID); ok {
		if !entry.dirtyIndex.Load() {
			defer lk.rw.RUnlock()
			defer m.releaseEntry(entry)
			return fn(m.newTenantContext(entry, opts, entry.readStore, true))
		}
		m.releaseEntry(entry)
	}
	lk.rw.RUnlock()

	// Slow path: exclusive refresh, then serve this read with the fresh write handle.
	lk.rw.Lock()
	defer lk.rw.Unlock()
	entry, err := m.acquireEntry(ctx, tenantID, rootDir, vaultDir, gitDir, dbPath)
	if err != nil {
		return err
	}
	defer m.releaseEntry(entry)
	fresh := !entry.dirtyIndex.Load()
	if !fresh {
		cfg := m.buildTenantConfig(entry.vaultDir, true)
		if _, ferr := entry.store.EnsureFresh(ctx, cfg); ferr == nil {
			entry.dirtyIndex.Store(false)
			fresh = true
		}
	}
	return fn(m.newTenantContext(entry, opts, entry.store, fresh))
}

func (m *TenantManager) newTenantContext(entry *poolEntry, opts TenantOptions, st *index.Store, fresh bool) *TenantContext {
	return &TenantContext{
		TenantID:   entry.tenantID,
		RootDir:    entry.rootDir,
		VaultDir:   entry.vaultDir,
		GitDir:     entry.gitDir,
		DBPath:     entry.dbPath,
		Cfg:        m.buildTenantConfig(entry.vaultDir, opts.ReadOnly),
		Store:      st,
		IndexFresh: fresh,
		entry:      entry,
		now:        m.now,
	}
}

// MarkTenantDirty forces the next read to refresh the tenant index and snapshot
// (for writers that bypass WithTenant).
func (m *TenantManager) MarkTenantDirty(tenantID string) {
	m.mu.Lock()
	e, ok := m.pool[tenantID]
	m.mu.Unlock()
	if ok {
		e.dirtyIndex.Store(true)
		e.invalidateCaches()
	}
}

// peekEntry pins an already pooled entry without opening anything.
func (m *TenantManager) peekEntry(tenantID string) (*poolEntry, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, false
	}
	e, ok := m.pool[tenantID]
	if !ok {
		return nil, false
	}
	e.inUse++
	e.lastUsed = m.now()
	m.lru.MoveToFront(e.elem)
	return e, true
}

// openTenantStores opens the write handle (schema via index.Open, then the tuned DSN)
// and the read-only handle; the read handle falls back to the write one on failure.
func openTenantStores(ctx context.Context, dbPath string) (*index.Store, *index.Store, error) {
	st, err := index.Open(dbPath)
	if err != nil {
		return nil, nil, err
	}
	_ = st.DB.Close()
	writeDB, err := sql.Open("sqlite", dbPath+"?"+tenantWritePragmas)
	if err != nil {
		return nil, nil, err
	}
	writeDB.SetMaxOpenConns(1)
	writeDB.SetMaxIdleConns(1)
	if err := writeDB.PingContext(ctx); err != nil {
		_ = writeDB.Close()
		return nil, nil, err
	}
	writeStore := &index.Store{DB: writeDB, Path: dbPath}

	readDB, err := sql.Open("sqlite", "file:"+dbPath+"?"+tenantReadPragmas)
	if err == nil {
		readDB.SetMaxOpenConns(tenantReadMaxConns)
		readDB.SetMaxIdleConns(tenantReadMaxConns)
		if err = readDB.PingContext(ctx); err != nil {
			_ = readDB.Close()
		}
	}
	if err != nil {
		return writeStore, writeStore, nil
	}
	return writeStore, &index.Store{DB: readDB, Path: dbPath}, nil
}

// closeEntryStores truncates the WAL (so idle tenants do not carry WAL bytes against the
// quota) and closes both handles.
func closeEntryStores(e *poolEntry) error {
	if e == nil || e.store == nil {
		return nil
	}
	if e.readStore != nil && e.readStore != e.store {
		_ = e.readStore.Close()
	}
	if e.store.DB != nil {
		_, _ = e.store.DB.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	}
	return e.store.Close()
}

func (m *TenantManager) acquireEntry(ctx context.Context, tenantID, rootDir, vaultDir, gitDir, dbPath string) (*poolEntry, error) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, ErrManagerClosed
	}
	if e, ok := m.pool[tenantID]; ok {
		e.inUse++
		e.lastUsed = m.now()
		m.lru.MoveToFront(e.elem)
		m.mu.Unlock()
		return e, nil
	}
	m.mu.Unlock()

	if err := os.MkdirAll(vaultDir, 0o755); err != nil {
		return nil, fmt.Errorf("mkdir vault: %w", err)
	}
	if err := ensureGitRepo(ctx, gitDir, vaultDir); err != nil {
		return nil, fmt.Errorf("init tenant git: %w", err)
	}
	if err := recoverInterruptedRevert(ctx, gitDir, vaultDir); err != nil {
		return nil, err
	}
	st, readSt, err := openTenantStores(ctx, dbPath)
	if err != nil {
		return nil, fmt.Errorf("open tenant index: %w", err)
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		_ = closeEntryStores(&poolEntry{store: st, readStore: readSt})
		return nil, ErrManagerClosed
	}
	if existing, ok := m.pool[tenantID]; ok {
		// Another caller pooled this tenant while we were opening: keep theirs.
		existing.inUse++
		existing.lastUsed = m.now()
		m.lru.MoveToFront(existing.elem)
		m.mu.Unlock()
		_ = closeEntryStores(&poolEntry{store: st, readStore: readSt})
		return existing, nil
	}
	e := &poolEntry{
		tenantID:  tenantID,
		rootDir:   rootDir,
		vaultDir:  vaultDir,
		gitDir:    gitDir,
		dbPath:    dbPath,
		store:     st,
		readStore: readSt,
		lastUsed:  m.now(),
		inUse:     1,
	}
	e.dirtyIndex.Store(true) // a freshly opened index may lag the vault
	e.elem = m.lru.PushFront(e)
	m.pool[tenantID] = e
	toClose := m.evictLocked()
	m.mu.Unlock()

	for _, victim := range toClose {
		_ = closeEntryStores(victim)
	}
	return e, nil
}

func (m *TenantManager) releaseEntry(e *poolEntry) {
	var toClose []*poolEntry
	m.mu.Lock()
	e.inUse--
	e.lastUsed = m.now()
	if e.inUse == 0 && e.closeOnLeave {
		toClose = append(toClose, e)
	}
	toClose = append(toClose, m.evictLocked()...)
	m.mu.Unlock()

	for _, victim := range toClose {
		_ = closeEntryStores(victim)
	}
}

// EvictIdle closes pooled SQLite stores that have been idle longer than IdleTTL
// (checkpointing their WAL to zero bytes) and prunes unused per-tenant lock entries.
func (m *TenantManager) EvictIdle() int {
	m.mu.Lock()
	toClose := m.evictLocked()
	m.pruneLocksLocked()
	m.mu.Unlock()
	for _, victim := range toClose {
		_ = closeEntryStores(victim)
	}
	return len(toClose)
}

func (m *TenantManager) evictLocked() []*poolEntry {
	var toClose []*poolEntry
	now := m.now()

	for elem := m.lru.Back(); elem != nil; {
		prev := elem.Prev()
		e := elem.Value.(*poolEntry)
		if e.inUse == 0 && m.idleTTL > 0 && now.Sub(e.lastUsed) >= m.idleTTL {
			m.lru.Remove(elem)
			delete(m.pool, e.tenantID)
			toClose = append(toClose, e)
		}
		elem = prev
	}

	for len(m.pool) > m.maxOpen {
		evicted := false
		for elem := m.lru.Back(); elem != nil; elem = elem.Prev() {
			e := elem.Value.(*poolEntry)
			if e.inUse == 0 {
				m.lru.Remove(elem)
				delete(m.pool, e.tenantID)
				toClose = append(toClose, e)
				evicted = true
				break
			}
		}
		if !evicted {
			break
		}
	}
	return toClose
}

// OpenCount returns the number of currently open pooled tenant stores.
func (m *TenantManager) OpenCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.pool)
}

// Close shuts down the manager and closes all idle pooled SQLite stores.
func (m *TenantManager) Close() error {
	m.mu.Lock()
	m.closed = true
	var toClose []*poolEntry
	for _, e := range m.pool {
		if e.inUse == 0 {
			toClose = append(toClose, e)
		} else {
			e.closeOnLeave = true
		}
	}
	m.pool = make(map[string]*poolEntry)
	m.lru.Init()
	m.mu.Unlock()

	var firstErr error
	for _, e := range toClose {
		if err := closeEntryStores(e); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// CommitTenant stages all changes in the tenant vault and creates an atomic git commit.
// Returns ("", nil) when there are no changes to commit.
func (m *TenantManager) CommitTenant(ctx context.Context, tenantID, message string) (string, error) {
	if strings.TrimSpace(message) == "" {
		message = "vault update"
	}
	var sha string
	err := m.WithTenant(ctx, tenantID, TenantOptions{}, func(tc *TenantContext) error {
		var cErr error
		sha, cErr = gitCommitAll(ctx, tc.GitDir, tc.VaultDir, message)
		return cErr
	})
	return sha, err
}

// CommitCurator creates a curator-prefixed git commit in the tenant vault so it can be reverted cleanly.
func (m *TenantManager) CommitCurator(ctx context.Context, tenantID, summary string) (string, error) {
	msg := formatCuratorCommitMsg(summary)
	return m.CommitTenant(ctx, tenantID, msg)
}

func formatCuratorCommitMsg(summary string) string {
	msg := strings.TrimSpace(summary)
	if msg == "" {
		msg = "nightly run"
	}
	if !strings.HasPrefix(msg, "curator:") {
		msg = "curator: " + msg
	}
	return msg
}

// TenantStorageBytes returns the size of all regular files under a tenant root
// (vault/, git/, index.db and its WAL). Counting the whole root keeps git history
// and the index inside the quota, whatever path produced the commits (Ugo R4).
func TenantStorageBytes(rootDir string) (int64, error) {
	var total int64
	err := filepath.WalkDir(rootDir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if info.Mode().IsRegular() {
			total += info.Size()
		}
		return nil
	})
	return total, err
}

func ensureGitRepo(ctx context.Context, gitDir, vaultDir string) error {
	if _, err := os.Stat(filepath.Join(gitDir, "HEAD")); err == nil {
		return nil
	}
	if err := os.MkdirAll(gitDir, 0o700); err != nil {
		return err
	}
	if _, err := runGit(ctx, gitDir, vaultDir, "init", "-b", "main"); err != nil {
		if _, err2 := runGit(ctx, gitDir, vaultDir, "init"); err2 != nil {
			return err
		}
	}
	if _, err := runGit(ctx, gitDir, vaultDir, "config", "user.name", "Memtwig Cloud"); err != nil {
		return err
	}
	if _, err := runGit(ctx, gitDir, vaultDir, "config", "user.email", "cloud@memtwig.com"); err != nil {
		return err
	}
	if _, err := runGit(ctx, gitDir, vaultDir, "config", "commit.gpgsign", "false"); err != nil {
		return err
	}
	return nil
}

const (
	gitCommandTimeout = 2 * time.Minute
	gitKillDelay      = 10 * time.Second
)

// clearStaleGitLocks removes git lock files left by a git process that died (crash, OOM,
// SIGKILL at container stop). Callers must hold the tenant lock: every git command for a
// tenant runs under it in this single process, so any lock file found here is stale.
func clearStaleGitLocks(gitDir string) error {
	for _, name := range []string{"index.lock", "HEAD.lock", "ORIG_HEAD.lock"} {
		if err := os.Remove(filepath.Join(gitDir, name)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return filepath.WalkDir(filepath.Join(gitDir, "refs"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), ".lock") {
			if rmErr := os.Remove(path); rmErr != nil && !os.IsNotExist(rmErr) {
				return rmErr
			}
		}
		return nil
	})
}

func gitCommitAll(ctx context.Context, gitDir, vaultDir, message string) (string, error) {
	if err := clearStaleGitLocks(gitDir); err != nil {
		return "", fmt.Errorf("clear stale git locks: %w", err)
	}
	if _, err := runGit(ctx, gitDir, vaultDir, "add", "-A"); err != nil {
		return "", err
	}
	status, err := runGit(ctx, gitDir, vaultDir, "status", "--porcelain")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(status) == "" {
		return "", nil
	}
	if _, err := runGit(ctx, gitDir, vaultDir, "commit", "-m", message, "--no-gpg-sign"); err != nil {
		return "", err
	}
	sha, err := runGit(ctx, gitDir, vaultDir, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(sha), nil
}

// compactTenantGit runs gitGCPrune only when the repository holds loose or garbage objects,
// so a tenant that stays over quota does not pay a full gc on every rejected write.
func compactTenantGit(ctx context.Context, gitDir, vaultDir string) (bool, error) {
	out, err := runGit(ctx, gitDir, vaultDir, "count-objects", "-v")
	if err != nil {
		return false, err
	}
	dirty := false
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), ": ")
		if !ok || v == "0" {
			continue
		}
		switch k {
		case "count", "prune-packable", "garbage":
			dirty = true
		}
	}
	if !dirty {
		return false, nil
	}
	return true, gitGCPrune(ctx, gitDir, vaultDir)
}

// gitGCPrune repacks the tenant repository and drops unreachable objects now, so deleted
// notes stop counting against the quota once nothing references them. Caller holds the
// tenant lock; runs synchronously.
func gitGCPrune(ctx context.Context, gitDir, vaultDir string) error {
	if err := clearStaleGitLocks(gitDir); err != nil {
		return err
	}
	if _, err := runGit(ctx, gitDir, vaultDir, "reflog", "expire", "--expire=now", "--all"); err != nil {
		return err
	}
	_, err := runGit(ctx, gitDir, vaultDir, "gc", "--prune=now", "--quiet")
	return err
}

// recoverInterruptedRevert clears revert state left by a process that died mid-revert. It
// runs when a tenant is first opened in this process, before any write can touch the vault,
// so aborting cannot roll back notes written after the crash (Ugo, export.go revert).
func recoverInterruptedRevert(ctx context.Context, gitDir, vaultDir string) error {
	if _, err := os.Stat(filepath.Join(gitDir, "REVERT_HEAD")); err != nil {
		if _, sErr := os.Stat(filepath.Join(gitDir, "sequencer")); sErr != nil {
			return nil
		}
	}
	if err := clearStaleGitLocks(gitDir); err != nil {
		return err
	}
	if _, err := runGit(ctx, gitDir, vaultDir, "revert", "--abort"); err != nil {
		// Never leave the tenant stuck: forget the sequencer state, keep the working tree.
		if _, qErr := runGit(ctx, gitDir, vaultDir, "revert", "--quit"); qErr != nil {
			return fmt.Errorf("recover interrupted revert: %v; %w", err, qErr)
		}
	}
	return nil
}

func runGit(ctx context.Context, gitDir, vaultDir string, args ...string) (string, error) {
	fullArgs := append([]string{
		"-c", "core.fsmonitor=false",
		"-c", "core.hooksPath=/dev/null",
		// No detached auto gc/maintenance: it would outlive runGit, run outside the tenant
		// lock and hold ref locks that clearStaleGitLocks then deletes (Vera V2).
		"-c", "gc.autoDetach=false",
		"-c", "maintenance.autoDetach=false",
		"--git-dir=" + gitDir,
		"--work-tree=" + vaultDir,
	}, args...)
	// Detach from request/shutdown cancellation: killing git mid-write leaves index.lock behind
	// and breaks every later commit/revert for the tenant (Vera N3). Bound it with its own
	// timeout instead, and on timeout send SIGTERM first so git cleans up its lock files.
	gitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), gitCommandTimeout)
	defer cancel()
	cmd := exec.CommandContext(gitCtx, "git", fullArgs...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = gitKillDelay
	cmd.Dir = vaultDir
	// Scrub process environment completely so git never inherits secrets (DATABASE_URL, STRIPE_*, JWT keys)
	// or host git configuration.
	cmd.Env = []string{
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"HOME=" + filepath.Dir(gitDir),
		"LANG=C.UTF-8",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}
