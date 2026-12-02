package cloud

import (
	"bytes"
	"container/list"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/index"
)

const (
	DefaultMaxOpenTenants = 128
	DefaultIdleTTL        = 15 * time.Minute
	DefaultVaultName      = "personal"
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
	DBPath   string
	Cfg      *config.Config
	Store    *index.Store
}

type poolEntry struct {
	tenantID     string
	rootDir      string
	vaultDir     string
	dbPath       string
	store        *index.Store
	lastUsed     time.Time
	inUse        int
	closeOnLeave bool
	elem         *list.Element
}

// TenantManager manages isolated per-tenant vaults, SQLite WAL indexes, local git repos,
// per-tenant write locks, and an LRU/TTL pool of open SQLite stores.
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
	locks  map[string]*sync.Mutex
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
	return &TenantManager{
		dataRoot:   absRoot,
		maxOpen:    maxOpen,
		idleTTL:    idleTTL,
		embeddings: emb,
		now:        nowFn,
		pool:       make(map[string]*poolEntry),
		lru:        list.New(),
		locks:      make(map[string]*sync.Mutex),
	}, nil
}

func (m *TenantManager) tenantDirs(tenantID string) (rootDir, vaultDir, dbPath string, err error) {
	if err := ValidateTenantID(tenantID); err != nil {
		return "", "", "", err
	}
	rootDir = filepath.Join(m.dataRoot, tenantID)
	cleanRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return "", "", "", err
	}
	if !strings.HasPrefix(cleanRoot, m.dataRoot+string(os.PathSeparator)) {
		return "", "", "", fmt.Errorf("%w: path escape", ErrInvalidTenantID)
	}
	vaultDir = filepath.Join(cleanRoot, "vault")
	dbPath = filepath.Join(cleanRoot, "index.db")
	return cleanRoot, vaultDir, dbPath, nil
}

func (m *TenantManager) tenantLock(tenantID string) (*sync.Mutex, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, ErrManagerClosed
	}
	lk, ok := m.locks[tenantID]
	if !ok {
		lk = &sync.Mutex{}
		m.locks[tenantID] = lk
	}
	return lk, nil
}

func (m *TenantManager) buildTenantConfig(vaultDir string, readOnly bool) *config.Config {
	cfg := config.Default()
	cfg.Embeddings = m.embeddings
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

// EnsureTenant initializes the tenant's directory, local git repository, and SQLite WAL index.
func (m *TenantManager) EnsureTenant(ctx context.Context, tenantID string) error {
	return m.WithTenant(ctx, tenantID, TenantOptions{}, func(_ *TenantContext) error {
		return nil
	})
}

// WithTenant acquires the per-tenant lock, opens or reuses the tenant's pooled SQLite store,
// ensures the vault directory and local git repo exist, and runs fn.
func (m *TenantManager) WithTenant(ctx context.Context, tenantID string, opts TenantOptions, fn func(*TenantContext) error) error {
	rootDir, vaultDir, dbPath, err := m.tenantDirs(tenantID)
	if err != nil {
		return err
	}
	lk, err := m.tenantLock(tenantID)
	if err != nil {
		return err
	}
	lk.Lock()
	defer lk.Unlock()

	entry, err := m.acquireEntry(ctx, tenantID, rootDir, vaultDir, dbPath)
	if err != nil {
		return err
	}
	defer m.releaseEntry(entry)

	tc := &TenantContext{
		TenantID: tenantID,
		RootDir:  entry.rootDir,
		VaultDir: entry.vaultDir,
		DBPath:   entry.dbPath,
		Cfg:      m.buildTenantConfig(entry.vaultDir, opts.ReadOnly),
		Store:    entry.store,
	}
	return fn(tc)
}

func (m *TenantManager) acquireEntry(ctx context.Context, tenantID, rootDir, vaultDir, dbPath string) (*poolEntry, error) {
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

	// Initialize filesystem, git repo, and SQLite outside the global manager mutex
	// (the per-tenant lock is already held by the caller).
	if err := os.MkdirAll(vaultDir, 0o755); err != nil {
		return nil, fmt.Errorf("mkdir vault: %w", err)
	}
	if err := ensureGitRepo(ctx, vaultDir); err != nil {
		return nil, fmt.Errorf("init tenant git: %w", err)
	}
	st, err := index.Open(dbPath)
	if err != nil {
		return nil, fmt.Errorf("open tenant index: %w", err)
	}
	_, _ = st.DB.ExecContext(ctx, `PRAGMA busy_timeout = 5000`)

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		_ = st.Close()
		return nil, ErrManagerClosed
	}
	e := &poolEntry{
		tenantID: tenantID,
		rootDir:  rootDir,
		vaultDir: vaultDir,
		dbPath:   dbPath,
		store:    st,
		lastUsed: m.now(),
		inUse:    1,
	}
	e.elem = m.lru.PushFront(e)
	m.pool[tenantID] = e
	toClose := m.evictLocked()
	m.mu.Unlock()

	for _, victim := range toClose {
		_ = victim.store.Close()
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
		_ = victim.store.Close()
	}
}

// EvictIdle closes pooled SQLite stores that have been idle longer than IdleTTL.
func (m *TenantManager) EvictIdle() int {
	m.mu.Lock()
	toClose := m.evictLocked()
	m.mu.Unlock()
	for _, victim := range toClose {
		_ = victim.store.Close()
	}
	return len(toClose)
}

func (m *TenantManager) evictLocked() []*poolEntry {
	var toClose []*poolEntry
	now := m.now()

	// 1. Evict idle entries past IdleTTL.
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

	// 2. Enforce MaxOpen capacity by evicting least recently used idle entries.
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
		if err := e.store.Close(); err != nil && firstErr == nil {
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
		sha, cErr = gitCommitAll(ctx, tc.VaultDir, message)
		return cErr
	})
	return sha, err
}

// CommitCurator creates a curator-prefixed git commit in the tenant vault so it can be reverted cleanly.
func (m *TenantManager) CommitCurator(ctx context.Context, tenantID, summary string) (string, error) {
	msg := strings.TrimSpace(summary)
	if msg == "" {
		msg = "nightly run"
	}
	if !strings.HasPrefix(msg, "curator:") {
		msg = "curator: " + msg
	}
	return m.CommitTenant(ctx, tenantID, msg)
}

func ensureGitRepo(ctx context.Context, dir string) error {
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		return nil
	}
	if _, err := runGit(ctx, dir, "init", "-b", "main"); err != nil {
		// Fallback for older git versions without -b
		if _, err2 := runGit(ctx, dir, "init"); err2 != nil {
			return err
		}
	}
	if _, err := runGit(ctx, dir, "config", "user.name", "Memtwig Cloud"); err != nil {
		return err
	}
	if _, err := runGit(ctx, dir, "config", "user.email", "cloud@memtwig.com"); err != nil {
		return err
	}
	if _, err := runGit(ctx, dir, "config", "commit.gpgsign", "false"); err != nil {
		return err
	}
	return nil
}

func gitCommitAll(ctx context.Context, dir, message string) (string, error) {
	if _, err := runGit(ctx, dir, "add", "-A"); err != nil {
		return "", err
	}
	status, err := runGit(ctx, dir, "status", "--porcelain")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(status) == "" {
		return "", nil
	}
	if _, err := runGit(ctx, dir, "commit", "-m", message, "--no-gpg-sign"); err != nil {
		return "", err
	}
	sha, err := runGit(ctx, dir, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(sha), nil
}

func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	// Prevent host git config or hooks from interfering with tenant repos.
	cmd.Env = append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_NOSYSTEM=1",
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}
