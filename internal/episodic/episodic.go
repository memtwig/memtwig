// Package episodic implements memtwig's append-only episodic memory: one
// short line per episode, stored as JSONL inside the vault, with dyadic
// summary nodes built over the episode sequence. The logarithmic-decay
// timeline (Cover) renders the whole history in a small fixed budget:
// old episodes collapse into large summary blocks, recent ones stay raw.
//
// The JSONL log under <vault>/.episodes/<scope>.jsonl is canonical; the
// SQLite index (internal/index) is fully rebuildable from it.
package episodic

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// MaxEpisodeBytes caps one episode (or summary) at 280 UTF-8 bytes.
	MaxEpisodeBytes = 280
	// RawMax is the largest dyadic block summarized directly from raw
	// episodes; larger blocks merge their two child summaries.
	RawMax = 16
	// DefaultBudget is the default number of timeline blocks.
	DefaultBudget = 20
	// MaxBudget caps the timeline budget accepted by any handler: a client
	// cannot force an unbounded render by asking for an enormous budget.
	MaxBudget = 256
	// MaxEpisodesInState caps how many episodes LoadState will materialize
	// from a (possibly corrupt or hostile) JSONL log. Legitimate logs are
	// sequential; anything beyond this / out of sequence is skipped rather
	// than risking a panic or OOM from a bogus idx.
	MaxEpisodesInState = 1000000
	// DefaultScope is the scope used when none is given.
	DefaultScope = "default"
	// EpisodesDirName is the vault-relative directory holding episode logs.
	EpisodesDirName = ".episodes"
)

// Record types written to the JSONL log.
const (
	RecordEpisode       = "episode"
	RecordSummary       = "summary"
	RecordForgetSummary = "forget_summary"
	RecordForgetEpisode = "forget_episode"
)

// Node modes.
const (
	ModeRaw   = "raw"
	ModeMerge = "merge"
)

var scopeRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// Episode is one append-only memory line.
type Episode struct {
	Idx       int    `json:"idx"`
	Date      string `json:"date"`
	Text      string `json:"text"`
	CreatedAt string `json:"created_at"`
	Forgotten bool   `json:"forgotten,omitempty"`
}

// Node is a valid summary over the dyadic interval [Start, End).
type Node struct {
	Start     int    `json:"start"`
	End       int    `json:"end"`
	Summary   string `json:"summary"`
	UpdatedAt string `json:"updated_at"`
	Mode      string `json:"mode,omitempty"`
}

// State is the reconstructed in-memory view of one scope's log.
type State struct {
	Scope     string    `json:"scope"`
	Episodes  []Episode `json:"episodes"`
	Summaries []Node    `json:"summaries"`
	Total     int       `json:"total"`
	byEpisode map[int]*Episode
	bySummary map[[2]int]*Node
}

// TotalEpisodes returns the number of episodes ever added (forgotten included).
func (s *State) TotalEpisodes() int {
	if s == nil {
		return 0
	}
	return s.Total
}

// EpisodeAt returns the episode at idx, if it exists.
func (s *State) EpisodeAt(idx int) (Episode, bool) {
	if s == nil || idx < 0 || idx >= len(s.Episodes) {
		return Episode{}, false
	}
	return s.Episodes[idx], true
}

// SummaryFor returns the valid summary node for [start, end), if any.
func (s *State) SummaryFor(start, end int) (Node, bool) {
	if s == nil {
		return Node{}, false
	}
	if n, ok := s.bySummary[[2]int{start, end}]; ok {
		return *n, true
	}
	for _, n := range s.Summaries {
		if n.Start == start && n.End == end {
			return n, true
		}
	}
	return Node{}, false
}

// ActiveEpisodes returns the non-forgotten episodes in [start, end).
// Episodes are stored slice-indexed by Idx, so this is O(range), not O(T).
func (s *State) ActiveEpisodes(start, end int) []Episode {
	if s == nil {
		return nil
	}
	if start < 0 {
		start = 0
	}
	if end > len(s.Episodes) {
		end = len(s.Episodes)
	}
	var out []Episode
	for i := start; i < end; i++ {
		ep := s.Episodes[i]
		if ep.Idx >= start && ep.Idx < end && !ep.Forgotten {
			out = append(out, ep)
		}
	}
	return out
}

// ActiveCount counts the non-forgotten episodes in [start, end).
func (s *State) ActiveCount(start, end int) int {
	return len(s.ActiveEpisodes(start, end))
}

