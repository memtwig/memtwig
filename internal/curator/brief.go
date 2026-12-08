package curator

// Agent-native Sleep Packet: `memtwig curate --brief --json`.
//
// BuildSleepBrief compiles a compact, deterministic JSON packet (zero LLM) that tells the
// nightly agent exactly what changed since the last reviewed run and what deserves its
// tokens: conflict clusters with trigger signals and line numbers, near duplicates,
// consolidation clusters, FadeMem decay candidates, unanchored relative dates, broken links,
// profile/dossier drift and governance hygiene. A clean vault yields clean=true so the agent
// can exit in one turn. MarkBriefDone persists the watermark in .curator/brief_watermark.json.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/memtwig/memtwig/internal/proposal"
	"github.com/memtwig/memtwig/internal/vault"
)

// BriefSchemaVersion identifies the JSON shape of the Sleep Packet.
const BriefSchemaVersion = "memtwig.sleep-brief/v1"

const (
	defaultBriefMaxConflicts = 12
	defaultBriefMaxItems     = 20
	defaultOversizeBytes     = 8192
	smallNoteBytes           = 1500
)

// BriefOptions configures BuildSleepBrief.
type BriefOptions struct {
	DBPath       string    // index.db for chunk vectors, graph and telemetry (optional)
	Now          time.Time // clock (default time.Now)
	Full         bool      // ignore the watermark: treat every note as dirty
	MaxConflicts int       // conflict/near-duplicate pairs considered (default 12)
	MaxItems     int       // cap for every other list (default 20)
	MaxNoteBytes int       // oversize threshold (default 8192)
}

// SleepBrief is the Sleep Packet.
type SleepBrief struct {
	Schema                string                `json:"schema"`
	Vault                 string                `json:"vault"`
	GeneratedAt           string                `json:"generated_at"`
	ElapsedMs             float64               `json:"elapsed_ms"`
	Clean                 bool                  `json:"clean"`
	Watermark             BriefWatermarkInfo    `json:"watermark"`
	DirtyDelta            []DirtyNoteDelta      `json:"dirty_delta"`
	ConflictClusters      []ConflictCluster     `json:"conflict_clusters"`
	NearDuplicates        []BriefPair           `json:"near_duplicates"`
	ConsolidationClusters []ConsolidationGroup  `json:"consolidation_clusters"`
	DecayCandidates       []DecayCandidate      `json:"decay_candidates"`
	RelativeDateLint      []RelativeDateFinding `json:"relative_date_lint"`
	BrokenLinks           []BrokenLink          `json:"broken_links"`
	ProfileDossierDrift   ProfileDrift          `json:"profile_and_dossier_drift"`
	Hygiene               BriefHygiene          `json:"hygiene"`
	NextSteps             []string              `json:"next_steps"`
}

// BriefWatermarkInfo summarizes the watermark state.
type BriefWatermarkInfo struct {
	LastRun    string `json:"last_run"` // RFC3339, "" on the first run
	DirtyNotes int    `json:"dirty_notes"`
	TotalNotes int    `json:"total_notes"`
	FullScan   bool   `json:"full_scan"`
}

// DirtyNoteDelta lists what changed in one dirty note.
type DirtyNoteDelta struct {
	Path       string      `json:"path"`
	Status     string      `json:"status"` // new | changed
	DatedLines []BriefLine `json:"dated_lines,omitempty"`
	Entities   []string    `json:"entities,omitempty"`
	SizeBytes  int64       `json:"size_bytes"`
}

// BriefLine is one line reference.
type BriefLine struct {
	Line int    `json:"line"`
	Date string `json:"date,omitempty"`
	Text string `json:"text"`
}

