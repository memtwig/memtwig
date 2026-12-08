package curator

// Zero-git-noise usage telemetry for sleep-time curation.
//
// Telemetry lives in the derived SQLite index (index.db), never in Markdown, so tracking
// how memories are used produces no git churn. Rows are keyed (vault_id, chunk_sha256)
// exactly like index/schema.go's memory_telemetry table; the curator stores either a
// content-addressed chunk hash or a note-level key "note:<rel_path>" in that column and
// adds its own columns idempotently (CREATE TABLE IF NOT EXISTS + PRAGMA column checks).
//
// Math (all pure Go, deterministic):
//   - ACT-R base-level activation with the last k=8 use timestamps kept exactly and
//     Petrov's (2006) power-law tail approximation for older uses, decay d=0.5.
//   - FSRS-4.5 power-law retrievability R(t,S) = (1 + 19/81 * t/S)^-0.5 (R(S,S)=0.9)
//     plus the spacing boost on successful reuse.
//   - MemRL implicit Q-utility, BEAM-damped: alpha shrinks as evidence accumulates.
//   - FadeMem tier hysteresis sml <-> lml -> cold (decay candidate), with pinned/owner/
//     persona/decisions strictly exempt.

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/memtwig/memtwig/internal/vault"
)

// Telemetry tiers.
const (
	TierPinned = "pinned"
	TierLML    = "lml" // long-term memory layer
	TierSML    = "sml" // short-term memory layer
	TierCold   = "cold"
)

// Model constants.
const (
	ActRDecay          = 0.5
	ActRRecentK        = 8
	FSRSFactor         = 19.0 / 81.0
	FSRSDecay          = -0.5
	memRLAlpha0        = 0.30
	memRLBeamDamping   = 0.15
	memRLExposureScale = 0.20
	maxStabilityDays   = 3650.0
	minStabilityDays   = 1.0

	fadePromote   = 0.62 // sml -> lml
	fadeDemote    = 0.38 // lml -> sml (hysteresis: promote > demote)
	fadeCold      = 0.27 // sml -> cold
	fadeColdAge   = 45.0 // days since last use before cold is possible
	noteKeyPrefix = "note:"
)

// Telemetry is a handle on the memory_telemetry table of an index database.
type Telemetry struct {
	db  *sql.DB
	now func() time.Time
}

// TelemetryRow is the curator view of one memory_telemetry row.
type TelemetryRow struct {
	VaultID          string      `json:"vault_id"`
	RelPath          string      `json:"rel_path"`
	ChunkKey         string      `json:"chunk_key"`
	Tier             string      `json:"tier"`
	StabilityDays    float64     `json:"stability_days"`
	QUtility         float64     `json:"q_utility"`
	QEvidence        int         `json:"q_evidence"`
	Exposures        int         `json:"exposures"`
	Reads            int         `json:"reads"`
	Edits            int         `json:"edits"`
	CorrectionsAfter int         `json:"corrections_after"`
	FirstSeen        time.Time   `json:"first_seen"`
	LastUsed         time.Time   `json:"last_used"`
	RecentUses       []time.Time `json:"recent_uses"`
	Uses             int         `json:"uses"`
}

