package cloud

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/curator"
	"github.com/memtwig/memtwig/internal/embed"
	"github.com/memtwig/memtwig/internal/index"
)

const (
	DefaultJobLeaseTimeout = 10 * time.Minute
	jobCleanupTimeout      = 5 * time.Second
)

type WorkerPoolConfig struct {
	Store          ControlPlaneStore
	Tenants        *TenantManager
	Embedder       embed.Provider // optional; falls back to embed.New(tenants.EmbeddingsConfig())
	LLM            config.LLMConfig
	Workers        int
	PollInterval   time.Duration
	LeaseTimeout   time.Duration
	BaseBackoff    time.Duration
	MaxBackoff     time.Duration
	WorkerID       string
	MaxTenantBytes int64
	Now            func() time.Time
}

type WorkerPool struct {
	store          ControlPlaneStore
	tenants        *TenantManager
	embedder       embed.Provider
	llm            config.LLMConfig
	workers        int
	pollInterval   time.Duration
	leaseTimeout   time.Duration
	baseBackoff    time.Duration
	maxBackoff     time.Duration
	workerID       string
	maxTenantBytes int64
	now            func() time.Time

	wg sync.WaitGroup
}

func NewWorkerPool(cfg WorkerPoolConfig) (*WorkerPool, error) {
	if cfg.Store == nil {
		return nil, errors.New("Store is required")
	}
	if cfg.Tenants == nil {
		return nil, errors.New("Tenants is required")
	}
	workers := cfg.Workers
	if workers <= 0 {
		workers = 2
	}
	poll := cfg.PollInterval
	if poll <= 0 {
		poll = 2 * time.Second
	}
	lease := cfg.LeaseTimeout
	if lease <= 0 {
		lease = DefaultJobLeaseTimeout
	}
	baseBackoff := cfg.BaseBackoff
	if baseBackoff <= 0 {
		baseBackoff = 30 * time.Second
	}
	maxBackoff := cfg.MaxBackoff
	if maxBackoff <= 0 {
		maxBackoff = time.Hour
	}
	workerID := strings.TrimSpace(cfg.WorkerID)
	if workerID == "" {
		workerID = randomID("wrk")
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &WorkerPool{
		store:          cfg.Store,
		tenants:        cfg.Tenants,
		embedder:       cfg.Embedder,
		llm:            cfg.LLM,
		workers:        workers,
		pollInterval:   poll,
		leaseTimeout:   lease,
		baseBackoff:    baseBackoff,
		maxBackoff:     maxBackoff,
		workerID:       workerID,
		maxTenantBytes: cfg.MaxTenantBytes,
		now:            nowFn,
	}, nil
}

// OnTenantMutated marks the tenant dirty in the control plane and enqueues a deduplicated embed job.
func (p *WorkerPool) OnTenantMutated(ctx context.Context, tenantID string) {
	now := p.now().UTC()
	if err := p.store.MarkTenantDirty(ctx, tenantID, now); err != nil {
		log.Printf("[cloud-worker] mark dirty failed tenant=%s: %v", tenantID, err)
	}
	_, err := p.store.EnqueueJob(ctx, Job{
		ID:          randomID("job"),
		TenantID:    tenantID,
		Kind:        "embed",
		Status:      "queued",
		MaxAttempts: 3,
		RunAfter:    now,
		DedupeKey:   "embed:" + tenantID,
		CreatedAt:   now,
		UpdatedAt:   now,
	})
	if err != nil {
		log.Printf("[cloud-worker] enqueue embed failed tenant=%s: %v", tenantID, err)
	}
}

// EnqueueCurateJob enqueues a deduplicated curate job for a single tenant.
// Returns true if a new job was enqueued, false if one is already queued.
func (p *WorkerPool) EnqueueCurateJob(ctx context.Context, tenantID string) (bool, error) {
	now := p.now().UTC()
	return p.store.EnqueueJob(ctx, Job{
		ID:          randomID("job"),
		TenantID:    tenantID,
		Kind:        "curate",
		Status:      "queued",
		MaxAttempts: 3,
		RunAfter:    now,
		DedupeKey:   "curate:" + tenantID,
		CreatedAt:   now,
		UpdatedAt:   now,
	})
}

// EnqueueDirtyCurateJobs enqueues deduplicated curate jobs only for active tenants with dirty_since set.
func (p *WorkerPool) EnqueueDirtyCurateJobs(ctx context.Context) (int, error) {
	tenants, err := p.store.ListDirtyActiveTenants(ctx)
	if err != nil {
		return 0, err
	}
	enqueued := 0
	for _, t := range tenants {
		ok, err := p.EnqueueCurateJob(ctx, t.ID)
		if err != nil {
			return enqueued, err
		}
		if ok {
			enqueued++
		}
	}
	return enqueued, nil
}

// Start launches the worker goroutines. Cancel ctx and call Wait() for clean shutdown.
func (p *WorkerPool) Start(ctx context.Context) {
	for i := 0; i < p.workers; i++ {
		id := fmt.Sprintf("%s-%d", p.workerID, i+1)
		p.wg.Add(1)
		go func(wid string) {
			defer p.wg.Done()
			p.loop(ctx, wid)
		}(id)
	}
}

// Wait blocks until all worker goroutines have exited.
func (p *WorkerPool) Wait() {
	p.wg.Wait()
}

func (p *WorkerPool) loop(ctx context.Context, wid string) {
	ticker := time.NewTicker(p.pollInterval)
	defer ticker.Stop()

	for {
		if ctx.Err() != nil {
			return
		}
		processed, err := p.ProcessOnce(ctx, wid)
		if err != nil && ctx.Err() == nil {
			log.Printf("[cloud-worker] worker=%s err=%v", wid, err)
		}
		if processed {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// ProcessOnce claims and executes at most one queued (or stale running) job.
// Finalization uses context.WithoutCancel with a 5s timeout so SIGTERM never leaves jobs stuck in running (Vera #2).
func (p *WorkerPool) ProcessOnce(ctx context.Context, workerID string) (bool, error) {
	if workerID == "" {
		workerID = p.workerID
	}
	now := p.now().UTC()
	job, ok, err := p.store.ClaimNextJob(ctx, workerID, []string{"embed", "curate", "import"}, p.leaseTimeout, now)
	if err != nil || !ok {
		return false, err
	}

	var runErr error
	switch job.Kind {
	case "embed":
		runErr = p.runEmbedJob(ctx, job)
	case "curate":
		runErr = p.runCurateJob(ctx, job)
	case "import":
		runErr = p.runImportJob(ctx, job)
	default:
		runErr = fmt.Errorf("unsupported job kind %q", job.Kind)
	}

	finCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), jobCleanupTimeout)
	defer cancel()

	doneAt := p.now().UTC()
	if runErr != nil {
		backoff := p.backoffForAttempt(job.Attempts)
		permanent := job.Attempts >= job.MaxAttempts
		if err := p.store.FailJob(finCtx, job.ID, runErr.Error(), doneAt.Add(backoff), permanent, doneAt); err != nil {
			log.Printf("[cloud-worker] job=%s tenant=%s: record failure: %v (job stays running until lease expiry)", job.ID, job.TenantID, err)
			return true, errors.Join(runErr, fmt.Errorf("record job failure: %w", err))
		}
		return true, runErr
	}
	if err := p.store.CompleteJob(finCtx, job.ID, doneAt); err != nil {
		return true, err
	}
	return true, nil
}

func (p *WorkerPool) backoffForAttempt(attempt int) time.Duration {
	if attempt <= 1 {
		return p.baseBackoff
	}
	d := p.baseBackoff << (attempt - 1)
	if d > p.maxBackoff || d <= 0 {
		return p.maxBackoff
	}
	return d
}

// runEmbedJob refreshes FTS5 chunks under lock, runs external embedding HTTP calls OUTSIDE the tenant lock,
// and writes resulting vectors back under lock (Vera #8).
func (p *WorkerPool) runEmbedJob(ctx context.Context, job Job) error {
	type pendingChunk struct {
		id   int64
		text string
	}
	var pending []pendingChunk

	// 1. Refresh FTS5 index (Embeddings.Provider="none") and collect unembedded chunks under lock.
	err := p.tenants.WithTenant(ctx, job.TenantID, TenantOptions{}, func(tc *TenantContext) error {
		if _, err := tc.Store.EnsureFresh(ctx, tc.Cfg); err != nil {
			return fmt.Errorf("ensure fresh index: %w", err)
		}
		rows, err := tc.Store.DB.QueryContext(ctx,
			`SELECT id, heading, content FROM chunks WHERE embedding IS NULL ORDER BY id ASC`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			var heading, content string
			if err := rows.Scan(&id, &heading, &content); err != nil {
				return err
			}
			pending = append(pending, pendingChunk{
				id:   id,
				text: strings.TrimSpace(heading + "\n" + content),
			})
		}
		return rows.Err()
	})
	if err != nil || len(pending) == 0 {
		return err
	}

	prov := p.embedder
	if prov == nil {
		prov = embed.New(p.tenants.EmbeddingsConfig())
	}
	if prov == nil || prov.Name() == "none" {
		return nil
	}

	// 2. Call external embedding provider OUTSIDE tenant lock.
	type embeddedChunk struct {
		id   int64
		blob []byte
	}
	const batchSize = 32
	for i := 0; i < len(pending); i += batchSize {
		end := i + batchSize
		if end > len(pending) {
			end = len(pending)
		}
		batch := pending[i:end]
		texts := make([]string, len(batch))
		for j, ch := range batch {
			texts[j] = ch.text
		}
		vecs, err := prov.Embed(ctx, texts)
		if err != nil {
			return fmt.Errorf("embed batch (%s): %w", prov.Name(), err)
		}
		if len(vecs) != len(batch) {
			return fmt.Errorf("embed batch count mismatch: got %d want %d", len(vecs), len(batch))
		}
		updates := make([]embeddedChunk, len(batch))
		for j, ch := range batch {
			updates[j] = embeddedChunk{id: ch.id, blob: index.EncodeFloat32s(vecs[j])}
		}

		// 3. Persist vectors under tenant lock.
		if err := p.tenants.WithTenant(ctx, job.TenantID, TenantOptions{}, func(tc *TenantContext) error {
			tx, err := tc.Store.DB.BeginTx(ctx, nil)
			if err != nil {
				return err
			}
			for _, u := range updates {
				if _, err := tx.ExecContext(ctx, `UPDATE chunks SET embedding = ? WHERE id = ?`, u.blob, u.id); err != nil {
					_ = tx.Rollback()
					return err
				}
			}
			return tx.Commit()
		}); err != nil {
			return err
		}
	}
	return nil
}

// runCurateJob commits pending user edits BEFORE curating (inside a single per-tenant lock)
// so curator revert only undoes curator changes and never deletes user notes (Vera #1 + #9).
func (p *WorkerPool) runCurateJob(ctx context.Context, job Job) error {
	tenant, err := p.store.GetTenantByID(ctx, job.TenantID)
	if err != nil {
		return err
	}
	if tenant.Status != "active" || tenant.DirtySince == nil {
		return nil
	}

	startedAt := p.now().UTC()
	run := CuratorRun{
		ID:        randomID("cur"),
		TenantID:  tenant.ID,
		Status:    "running",
		StartedAt: startedAt,
		CreatedAt: startedAt,
	}
	if err := p.store.CreateCuratorRun(ctx, run); err != nil {
		return err
	}

	var report curator.CurateReport
	var commitSHA string
	var summary string

	// Optional Phase 1B auto-updated user profile using a 3-step lock-free HTTP pattern:
	// 1) Inside WithTenant: read recent context and current persona/profile.md + SHA-256.
	// 2) Outside lock: call LLM synthesis (20s timeout; graceful skip on error).
	// 3) Inside WithTenant: verify SHA-256 unchanged, merge auto section, write, and commit with curator delta.
	var (
		profileBaseSHA string
		profileAutoMD  string
		profileSynthOK bool
	)
	llmProv := strings.ToLower(strings.TrimSpace(p.llm.Provider))
	if llmProv != "" && llmProv != "none" {
		var currentAuto, recentNotes string
		var profileLocked bool
		readErr := p.tenants.WithTenant(ctx, tenant.ID, TenantOptions{}, func(tc *TenantContext) error {
			profileAbs := filepath.Join(tc.VaultDir, filepath.FromSlash(curator.ProfileRelPath))
			raw, rErr := readRegularFileIfExists(profileAbs)
			if rErr != nil {
				return rErr
			}
			profileBaseSHA = sha256Hex(raw)
			if curator.IsProfileLocked(string(raw)) {
				profileLocked = true
				return nil
			}
			since := startedAt.Add(-7 * 24 * time.Hour)
			if curator.ExtractProfileAutoSection(string(raw)) == "" {
				since = time.Time{}
			} else if tenant.DirtySince != nil && tenant.DirtySince.Before(since) {
				since = tenant.DirtySince.Add(-time.Hour)
			}
			var cErr error
			currentAuto, recentNotes, cErr = curator.BuildProfileContext(tc.VaultDir, since, curator.DefaultProfileCtxChars)
			return cErr
		})
		if readErr != nil {
			log.Printf("[cloud-worker] tenant=%s profile context read failed: %v", tenant.ID, readErr)
		} else if !profileLocked && recentNotes != "" {
			synthCtx, synthCancel := context.WithTimeout(ctx, 20*time.Second)
			autoMD, changed, sErr := curator.SynthesizeProfileAutoSection(synthCtx, p.llm, currentAuto, recentNotes)
			synthCancel()
			if sErr != nil {
				log.Printf("[cloud-worker] tenant=%s profile synthesis skipped: %v", tenant.ID, sErr)
			} else if changed && autoMD != "" {
				profileAutoMD = autoMD
				profileSynthOK = true
			}
		}
	}

	curErr := p.tenants.WithTenant(ctx, tenant.ID, TenantOptions{}, func(tc *TenantContext) error {
		// 1. Snapshot pending user changes under a non-curator commit first.
		if _, err := gitCommitAll(ctx, tc.GitDir, tc.VaultDir, "user: snapshot before curate"); err != nil {
			return fmt.Errorf("snapshot user changes: %w", err)
		}

		// 2. Run deterministic curator pass.
		var err error
		report, err = curator.CurateWithOptions(DefaultVaultName, tc.VaultDir, curator.CurateOptions{
			MaxNoteBytes:       8192,
			StaleDays:          60,
			ProposalMaxAgeDays: 14,
			Now:                startedAt,
		})
		if err != nil {
			return err
		}

		// 3. Apply auto-updated profile if synthesized and persona/profile.md was not concurrently modified.
		profileUpdated := false
		if profileSynthOK {
			profileAbs := filepath.Join(tc.VaultDir, filepath.FromSlash(curator.ProfileRelPath))
			curRaw, rErr := readRegularFileIfExists(profileAbs)
			if rErr == nil && sha256Hex(curRaw) == profileBaseSHA {
				merged, changed, mErr := curator.MergeProfileAutoSection(string(curRaw), profileAutoMD)
				if mErr == nil && changed {
					if mkErr := os.MkdirAll(filepath.Dir(profileAbs), 0o755); mkErr != nil {
						return fmt.Errorf("mkdir profile dir: %w", mkErr)
					}
					if wErr := os.WriteFile(profileAbs, []byte(merged), 0o644); wErr != nil {
						return fmt.Errorf("write profile: %w", wErr)
					}
					profileUpdated = true
				}
			}
		}

		// 4. Refresh SQLite index.
		if _, err := tc.Store.EnsureFresh(ctx, tc.Cfg); err != nil {
			return err
		}

		// 5. Commit ONLY the curator delta under a curator:-prefixed commit.
		summary = fmt.Sprintf("indexed %d notes, %d proposals created, %d stale, %d oversize",
			report.IndexNotes, report.ProposalsCreated, report.StaleNotes, report.OversizeNotes)
		if profileUpdated {
			summary += ", profile updated"
		}
		commitSHA, err = gitCommitAll(ctx, tc.GitDir, tc.VaultDir, formatCuratorCommitMsg(summary))
		return err
	})

	finCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), jobCleanupTimeout)
	defer cancel()

	if curErr != nil {
		fin := p.now().UTC()
		run.Status = "failed"
		run.FinishedAt = &fin
		run.ErrorMessage = curErr.Error()
		_ = p.store.FinishCuratorRun(finCtx, run)
		return curErr
	}

	fin := p.now().UTC()
	run.Status = "completed"
	run.FinishedAt = &fin
	run.CommitSHA = commitSHA
	run.NotesTouched = report.IndexNotes
	run.ProposalsOpened = report.ProposalsCreated
	run.SummaryMD = summary
	if err := p.store.FinishCuratorRun(finCtx, run); err != nil {
		return err
	}
	return p.store.ClearTenantDirty(finCtx, tenant.ID, startedAt, fin)
}

func readRegularFileIfExists(abs string) ([]byte, error) {
	info, err := os.Lstat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("refusing non-regular file: %s", abs)
	}
	return os.ReadFile(abs)
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