// BriefPair is a candidate pair in packet form.
type BriefPair struct {
	NoteA          string   `json:"note_a"`
	NoteB          string   `json:"note_b"`
	Score          float64  `json:"score"`
	Kind           string   `json:"kind"`
	TriggerSignals []string `json:"trigger_signals,omitempty"`
	SharedEntities []string `json:"shared_entities,omitempty"`
	LineA          int      `json:"line_a,omitempty"`
	LineB          int      `json:"line_b,omitempty"`
	TextA          string   `json:"text_a,omitempty"`
	TextB          string   `json:"text_b,omitempty"`
	Newer          string   `json:"newer,omitempty"`
	Suggested      string   `json:"suggested_action"`
}

// ConflictCluster groups conflicting pairs that share notes.
type ConflictCluster struct {
	ID    string      `json:"id"`
	Notes []string    `json:"notes"`
	Score float64     `json:"score"`
	Pairs []BriefPair `json:"pairs"`
}

// ConsolidationGroup is a set of small notes fragmenting one topic/entity.
type ConsolidationGroup struct {
	Key        string   `json:"key"`
	Notes      []string `json:"notes"`
	TotalBytes int64    `json:"total_bytes"`
}

// RelativeDateFinding is an unanchored relative date reference.
type RelativeDateFinding struct {
	Path      string `json:"path"`
	Line      int    `json:"line"`
	Term      string `json:"term"`
	Text      string `json:"text"`
	Anchor    string `json:"anchor_date"`
	Suggested string `json:"suggested_date"`
}

// BrokenLink is a relative Markdown link to a missing note.
type BrokenLink struct {
	Path   string `json:"path"`
	Line   int    `json:"line"`
	Target string `json:"target"`
}

// ProfileDrift reports decisions and hubs that changed after the last profile update.
type ProfileDrift struct {
	ProfilePath    string         `json:"profile_path,omitempty"`
	ProfileUpdated string         `json:"profile_updated,omitempty"`
	ExpiredLoops   int            `json:"expired_open_loops"`
	DecisionsSince []BriefLine    `json:"decisions_since,omitempty"`
	HubsChanged    []HubCandidate `json:"hubs_changed,omitempty"`
	NeedsRefresh   bool           `json:"needs_refresh"`
}

// BriefHygiene holds governance counters.
type BriefHygiene struct {
	OpenProposals     int      `json:"open_proposals"`
	OversizeNotes     []string `json:"oversize_notes"`
	UnsyncedDecisions []string `json:"unsynced_decisions"`
}

// BriefWatermark is the persisted .curator/brief_watermark.json.
type BriefWatermark struct {
	LastRun string            `json:"last_run"`
	Notes   map[string]string `json:"notes"` // rel_path -> sha256 at last reviewed run
}

func briefWatermarkPath(vaultRoot string) string {
	return filepath.Join(vaultRoot, ".curator", "brief_watermark.json")
}

// LoadBriefWatermark reads the watermark; ok=false when absent or unreadable.
func LoadBriefWatermark(vaultRoot string) (BriefWatermark, bool) {
	var w BriefWatermark
	raw, err := os.ReadFile(briefWatermarkPath(vaultRoot))
	if err != nil || json.Unmarshal(raw, &w) != nil {
		return BriefWatermark{Notes: map[string]string{}}, false
	}
	if w.Notes == nil {
		w.Notes = map[string]string{}
	}
	return w, true
}