// TrimToMaxEpisodeBytes normalizes whitespace/newlines in s and, when the
// result exceeds MaxEpisodeBytes, truncates it UTF-8-safely on a word
// boundary within the cap. It is the post-processing applied to LLM
// compression output so an over-long reply can never fail validation (and
// burn the compression loop / monthly budget retrying the same block).
func TrimToMaxEpisodeBytes(s string) string {
	clean := strings.Join(strings.Fields(s), " ")
	if len(clean) <= MaxEpisodeBytes {
		return clean
	}
	// Cut on a rune boundary at or below the cap.
	cut := clean[:MaxEpisodeBytes]
	for len(cut) > 0 && !utf8.ValidString(cut) {
		_, size := utf8.DecodeLastRuneInString(cut)
		if size <= 0 {
			break
		}
		cut = cut[:len(cut)-size]
	}
	// Prefer the last word boundary inside the cut.
	if i := strings.LastIndexByte(cut, ' '); i > 0 {
		cut = cut[:i]
	}
	return strings.TrimSpace(cut)
}

// NormalizeText collapses all whitespace (including \r, \n, \t) into single
// spaces, trims, and rejects empty text or text over MaxEpisodeBytes bytes.
func NormalizeText(s string) (string, error) {
	out := strings.Join(strings.Fields(s), " ")
	if out == "" {
		return "", fmt.Errorf("episodic: text is empty")
	}
	if len(out) > MaxEpisodeBytes {
		return "", fmt.Errorf("episodic: text is %d bytes, maximum is %d bytes", len(out), MaxEpisodeBytes)
	}
	return out, nil
}

// NormalizeEpisodeText is an alias for NormalizeText.
func NormalizeEpisodeText(s string) (string, error) { return NormalizeText(s) }

// NormalizeScope validates (and lowercases) a scope name. Empty means default.
func NormalizeScope(scope string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(scope))
	if s == "" {
		return DefaultScope, nil
	}
	if !scopeRe.MatchString(s) {
		return "", fmt.Errorf("episodic: invalid scope %q (must match %s)", scope, scopeRe.String())
	}
	return s, nil
}

// ValidScope reports whether scope is a valid (or empty/default) scope name.
func ValidScope(scope string) bool {
	_, err := NormalizeScope(scope)
	return err == nil
}

// EpisodesDir returns <vaultRoot>/.episodes.
func EpisodesDir(vaultRoot string) string {
	return filepath.Join(vaultRoot, EpisodesDirName)
}

// EpisodesPath returns the canonical JSONL log path for a vault+scope.
func EpisodesPath(vaultRoot, scope string) (string, error) {
	s, err := NormalizeScope(scope)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(vaultRoot) == "" {
		return "", fmt.Errorf("episodic: empty vault root")
	}
	return filepath.Join(EpisodesDir(vaultRoot), s+".jsonl"), nil
}

// ScopePath is an alias for EpisodesPath.
func ScopePath(vaultRoot, scope string) (string, error) { return EpisodesPath(vaultRoot, scope) }

// RelPath returns the vault-relative log path for a scope (slash-separated),
// the path used as rel_path in the SQLite index.
func RelPath(scope string) (string, error) {
	s, err := NormalizeScope(scope)
	if err != nil {
		return "", err
	}
	return EpisodesDirName + "/" + s + ".jsonl", nil
}

// ValidateDate validates a YYYY-MM-DD date (empty is allowed by callers that
// substitute today).
func ValidateDate(date string) error {
	d := strings.TrimSpace(date)
	if d == "" {
		return fmt.Errorf("episodic: empty date")
	}
	t, err := time.Parse("2006-01-02", d)
	if err != nil || t.Format("2006-01-02") != d {
		return fmt.Errorf("episodic: invalid date %q (want YYYY-MM-DD)", date)
	}
	return nil
}

func todayUTC() string { return time.Now().UTC().Format("2006-01-02") }
func nowUTC() string   { return time.Now().UTC().Format(time.RFC3339) }

// IsDyadic reports whether [start, end) is an aligned power-of-two interval.
func IsDyadic(start, end int) bool {
	size := end - start
	if size <= 0 || start < 0 {
		return false
	}
	if size&(size-1) != 0 { // not a power of two
		return false
	}
	return start%size == 0
}