// telemetryColumns are the curator columns added to memory_telemetry when missing.
var telemetryColumns = []struct{ name, ddl string }{
	{"rel_path", "TEXT NOT NULL DEFAULT ''"},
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

// OpenTelemetry opens (or creates) the telemetry table inside the index database at dbPath.
func OpenTelemetry(dbPath string) (*Telemetry, error) {
	if strings.TrimSpace(dbPath) == "" {
		return nil, fmt.Errorf("telemetry: empty db path")
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath)+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	t := &Telemetry{db: db, now: time.Now}
	if err := t.ensureSchema(); err != nil {
		db.Close()
		return nil, err
	}
	return t, nil
}

// Close releases the database handle.
func (t *Telemetry) Close() error {
	if t == nil || t.db == nil {
		return nil
	}
	return t.db.Close()
}

// SetClock overrides the clock (tests, deterministic replays).
func (t *Telemetry) SetClock(now func() time.Time) {
	if now != nil {
		t.now = now
	}
}

func (t *Telemetry) ensureSchema() error {
	// Same base shape as index/schema.go so either side may create the table first.
	if _, err := t.db.Exec(`CREATE TABLE IF NOT EXISTS memory_telemetry (
	vault_id TEXT NOT NULL,
	chunk_sha256 TEXT NOT NULL,
	rel_path TEXT NOT NULL DEFAULT '',
	retrieved_count INTEGER NOT NULL DEFAULT 0,
	injected_count INTEGER NOT NULL DEFAULT 0,
	cited_count INTEGER NOT NULL DEFAULT 0,
	last_retrieved_at TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (vault_id, chunk_sha256)
)`); err != nil {
		return fmt.Errorf("telemetry schema: %w", err)
	}
	have := map[string]bool{}
	rows, err := t.db.Query(`PRAGMA table_info(memory_telemetry)`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var cid, notnull, pk int
		var name, typ string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err == nil {
			have[name] = true
		}
	}
	rows.Close()
	for _, c := range telemetryColumns {
		if have[c.name] {
			continue
		}
		if _, err := t.db.Exec(`ALTER TABLE memory_telemetry ADD COLUMN ` + c.name + ` ` + c.ddl); err != nil {
			return fmt.Errorf("telemetry add column %s: %w", c.name, err)
		}
	}
	_, err = t.db.Exec(`CREATE INDEX IF NOT EXISTS idx_memtel_path ON memory_telemetry(vault_id, rel_path)`)
	return err
}

// NoteChunkKey is the note-level telemetry key for relPath.
func NoteChunkKey(relPath string) string { return noteKeyPrefix + normalizeRelPath(relPath) }

func (t *Telemetry) load(vaultID, relPath, chunkKey string) (*TelemetryRow, error) {
	r := &TelemetryRow{VaultID: vaultID, RelPath: normalizeRelPath(relPath), ChunkKey: chunkKey, Tier: TierSML}
	var first, last int64
	var recent string
	err := t.db.QueryRow(`SELECT rel_path, tier, stability_days, q_utility, q_evidence, exposures, reads, edits,
		corrections_after, uses, first_seen_ts, last_used_ts, recent_uses_json
		FROM memory_telemetry WHERE vault_id = ? AND chunk_sha256 = ?`, vaultID, chunkKey).
		Scan(&r.RelPath, &r.Tier, &r.StabilityDays, &r.QUtility, &r.QEvidence, &r.Exposures, &r.Reads, &r.Edits,
			&r.CorrectionsAfter, &r.Uses, &first, &last, &recent)
	if err == sql.ErrNoRows {
		if r.RelPath == "" {
			r.RelPath = strings.TrimPrefix(chunkKey, noteKeyPrefix)
		}
		r.StabilityDays = InitialStabilityDays(r.RelPath)
		r.Tier = initialTier(r.RelPath)
		return r, nil
	}
	if err != nil {
		return nil, err
	}
	if r.RelPath == "" {
		r.RelPath = normalizeRelPath(relPath)
	}
	if first > 0 {
		r.FirstSeen = time.Unix(first, 0).UTC()
	}
	if last > 0 {
		r.LastUsed = time.Unix(last, 0).UTC()
	}
	var ts []int64
	_ = json.Unmarshal([]byte(recent), &ts)
	for _, x := range ts {
		r.RecentUses = append(r.RecentUses, time.Unix(x, 0).UTC())
	}
	if r.StabilityDays <= 0 {
		r.StabilityDays = InitialStabilityDays(r.RelPath)
	}
	return r, nil
}

func (t *Telemetry) save(r *TelemetryRow) error {
	ts := make([]int64, len(r.RecentUses))
	for i, x := range r.RecentUses {
		ts[i] = x.Unix()
	}
	recent, _ := json.Marshal(ts)
	var first, last int64
	if !r.FirstSeen.IsZero() {
		first = r.FirstSeen.Unix()
	}
	if !r.LastUsed.IsZero() {
		last = r.LastUsed.Unix()
	}
	_, err := t.db.Exec(`INSERT INTO memory_telemetry(vault_id, chunk_sha256, rel_path, tier, stability_days, q_utility,
		q_evidence, exposures, reads, edits, corrections_after, uses, first_seen_ts, last_used_ts, recent_uses_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(vault_id, chunk_sha256) DO UPDATE SET rel_path = excluded.rel_path, tier = excluded.tier,
		stability_days = excluded.stability_days, q_utility = excluded.q_utility, q_evidence = excluded.q_evidence,
		exposures = excluded.exposures, reads = excluded.reads, edits = excluded.edits,
		corrections_after = excluded.corrections_after, uses = excluded.uses, first_seen_ts = excluded.first_seen_ts,
		last_used_ts = excluded.last_used_ts, recent_uses_json = excluded.recent_uses_json`,
		r.VaultID, r.ChunkKey, r.RelPath, r.Tier, r.StabilityDays, r.QUtility, r.QEvidence, r.Exposures, r.Reads,
		r.Edits, r.CorrectionsAfter, r.Uses, first, last, string(recent))
	return err
}

// Get returns the stored row for (vaultID, chunkKey), or a fresh default row.
func (t *Telemetry) Get(vaultID, relPath, chunkKey string) (*TelemetryRow, error) {
	if chunkKey == "" {
		chunkKey = NoteChunkKey(relPath)
	}
	return t.load(vaultID, relPath, chunkKey)
}

// usage kinds
const (
	useExposure = iota
	useRead
	useEdit
	useCorrection
)

func (t *Telemetry) record(vaultID, relPath, chunkKey string, kind int, at time.Time) (*TelemetryRow, error) {
	if chunkKey == "" {
		chunkKey = NoteChunkKey(relPath)
	}
	if at.IsZero() {
		at = t.now()
	}
	at = at.UTC().Truncate(time.Second)
	r, err := t.load(vaultID, relPath, chunkKey)
	if err != nil {
		return nil, err
	}
	if r.FirstSeen.IsZero() || at.Before(r.FirstSeen) {
		r.FirstSeen = at
	}
	switch kind {
	case useExposure:
		r.Exposures++
		r.QUtility, r.QEvidence = MemRLUpdate(r.QUtility, r.QEvidence, 0, memRLExposureScale)
	case useRead:
		r.Reads++
		r.StabilityDays = r.spacingUpdate(at)
		r.markUse(at)
		r.QUtility, r.QEvidence = MemRLUpdate(r.QUtility, r.QEvidence, 1, 1)
	case useEdit:
		r.Edits++
		r.StabilityDays = r.spacingUpdate(at)
		r.markUse(at)
		r.QUtility, r.QEvidence = MemRLUpdate(r.QUtility, r.QEvidence, 0.8, 1)
	case useCorrection:
		r.CorrectionsAfter++
		r.QUtility, r.QEvidence = MemRLUpdate(r.QUtility, r.QEvidence, -1, 1)
		// A correction means the memory was wrong when used: halve stability.
		r.StabilityDays = math.Max(minStabilityDays, r.StabilityDays/2)
	}
	r.Tier = NextTier(r, at)
	return r, t.save(r)
}

func (r *TelemetryRow) markUse(at time.Time) {
	r.Uses++
	if at.After(r.LastUsed) {
		r.LastUsed = at
	}
	r.RecentUses = append([]time.Time{at}, r.RecentUses...)
	sort.Slice(r.RecentUses, func(i, j int) bool { return r.RecentUses[i].After(r.RecentUses[j]) })
	if len(r.RecentUses) > ActRRecentK {
		r.RecentUses = r.RecentUses[:ActRRecentK]
	}
}

func (r *TelemetryRow) spacingUpdate(at time.Time) float64 {
	s := r.StabilityDays
	if s <= 0 {
		s = InitialStabilityDays(r.RelPath)
	}
	if r.LastUsed.IsZero() {
		return s
	}
	elapsed := at.Sub(r.LastUsed).Hours() / 24
	if elapsed <= 0 {
		return s
	}
	return FSRSStabilityAfterRecall(s, Retrievability(elapsed, s))
}

// RecordExposure notes that a memory was surfaced (retrieved/injected) without evidence of use.
func (t *Telemetry) RecordExposure(vaultID, relPath, chunkKey string, at time.Time) (*TelemetryRow, error) {
	return t.record(vaultID, relPath, chunkKey, useExposure, at)
}

// RecordReadConversion notes that a surfaced memory was actually opened/cited (positive reward).
func (t *Telemetry) RecordReadConversion(vaultID, relPath, chunkKey string, at time.Time) (*TelemetryRow, error) {
	return t.record(vaultID, relPath, chunkKey, useRead, at)
}

// RecordEdit notes that the memory was edited (a strong use signal).
func (t *Telemetry) RecordEdit(vaultID, relPath, chunkKey string, at time.Time) (*TelemetryRow, error) {
	return t.record(vaultID, relPath, chunkKey, useEdit, at)
}

// RecordCorrectionPenalty notes that a used memory was corrected afterwards (negative reward).
func (t *Telemetry) RecordCorrectionPenalty(vaultID, relPath, chunkKey string, at time.Time) (*TelemetryRow, error) {
	return t.record(vaultID, relPath, chunkKey, useCorrection, at)
}

// SeedNote creates a note-level row (first_seen/last_used = lastTouched) when none exists, so
// FadeMem can age notes that were never observed in use. Existing rows are left untouched.
func (t *Telemetry) SeedNote(vaultID, relPath string, lastTouched time.Time) (bool, error) {
	key := NoteChunkKey(relPath)
	var n int
	if err := t.db.QueryRow(`SELECT COUNT(*) FROM memory_telemetry WHERE vault_id = ? AND chunk_sha256 = ? AND last_used_ts > 0`, vaultID, key).Scan(&n); err != nil {
		return false, err
	}
	if n > 0 {
		return false, nil
	}
	r, err := t.load(vaultID, relPath, key)
	if err != nil {
		return false, err
	}
	at := lastTouched.UTC().Truncate(time.Second)
	r.FirstSeen, r.LastUsed, r.Uses = at, at, 1
	r.RecentUses = []time.Time{at}
	r.Tier = NextTier(r, t.now())
	return true, t.save(r)
}

// Rows returns every row of a vault (note- and chunk-level), ordered by rel_path.
func (t *Telemetry) Rows(vaultID string) ([]*TelemetryRow, error) {
	rows, err := t.db.Query(`SELECT chunk_sha256, rel_path FROM memory_telemetry WHERE vault_id = ? AND last_used_ts > 0 ORDER BY rel_path, chunk_sha256`, vaultID)
	if err != nil {
		return nil, err
	}
	var keys [][2]string
	for rows.Next() {
		var k, p string
		if rows.Scan(&k, &p) == nil {
			keys = append(keys, [2]string{k, p})
		}
	}
	rows.Close()
	out := make([]*TelemetryRow, 0, len(keys))
	for _, k := range keys {
		r, err := t.load(vaultID, k[1], k[0])
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// DecayCandidate is a note FadeMem considers cold enough to archive or park.
type DecayCandidate struct {
	RelPath        string  `json:"path"`
	Tier           string  `json:"tier"`
	Strength       float64 `json:"strength"`
	Activation     float64 `json:"activation"`
	Retrievability float64 `json:"retrievability"`
	QUtility       float64 `json:"q_utility"`
	IdleDays       int     `json:"idle_days"`
}

// DecayCandidates recomputes FadeMem tiers for vaultID and returns notes whose best row is
// cold. Pinned paths (owner-locked notes, persona/, decisions/, SOUL.md) are never returned.
// When vaultRoot is non-empty, rows for missing, archived or owner-locked notes are skipped.
func (t *Telemetry) DecayCandidates(vaultID, vaultRoot string, now time.Time, limit int) ([]DecayCandidate, error) {
	if now.IsZero() {
		now = t.now()
	}
	rows, err := t.Rows(vaultID)
	if err != nil {
		return nil, err
	}
	best := map[string]DecayCandidate{}
	warm := map[string]bool{}
	for _, r := range rows {
		tier := NextTier(r, now)
		if tier != r.Tier {
			r.Tier = tier
			_ = t.save(r)
		}
		if IsPinnedPath(r.RelPath) || tier == TierPinned {
			warm[r.RelPath] = true
			continue
		}
		if tier != TierCold {
			warm[r.RelPath] = true
			continue
		}
		c := DecayCandidate{RelPath: r.RelPath, Tier: tier, Strength: round4(MemoryStrength(r, now)),
			Activation: round4(r.Activation(now)), Retrievability: round4(Retrievability(r.idleDays(now), r.StabilityDays)),
			QUtility: round4(r.QUtility), IdleDays: int(r.idleDays(now))}
		if prev, ok := best[r.RelPath]; !ok || c.Strength > prev.Strength {
			best[r.RelPath] = c
		}
	}
	var out []DecayCandidate
	for p, c := range best {
		if warm[p] {
			continue // some chunk of the note is still warm
		}
		if vaultRoot != "" {
			n, err := vault.ParseNote("", vaultRoot, p)
			if err != nil || strings.TrimSpace(n.Owner) != "" || isCuratorCandidateExcluded(n) {
				continue
			}
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Strength != out[j].Strength {
			return out[i].Strength < out[j].Strength
		}
		return out[i].RelPath < out[j].RelPath
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// ---- pure math -------------------------------------------------------------

// Retrievability is the FSRS-4.5 power forgetting curve R(t,S) = (1 + 19/81 * t/S)^-0.5.
func Retrievability(elapsedDays, stabilityDays float64) float64 {
	if stabilityDays <= 0 {
		return 0
	}
	if elapsedDays <= 0 {
		return 1
	}
	return math.Pow(1+FSRSFactor*elapsedDays/stabilityDays, FSRSDecay)
}

// FSRSStabilityAfterRecall applies the FSRS spacing effect: successful reuse at low
// retrievability (long gap) grows stability more than massed reuse. Difficulty is fixed
// at the FSRS midpoint (D=5); weights follow FSRS-4.5 defaults (w8=1.5, w9=0.12, w10=1.0).
func FSRSStabilityAfterRecall(s, r float64) float64 {
	if s <= 0 {
		s = minStabilityDays
	}
	r = math.Max(0, math.Min(1, r))
	const w8, w9, w10, d = 1.5, 0.12, 1.0, 5.0
	growth := math.Exp(w8) * (11 - d) / 10 * math.Pow(s, -w9) * (math.Exp(w10*(1-r)) - 1)
	ns := s * (1 + growth)
	return math.Max(minStabilityDays, math.Min(maxStabilityDays, ns))
}

// BaseLevelActivation is ACT-R B = ln(sum t_j^-d) with the last k uses exact and Petrov's
// power-law tail for the n-k older uses assumed uniform between t_k and firstSeen.
// ages are the k most recent use ages in days (any order); n is the total use count.
func BaseLevelActivation(ages []float64, n int, firstSeenAgeDays, d float64) float64 {
	if d <= 0 || d >= 1 {
		d = ActRDecay
	}
	const minAge = 1.0 / 24 // one hour floor avoids the t->0 singularity
	if len(ages) == 0 {
		if n <= 0 {
			return math.Inf(-1)
		}
		ages = []float64{math.Max(firstSeenAgeDays, minAge)}
	}
	sorted := append([]float64(nil), ages...)
	sort.Float64s(sorted)
	var sum float64
	for _, a := range sorted {
		sum += math.Pow(math.Max(a, minAge), -d)
	}
	k := len(sorted)
	if n > k {
		tk := math.Max(sorted[k-1], minAge)
		tn := math.Max(firstSeenAgeDays, tk)
		if tn > tk {
			sum += float64(n-k) * (math.Pow(tn, 1-d) - math.Pow(tk, 1-d)) / ((1 - d) * (tn - tk))
		} else {
			sum += float64(n-k) * math.Pow(tk, -d)
		}
	}
	return math.Log(sum)
}

// MemRLUpdate is a BEAM-damped incremental Q-utility update: Q += alpha*(r - Q) with
// alpha = alpha0*scale / (1 + beta*evidence), so early evidence moves Q quickly and an
// established utility is hard to flip with one noisy signal. Q stays in [-1, 1].
func MemRLUpdate(q float64, evidence int, reward, scale float64) (float64, int) {
	if scale <= 0 {
		scale = 1
	}
	alpha := memRLAlpha0 * scale / (1 + memRLBeamDamping*float64(evidence))
	q += alpha * (reward - q)
	return math.Max(-1, math.Min(1, q)), evidence + 1
}

// Activation is the ACT-R base-level activation of the row at now.
func (r *TelemetryRow) Activation(now time.Time) float64 {
	ages := make([]float64, 0, len(r.RecentUses))
	for _, u := range r.RecentUses {
		ages = append(ages, math.Max(0, now.Sub(u).Hours()/24))
	}
	first := 0.0
	if !r.FirstSeen.IsZero() {
		first = math.Max(0, now.Sub(r.FirstSeen).Hours()/24)
	}
	return BaseLevelActivation(ages, max(r.Uses, len(ages)), first, ActRDecay)
}

func (r *TelemetryRow) idleDays(now time.Time) float64 {
	if r.LastUsed.IsZero() {
		if r.FirstSeen.IsZero() {
			return 0
		}
		return math.Max(0, now.Sub(r.FirstSeen).Hours()/24)
	}
	return math.Max(0, now.Sub(r.LastUsed).Hours()/24)
}

// MemoryStrength blends FSRS retrievability, ACT-R activation and MemRL utility into [0,1].
func MemoryStrength(r *TelemetryRow, now time.Time) float64 {
	ret := Retrievability(r.idleDays(now), r.StabilityDays)
	act := r.Activation(now)
	actN := 0.0
	if !math.IsInf(act, -1) {
		actN = 1 / (1 + math.Exp(-(act + 1.5))) // logistic around ln-activation -1.5
	}
	qN := (r.QUtility + 1) / 2
	// Retrievability is squared so the slow FSRS power-law tail still lets idle, never-reused
	// notes reach the cold layer within months rather than years.
	return clamp01(0.5*ret*ret + 0.3*actN + 0.2*qN)
}

// NextTier applies FadeMem hysteresis. Pinned paths never leave TierPinned.
func NextTier(r *TelemetryRow, now time.Time) string {
	if IsPinnedPath(r.RelPath) {
		return TierPinned
	}
	v := MemoryStrength(r, now)
	cur := r.Tier
	if cur == "" || cur == TierPinned {
		cur = TierSML
	}
	switch cur {
	case TierLML:
		if v < fadeDemote {
			return TierSML
		}
		return TierLML
	case TierCold:
		if v >= fadePromote {
			return TierLML
		}
		if v >= fadeDemote {
			return TierSML
		}
		return TierCold
	default: // sml
		if v >= fadePromote {
			return TierLML
		}
		if v < fadeCold && r.idleDays(now) >= fadeColdAge {
			return TierCold
		}
		return TierSML
	}
}

// IsPinnedPath reports paths FadeMem must never decay.
func IsPinnedPath(rel string) bool {
	rel = strings.ToLower(normalizeRelPath(rel))
	for _, p := range []string{"persona/", "decisions/", "decisioni/"} {
		if strings.HasPrefix(rel, p) {
			return true
		}
	}
	return rel == "soul.md" || rel == "index.md"
}

// InitialStabilityDays seeds FSRS stability from the note's folder: identity and decisions
// are evergreen, runbooks and infra durable, meetings and inbox tactical.
func InitialStabilityDays(rel string) float64 {
	rel = strings.ToLower(normalizeRelPath(rel))
	switch {
	case IsPinnedPath(rel):
		return 180
	case hasAnyPrefix(rel, "howto/", "infra/", "topics/", "people/", "persone/", "clients/", "clienti/"):
		return 60
	case hasAnyPrefix(rel, "meetings/", "riunioni/", "inbox/", "daily/", "journal/"):
		return 7
	default:
		return 21
	}
}

func initialTier(rel string) string {
	if IsPinnedPath(rel) {
		return TierPinned
	}
	return TierSML
}

func hasAnyPrefix(s string, ps ...string) bool {
	for _, p := range ps {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

func round4(x float64) float64 {
	if math.IsInf(x, 0) || math.IsNaN(x) {
		return 0
	}
	return math.Round(x*10000) / 10000
}