// MarkBriefDone records the current note hashes as reviewed (atomic write). When dbPath is
// set it also feeds zero-git-noise telemetry: notes changed since the previous watermark get
// RecordEdit, unseen notes are seeded so FadeMem can age them.
func MarkBriefDone(vaultName, vaultRoot, dbPath string, now time.Time) (BriefWatermark, error) {
	if now.IsZero() {
		now = time.Now()
	}
	notes, err := vault.WalkNotes(vaultName, vaultRoot)
	if err != nil {
		return BriefWatermark{}, err
	}
	prev, hadPrev := LoadBriefWatermark(vaultRoot)
	w := BriefWatermark{LastRun: now.UTC().Format(time.RFC3339), Notes: map[string]string{}}
	var changed []vault.Note
	for _, n := range notes {
		w.Notes[n.RelPath] = n.SHA256
		if hadPrev && prev.Notes[n.RelPath] != n.SHA256 {
			changed = append(changed, n)
		}
	}
	if dbPath != "" {
		if tel, err := OpenTelemetry(dbPath); err == nil {
			for _, n := range changed {
				_, _ = tel.RecordEdit(vaultName, n.RelPath, "", noteTouched(n, now))
			}
			for _, n := range notes {
				_, _ = tel.SeedNote(vaultName, n.RelPath, noteTouched(n, now))
			}
			tel.Close()
		}
	}
	p := briefWatermarkPath(vaultRoot)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return w, err
	}
	raw, err := json.MarshalIndent(w, "", "  ")
	if err != nil {
		return w, err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return w, err
	}
	return w, os.Rename(tmp, p)
}

// noteTouched is the best "last edited" instant of a note: its updated header when
// parseable, else its mtime, never in the future.
func noteTouched(n vault.Note, now time.Time) time.Time {
	t := time.Time{}
	if d := noteUpdatedDate(n); d != "" {
		if x, err := time.Parse("2006-01-02", d); err == nil {
			t = x
		}
	}
	if t.IsZero() {
		if st, err := os.Stat(n.AbsPath); err == nil {
			t = st.ModTime()
		}
	}
	if t.IsZero() || t.After(now) {
		t = now
	}
	return t.UTC()
}