// ValidateDyadic checks a dyadic interval and returns its size.
func ValidateDyadic(start, end int) (int, error) {
	if start < 0 {
		return 0, fmt.Errorf("episodic: invalid interval [%d,%d): negative start", start, end)
	}
	if end <= start {
		return 0, fmt.Errorf("episodic: invalid interval [%d,%d): empty or reversed", start, end)
	}
	if !IsDyadic(start, end) {
		return 0, fmt.Errorf("episodic: interval [%d,%d) is not dyadic (size must be a power of two and start aligned)", start, end)
	}
	return end - start, nil
}

// ModeForSize returns the compression mode for a block of the given size.
func ModeForSize(size int) string {
	if size > RawMax {
		return ModeMerge
	}
	return ModeRaw
}

func nodeKey(start, end int) [2]int { return [2]int{start, end} }

// rawRecord is the on-disk JSONL shape; pointer fields keep idx/start=0 present.
type rawRecord struct {
	Type      string `json:"type"`
	Idx       *int   `json:"idx,omitempty"`
	Date      string `json:"date,omitempty"`
	Text      string `json:"text,omitempty"`
	CreatedAt string `json:"created_at,omitempty"`
	Start     *int   `json:"start,omitempty"`
	End       *int   `json:"end,omitempty"`
	Summary   string `json:"summary,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

// LoadState reconstructs the state of one scope from its append-only JSONL
// log. A missing log yields an empty state (no error).
func LoadState(vaultRoot, scope string) (*State, error) {
	s, err := NormalizeScope(scope)
	if err != nil {
		return nil, err
	}
	path, err := EpisodesPath(vaultRoot, s)
	if err != nil {
		return nil, err
	}
	st := &State{
		Scope:     s,
		Episodes:  []Episode{},
		Summaries: []Node{},
		byEpisode: map[int]*Episode{},
		bySummary: map[[2]int]*Node{},
	}
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return st, nil
		}
		return nil, err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec rawRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			return nil, fmt.Errorf("episodic: %s:%d: invalid JSONL record: %w", path, lineNo, err)
		}
		applyRecord(st, rec)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("episodic: read %s: %w", path, err)
	}
	st.rebuildMaps()
	st.Total = len(st.Episodes)
	return st, nil
}

func applyRecord(st *State, rec rawRecord) {
	switch rec.Type {
	case RecordEpisode:
		idx := 0
		if rec.Idx != nil {
			idx = *rec.Idx
		}
		// Episodes are appended sequentially (idx == len at append time).
		// A corrupt or hostile log must never panic or OOM here: negative,
		// out-of-sequence, or absurd idx values are skipped, not grown to.
		if idx < 0 || idx > len(st.Episodes) || idx >= MaxEpisodesInState {
			return
		}
		// Never overwrite an existing episode on duplicate idx (e.g. after a
		// multi-device git merge): append as a new episode instead of losing data
		// or clearing a Forgotten flag.
		if idx < len(st.Episodes) {
			if st.Episodes[idx].Text == rec.Text && st.Episodes[idx].CreatedAt == rec.CreatedAt {
				return
			}
			idx = len(st.Episodes)
			if idx >= MaxEpisodesInState {
				return
			}
		}
		for len(st.Episodes) <= idx {
			st.Episodes = append(st.Episodes, Episode{Idx: len(st.Episodes)})
		}
		ep := Episode{Idx: idx, Date: rec.Date, Text: rec.Text, CreatedAt: rec.CreatedAt}
		st.Episodes[idx] = ep
	case RecordSummary:
		if rec.Start == nil || rec.End == nil {
			return
		}
		sum, err := NormalizeText(rec.Summary)
		if err != nil {
			return // an invalid summary is never valid state
		}
		start, end := *rec.Start, *rec.End
		if start < 0 || end <= start || !IsDyadic(start, end) {
			return // non-dyadic / reversed intervals are never valid state
		}
		node := Node{Start: start, End: end, Summary: sum, UpdatedAt: rec.UpdatedAt, Mode: ModeForSize(end - start)}
		found := false
		for i := range st.Summaries {
			if st.Summaries[i].Start == start && st.Summaries[i].End == end {
				st.Summaries[i] = node
				found = true
				break
			}
		}
		if !found {
			st.Summaries = append(st.Summaries, node)
		}
	case RecordForgetSummary:
		if rec.Start == nil || rec.End == nil {
			return
		}
		start, end := *rec.Start, *rec.End
		kept := st.Summaries[:0]
		for _, n := range st.Summaries {
			if n.Start == start && n.End == end {
				continue
			}
			kept = append(kept, n)
		}
		st.Summaries = kept
	case RecordForgetEpisode:
		if rec.Idx == nil {
			return
		}
		idx := *rec.Idx
		if idx >= 0 && idx < len(st.Episodes) {
			st.Episodes[idx].Forgotten = true
		}
		// Defensive: any summary covering a forgotten episode is invalid.
		// (Forget also writes explicit forget_summary records for ancestors.)
		kept := st.Summaries[:0]
		for _, n := range st.Summaries {
			if idx >= n.Start && idx < n.End {
				continue
			}
			kept = append(kept, n)
		}
		st.Summaries = kept
	default:
		// Unknown record types are ignored for forward compatibility.
	}
}

func (s *State) rebuildMaps() {
	s.byEpisode = make(map[int]*Episode, len(s.Episodes))
	for i := range s.Episodes {
		s.byEpisode[s.Episodes[i].Idx] = &s.Episodes[i]
	}
	s.bySummary = make(map[[2]int]*Node, len(s.Summaries))
	// Sort summaries deterministically (start, then end).
	sort.Slice(s.Summaries, func(i, j int) bool {
		if s.Summaries[i].Start != s.Summaries[j].Start {
			return s.Summaries[i].Start < s.Summaries[j].Start
		}
		return s.Summaries[i].End < s.Summaries[j].End
	})
	for i := range s.Summaries {
		n := &s.Summaries[i]
		if n.Mode == "" {
			n.Mode = ModeForSize(n.End - n.Start)
		}
		s.bySummary[nodeKey(n.Start, n.End)] = n
	}
	s.Total = len(s.Episodes)
}

// ListScopes returns the sorted scope names with a log in the vault.
func ListScopes(vaultRoot string) ([]string, error) {
	dir := EpisodesDir(vaultRoot)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, err
	}
	scopes := []string{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		name := strings.TrimSuffix(e.Name(), ".jsonl")
		if !scopeRe.MatchString(name) {
			continue
		}
		scopes = append(scopes, name)
	}
	sort.Strings(scopes)
	return scopes, nil
}

// --- locking & append -------------------------------------------------------
//
// acquireLock lives in lock_unix.go / lock_windows.go: a kernel-level
// flock (unix) serializes the read-modify-write cycle that assigns the
// next episode index. The .lock file itself is never removed while held
// (unlinking would break the lock for other waiters).

func appendRecords(vaultRoot, scope string, recs []rawRecord) error {
	path, err := EpisodesPath(vaultRoot, scope)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	for _, rec := range recs {
		b, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		b = append(b, '\n')
		if _, err := f.Write(b); err != nil {
			return err
		}
	}
	return f.Sync()
}

func intPtr(v int) *int { return &v }

// --- Add --------------------------------------------------------------------

// AddResult reports the outcome of an Add. Pending is the block this Add
// just closed (see JustClosedPending); NextPending is the next block ready
// for bottom-up compression.
type AddResult struct {
	Episode     *Episode      `json:"episode"`
	Total       int           `json:"total"`
	Pending     *PendingBlock `json:"pending,omitempty"`
	NextPending *PendingBlock `json:"next_pending,omitempty"`
}

// Add appends one episode to the vault+scope log. date may be empty (today,
// UTC). Text is normalized and capped at MaxEpisodeBytes.
func Add(vaultRoot, scope, date, text string) (AddResult, error) {
	s, err := NormalizeScope(scope)
	if err != nil {
		return AddResult{}, err
	}
	clean, err := NormalizeText(text)
	if err != nil {
		return AddResult{}, err
	}
	d := strings.TrimSpace(date)
	if d == "" {
		d = todayUTC()
	} else if err := ValidateDate(d); err != nil {
		return AddResult{}, err
	}
	release, err := acquireLock(vaultRoot)
	if err != nil {
		return AddResult{}, err
	}
	defer release()

	st, err := LoadState(vaultRoot, s)
	if err != nil {
		return AddResult{}, err
	}
	ep := Episode{Idx: st.Total, Date: d, Text: clean, CreatedAt: nowUTC()}
	rec := rawRecord{Type: RecordEpisode, Idx: intPtr(ep.Idx), Date: ep.Date, Text: ep.Text, CreatedAt: ep.CreatedAt}
	if err := appendRecords(vaultRoot, s, []rawRecord{rec}); err != nil {
		return AddResult{}, err
	}
	st.Episodes = append(st.Episodes, ep)
	st.rebuildMaps()
	res := AddResult{Episode: &ep, Total: st.Total, Pending: JustClosedPending(st), NextPending: NextReadyPending(st)}
	return res, nil
}