// BuildSleepBrief compiles the Sleep Packet for one vault.
func BuildSleepBrief(vaultName, vaultRoot string, opts BriefOptions) (*SleepBrief, error) {
	start := time.Now()
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	if opts.MaxConflicts <= 0 {
		opts.MaxConflicts = defaultBriefMaxConflicts
	}
	if opts.MaxItems <= 0 {
		opts.MaxItems = defaultBriefMaxItems
	}
	if opts.MaxNoteBytes <= 0 {
		opts.MaxNoteBytes = defaultOversizeBytes
	}
	if st, err := os.Stat(vaultRoot); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("vault root %s is not a directory", vaultRoot)
	}
	cache := analyseCache{}
	notes, err := vault.WalkNotes(vaultName, vaultRoot)
	if err != nil {
		return nil, err
	}
	wm, hasWM := LoadBriefWatermark(vaultRoot)
	full := opts.Full || !hasWM
	b := &SleepBrief{
		Schema: BriefSchemaVersion, Vault: vaultName, GeneratedAt: now.UTC().Format(time.RFC3339),
		DirtyDelta: []DirtyNoteDelta{}, ConflictClusters: []ConflictCluster{}, NearDuplicates: []BriefPair{},
		ConsolidationClusters: []ConsolidationGroup{}, DecayCandidates: []DecayCandidate{},
		RelativeDateLint: []RelativeDateFinding{}, BrokenLinks: []BrokenLink{},
		Hygiene:   BriefHygiene{OversizeNotes: []string{}, UnsyncedDecisions: []string{}},
		NextSteps: []string{},
	}
	b.Watermark = BriefWatermarkInfo{LastRun: wm.LastRun, TotalNotes: len(notes), FullScan: full}
	var lastRun time.Time
	if wm.LastRun != "" {
		lastRun, _ = time.Parse(time.RFC3339, wm.LastRun)
	}

	byPath := map[string]vault.Note{}
	var dirty []vault.Note
	dirtySet := map[string]bool{}
	for _, n := range notes {
		byPath[n.RelPath] = n
		prevSHA, seen := wm.Notes[n.RelPath]
		if full || !seen || prevSHA != n.SHA256 {
			dirty = append(dirty, n)
			dirtySet[n.RelPath] = true
		}
	}
	b.Watermark.DirtyNotes = len(dirty)

	// dirty_delta
	lastDay := ""
	if !lastRun.IsZero() {
		lastDay = lastRun.UTC().Format("2006-01-02")
	}
	for _, n := range dirty {
		if isCuratorCandidateExcluded(n) && !vault.IsDecisionLog(n.RelPath) {
			continue
		}
		_, seen := wm.Notes[n.RelPath]
		d := DirtyNoteDelta{Path: n.RelPath, Status: "changed", SizeBytes: n.SizeBytes}
		if !seen {
			d.Status = "new"
		}
		doc := cache.get(n)
		for _, l := range doc.lines {
			if l.date == "" || (lastDay != "" && seen && l.date < lastDay) {
				continue
			}
			d.DatedLines = append(d.DatedLines, BriefLine{Line: l.num, Date: l.date, Text: truncateUTF8(l.text, 240)})
			if len(d.DatedLines) >= 6 {
				break
			}
		}
		for e := range doc.entities {
			if !strings.HasPrefix(e, "link:") {
				d.Entities = append(d.Entities, e)
			}
		}
		sort.Strings(d.Entities)
		if len(d.Entities) > 10 {
			d.Entities = d.Entities[:10]
		}
		b.DirtyDelta = append(b.DirtyDelta, d)
	}
	sort.SliceStable(b.DirtyDelta, func(i, j int) bool { return b.DirtyDelta[i].Path < b.DirtyDelta[j].Path })
	if len(b.DirtyDelta) > opts.MaxItems*2 {
		b.DirtyDelta = b.DirtyDelta[:opts.MaxItems*2]
	}

	// conflict clusters & near duplicates (Stage 1-3 engine, dirty-only unless full)
	if len(dirty) > 0 {
		copts := CandidateOptions{DBPath: opts.DBPath, MaxPairs: opts.MaxConflicts * 2, cache: cache}
		if !full {
			for _, n := range dirty {
				copts.DirtyPaths = append(copts.DirtyPaths, n.RelPath)
			}
		}
		pairs, err := FindCandidatePairs(vaultName, vaultRoot, copts)
		if err != nil {
			return nil, err
		}
		var conflicts []BriefPair
		for _, p := range pairs {
			bp := briefPair(p, byPath)
			if p.Kind == PairKindNearDuplicate {
				if len(b.NearDuplicates) < opts.MaxConflicts {
					b.NearDuplicates = append(b.NearDuplicates, bp)
				}
				continue
			}
			if len(conflicts) < opts.MaxConflicts {
				conflicts = append(conflicts, bp)
			}
		}
		b.ConflictClusters = clusterPairs(conflicts)
	}

	b.ConsolidationClusters = consolidationGroups(notes, opts.MaxItems)
	if !full {
		kept := b.ConsolidationClusters[:0]
		for _, g := range b.ConsolidationClusters {
			for _, n := range g.Notes {
				if dirtySet[n] {
					kept = append(kept, g)
					break
				}
			}
		}
		b.ConsolidationClusters = kept
	}
	b.RelativeDateLint = relativeDateLint(dirty, now, opts.MaxItems)
	b.BrokenLinks = brokenLinks(vaultRoot, dirty, opts.MaxItems)

	if opts.DBPath != "" {
		if _, err := os.Stat(opts.DBPath); err == nil {
			if tel, err := OpenTelemetry(opts.DBPath); err == nil {
				if dc, err := tel.DecayCandidates(vaultName, vaultRoot, now, opts.MaxItems); err == nil && dc != nil {
					b.DecayCandidates = dc
				}
				tel.Close()
			}
		}
	}

	b.ProfileDossierDrift = profileDrift(vaultRoot, byPath, lastRun, now, opts.MaxItems)
	b.Hygiene = hygiene(vaultRoot, notes, byPath, opts.MaxNoteBytes, opts.MaxItems)

	// decay_candidates are advisory (parking is optional), so they never block a clean exit.
	b.Clean = len(b.ConflictClusters) == 0 && len(b.NearDuplicates) == 0 &&
		len(b.RelativeDateLint) == 0 && len(b.BrokenLinks) == 0 && !b.ProfileDossierDrift.NeedsRefresh &&
		b.Hygiene.OpenProposals == 0 && len(b.Hygiene.OversizeNotes) == 0 && len(b.Hygiene.UnsyncedDecisions) == 0 &&
		len(b.ConsolidationClusters) == 0
	b.NextSteps = nextSteps(b)
	b.ElapsedMs = round2ms(time.Since(start))
	return b, nil
}

func round2ms(d time.Duration) float64 {
	return float64(d.Microseconds()/10) / 100
}

func briefPair(p CandidatePair, byPath map[string]vault.Note) BriefPair {
	bp := BriefPair{NoteA: p.NoteA, NoteB: p.NoteB, Score: p.Score, Kind: p.Kind, TriggerSignals: p.Signals,
		SharedEntities: p.SharedEntities, LineA: p.LineA, LineB: p.LineB, Newer: p.Newer}
	bp.TextA = lineText(byPath[p.NoteA], p.LineA)
	bp.TextB = lineText(byPath[p.NoteB], p.LineB)
	switch {
	case p.Kind == PairKindNearDuplicate:
		bp.Suggested = "MERGE_DUP: merge into the richer note, archive the other verbatim"
	case p.Newer != "":
		older := p.NoteA
		if p.Newer == p.NoteA {
			older = p.NoteB
		}
		bp.Suggested = fmt.Sprintf("SUPERSEDE?: if %s states the current fact, memory_propose(kind=\"invalidate\") the stale line in %s", p.Newer, older)
	default:
		bp.Suggested = "FLAG_CONFLICT or NOOP: read both lines and decide"
	}
	return bp
}

func lineText(n vault.Note, num int) string {
	if num <= 0 || n.Raw == "" {
		return ""
	}
	lines := strings.Split(n.Raw, "\n")
	if num > len(lines) {
		return ""
	}
	return truncateUTF8(strings.TrimSpace(lines[num-1]), 280)
}

// clusterPairs unions pairs sharing a note into ranked clusters.
func clusterPairs(pairs []BriefPair) []ConflictCluster {
	parent := map[string]string{}
	var find func(string) string
	find = func(x string) string {
		if parent[x] == "" || parent[x] == x {
			parent[x] = x
			return x
		}
		r := find(parent[x])
		parent[x] = r
		return r
	}
	for _, p := range pairs {
		ra, rb := find(p.NoteA), find(p.NoteB)
		if ra != rb {
			if ra < rb {
				parent[rb] = ra
			} else {
				parent[ra] = rb
			}
		}
	}
	groups := map[string]*ConflictCluster{}
	var order []string
	for _, p := range pairs {
		r := find(p.NoteA)
		g := groups[r]
		if g == nil {
			g = &ConflictCluster{}
			groups[r] = g
			order = append(order, r)
		}
		g.Pairs = append(g.Pairs, p)
		if p.Score > g.Score {
			g.Score = p.Score
		}
		for _, n := range []string{p.NoteA, p.NoteB} {
			if !containsStr(g.Notes, n) {
				g.Notes = append(g.Notes, n)
			}
		}
	}
	out := make([]ConflictCluster, 0, len(order))
	for _, r := range order {
		g := groups[r]
		sort.Strings(g.Notes)
		out = append(out, *g)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	for i := range out {
		out[i].ID = fmt.Sprintf("c%02d", i+1)
	}
	return out
}

func containsStr(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// consolidationGroups finds >=3 small active notes in one folder sharing a slug prefix
// (officina-neri, officina-neri-rinnovo, officina-neri-tariffe).
func consolidationGroups(notes []vault.Note, limit int) []ConsolidationGroup {
	type key struct{ dir, prefix string }
	groups := map[key][]vault.Note{}
	for _, n := range notes {
		if isCuratorCandidateExcluded(n) || n.SizeBytes > smallNoteBytes || IsPinnedPath(n.RelPath) {
			continue
		}
		dir := filepath.ToSlash(filepath.Dir(n.RelPath))
		toks := strings.Split(strings.TrimSuffix(filepath.Base(n.RelPath), ".md"), "-")
		var p string
		switch {
		case len(toks) >= 2 && len(toks[0]) >= 3:
			p = toks[0] + "-" + toks[1]
		case len(toks) == 1 && len(toks[0]) >= 4:
			p = toks[0] + "-"
		default:
			continue
		}
		groups[key{dir, p}] = append(groups[key{dir, p}], n)
	}
	// Single-token slugs ("officina-") join the two-token group they prefix.
	for k, ns := range groups {
		if !strings.HasSuffix(k.prefix, "-") {
			continue
		}
		for k2 := range groups {
			if k2.dir == k.dir && k2 != k && strings.HasPrefix(k2.prefix, k.prefix) {
				groups[k2] = append(groups[k2], ns...)
				delete(groups, k)
				break
			}
		}
	}
	var out []ConsolidationGroup
	for k, ns := range groups {
		if len(ns) < 3 {
			continue
		}
		g := ConsolidationGroup{Key: k.dir + "/" + strings.TrimSuffix(k.prefix, "-")}
		for _, n := range ns {
			g.Notes = append(g.Notes, n.RelPath)
			g.TotalBytes += n.SizeBytes
		}
		sort.Strings(g.Notes)
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i].Notes) != len(out[j].Notes) {
			return len(out[i].Notes) > len(out[j].Notes)
		}
		return out[i].Key < out[j].Key
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// relativeTerms maps unanchored relative date expressions to day offsets.
var relativeTerms = []struct {
	re     *regexp.Regexp
	term   string
	offset int
}{
	{regexp.MustCompile(`(?i)\bl'altro ieri\b`), "l'altro ieri", -2},
	{regexp.MustCompile(`(?i)\bdopodomani\b`), "dopodomani", 2},
	{regexp.MustCompile(`(?i)\bieri\b`), "ieri", -1},
	{regexp.MustCompile(`(?i)\bdomani\b`), "domani", 1},
	{regexp.MustCompile(`(?i)\bsettimana scorsa\b`), "settimana scorsa", -7},
	{regexp.MustCompile(`(?i)\bsettimana prossima\b`), "settimana prossima", 7},
	{regexp.MustCompile(`(?i)\bmese scorso\b`), "mese scorso", -30},
	{regexp.MustCompile(`(?i)\bmese prossimo\b`), "mese prossimo", 30},
	{regexp.MustCompile(`(?i)\byesterday\b`), "yesterday", -1},
	{regexp.MustCompile(`(?i)\btomorrow\b`), "tomorrow", 1},
	{regexp.MustCompile(`(?i)\blast week\b`), "last week", -7},
	{regexp.MustCompile(`(?i)\bnext week\b`), "next week", 7},
	{regexp.MustCompile(`(?i)\blast month\b`), "last month", -30},
	{regexp.MustCompile(`(?i)\bnext month\b`), "next month", 30},
}

var reFenceLine = regexp.MustCompile("^\\s{0,3}(```|~~~)")

// relativeDateLint flags relative date terms on lines with no ISO date nearby (same line or
// the previous line), suggesting the date resolved against the note's updated date.
func relativeDateLint(notes []vault.Note, now time.Time, limit int) []RelativeDateFinding {
	out := []RelativeDateFinding{}
	for _, n := range notes {
		if isCuratorCandidateExcluded(n) {
			continue
		}
		anchor := noteTouched(n, now)
		lines := strings.Split(n.Raw, "\n")
		inFence := false
		for i, l := range lines {
			if reFenceLine.MatchString(l) {
				inFence = !inFence
				continue
			}
			if inFence || reISODate.MatchString(l) || (i > 0 && reISODate.MatchString(lines[i-1]) && !strings.HasPrefix(strings.TrimSpace(lines[i-1]), "updated") && !reHeaderLine.MatchString(strings.TrimSpace(lines[i-1]))) {
				continue
			}
			for _, rt := range relativeTerms {
				if rt.re.MatchString(l) {
					out = append(out, RelativeDateFinding{Path: n.RelPath, Line: i + 1, Term: rt.term,
						Text: truncateUTF8(strings.TrimSpace(l), 200), Anchor: anchor.Format("2006-01-02"),
						Suggested: anchor.AddDate(0, 0, rt.offset).Format("2006-01-02")})
					break
				}
			}
			if len(out) >= limit {
				return out
			}
		}
	}
	return out
}

var reMdLink = regexp.MustCompile(`\[[^\]]*\]\(([^)\s]+\.md)(?:#[^)]*)?\)`)

// brokenLinks reports relative .md links (resolved against the note's folder, then the vault
// root) whose target does not exist.
func brokenLinks(vaultRoot string, notes []vault.Note, limit int) []BrokenLink {
	out := []BrokenLink{}
	for _, n := range notes {
		dir := filepath.Dir(filepath.FromSlash(n.RelPath))
		inFence := false
		for i, l := range strings.Split(n.Raw, "\n") {
			if reFenceLine.MatchString(l) {
				inFence = !inFence
				continue
			}
			if inFence {
				continue
			}
			for _, m := range reMdLink.FindAllStringSubmatch(l, -1) {
				target := m[1]
				if strings.Contains(target, "://") || strings.HasPrefix(target, "mailto:") {
					continue
				}
				if exists(filepath.Join(vaultRoot, dir, filepath.FromSlash(target))) ||
					exists(filepath.Join(vaultRoot, filepath.FromSlash(strings.TrimPrefix(target, "/")))) {
					continue
				}
				out = append(out, BrokenLink{Path: n.RelPath, Line: i + 1, Target: target})
				if len(out) >= limit {
					return out
				}
			}
		}
	}
	return out
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

var reDecisionBullet = regexp.MustCompile(`^\s*[-*+]\s+\[?(\d{4}-\d{2}-\d{2})`)

func profileDrift(vaultRoot string, byPath map[string]vault.Note, reviewed, now time.Time, limit int) ProfileDrift {
	d := ProfileDrift{}
	prof, ok := byPath[ProfileRelPath]
	if !ok {
		if p, err := vault.ParseNote("", vaultRoot, ProfileRelPath); err == nil {
			prof, ok = p, true
		}
	}
	since := time.Time{}
	if ok {
		d.ProfilePath = ProfileRelPath
		// The updated header wins over mtime: git checkouts reset mtimes and would hide drift.
		since = noteTouched(prof, now)
		d.ProfileUpdated = since.UTC().Format("2006-01-02")
		if reviewed.After(since) {
			since = reviewed // drift already reviewed at the last --mark-brief-done
		}
		auto := ExtractProfileAutoSection(prof.Raw)
		if _, fs := SplitForesight(auto); fs != "" {
			d.ExpiredLoops = len(ParseForesight(fs)) - len(PruneForesight(ParseForesight(fs), now))
		}
	}
	day := since.UTC().Format("2006-01-02")
	var rels []string
	for rel := range byPath {
		if vault.IsDecisionLog(rel) {
			rels = append(rels, rel)
		}
	}
	sort.Strings(rels)
	for _, rel := range rels {
		for i, l := range strings.Split(byPath[rel].Raw, "\n") {
			m := reDecisionBullet.FindStringSubmatch(l)
			if m == nil || (ok && m[1] <= day) {
				continue
			}
			d.DecisionsSince = append(d.DecisionsSince, BriefLine{Line: i + 1, Date: m[1], Text: truncateUTF8(rel+": "+strings.TrimSpace(l), 240)})
		}
	}
	sort.SliceStable(d.DecisionsSince, func(i, j int) bool { return d.DecisionsSince[i].Date > d.DecisionsSince[j].Date })
	if len(d.DecisionsSince) > limit {
		d.DecisionsSince = d.DecisionsSince[:limit]
	}
	if ok {
		if hubs, err := SelectDossierHubs(vaultRoot, since, 5); err == nil {
			d.HubsChanged = hubs
		}
	}
	d.NeedsRefresh = d.ExpiredLoops > 0 || (ok && (len(d.DecisionsSince) > 0 || len(d.HubsChanged) > 0))
	return d
}

func hygiene(vaultRoot string, notes []vault.Note, byPath map[string]vault.Note, maxBytes, limit int) BriefHygiene {
	h := BriefHygiene{OversizeNotes: []string{}, UnsyncedDecisions: []string{}}
	if props, err := proposal.List(vaultRoot, false); err == nil {
		h.OpenProposals = len(props)
	}
	for _, n := range notes {
		if int(n.SizeBytes) > maxBytes && !isCuratorCandidateExcluded(n) {
			h.OversizeNotes = append(h.OversizeNotes, n.RelPath)
		}
	}
	sort.Strings(h.OversizeNotes)
	var rels []string
	for rel := range byPath {
		if vault.IsDecisionLog(rel) {
			rels = append(rels, rel)
		}
	}
	sort.Strings(rels)
	for _, rel := range rels {
		for _, line := range strings.Split(byPath[rel].Raw, "\n") {
			m := reDecisionTarget.FindStringSubmatch(strings.TrimSpace(line))
			if len(m) != 4 {
				continue
			}
			decDate, decText, target := m[1], m[2], m[3]
			t, ok := byPath[target]
			if ok && t.Updated != "" && t.Updated < decDate && !decisionAlreadyIn(vaultRoot, target, decText) {
				h.UnsyncedDecisions = append(h.UnsyncedDecisions, fmt.Sprintf("%s %s -> %s", decDate, truncateUTF8(decText, 120), target))
			}
		}
	}
	if len(h.UnsyncedDecisions) > limit {
		h.UnsyncedDecisions = h.UnsyncedDecisions[:limit]
	}
	if len(h.OversizeNotes) > limit {
		h.OversizeNotes = h.OversizeNotes[:limit]
	}
	return h
}

func nextSteps(b *SleepBrief) []string {
	if b.Clean {
		return []string{"clean: nothing to curate, exit now (then run `memtwig curate --mark-brief-done`)"}
	}
	var s []string
	if len(b.ConflictClusters) > 0 {
		s = append(s, "adjudicate conflict_clusters: NOOP | SUPERSEDE via memory_propose(kind=\"invalidate\") | MERGE | FLAG_CONFLICT (provenance: decision/manual > agent > imported)")
	}
	if len(b.NearDuplicates) > 0 {
		s = append(s, "merge near_duplicates into the richer note (archive the other verbatim)")
	}
	if len(b.RelativeDateLint) > 0 {
		s = append(s, "replace unanchored relative dates with the suggested ISO date")
	}
	if len(b.BrokenLinks) > 0 {
		s = append(s, "fix broken_links (rename target or update the link)")
	}
	if b.ProfileDossierDrift.NeedsRefresh {
		s = append(s, "refresh persona/profile.md and hubs_changed auto blocks with prediction-error deltas only; prune expired open loops")
	}
	if len(b.DecayCandidates) > 0 {
		s = append(s, "review decay_candidates: park or archive cold notes (never owner:/persona/decisions)")
	}
	if b.Hygiene.OpenProposals > 0 {
		s = append(s, "decide open proposals with memory_proposals + memory_proposal_decide")
	}
	if len(b.Hygiene.OversizeNotes) > 0 {
		s = append(s, "run `memtwig split --all-oversize`")
	}
	if len(b.Hygiene.UnsyncedDecisions) > 0 {
		s = append(s, "sync decisions into their linked notes")
	}
	if len(b.ConsolidationClusters) > 0 {
		s = append(s, "consider consolidating fragmented small notes in consolidation_clusters into a hub")
	}
	s = append(s, "finish with `memtwig curate --mark-brief-done`")
	return s
}
