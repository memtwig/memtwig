package episodic

import (
	"errors"
	"fmt"
	"math"
	"sort"
)

// Span is one block of a timeline (or zoom result). Cover only sets
// Start/End; Timeline and Zoom populate the remaining fields.
type Span struct {
	Start     int    `json:"start"`
	End       int    `json:"end"`
	Text      string `json:"text,omitempty"`
	Summary   string `json:"summary,omitempty"`
	Date      string `json:"date,omitempty"`
	Pending   bool   `json:"pending,omitempty"`
	Mode      string `json:"mode,omitempty"`
	Forgotten bool   `json:"forgotten,omitempty"`
}

// Size returns the number of episode positions covered.
func (s Span) Size() int { return s.End - s.Start }

// PendingBlock is a dyadic node awaiting compression.
type PendingBlock struct {
	Start  int      `json:"start"`
	End    int      `json:"end"`
	Mode   string   `json:"mode"` // raw | merge
	Inputs []string `json:"inputs"`
	Ready  bool     `json:"ready"`
}

// Size returns the block size (a power of two, >= 2 for pending blocks).
func (p PendingBlock) Size() int { return p.End - p.Start }

// Cover tiles [0, T) with dyadic blocks using at most budget blocks when
// possible, with logarithmic decay: blocks grow toward the past and shrink
// toward the recent end. It binary-searches the smallest alpha for which the
// greedy left-to-right tiling (at position p the largest aligned power of
// two not exceeding max(1, floor(alpha*(T-p)))) fits the budget, then spends
// any leftover budget splitting the rightmost block larger than 1.
func Cover(T, budget int) []Span {
	if T <= 0 || budget <= 0 {
		return []Span{}
	}
	if T <= budget {
		spans := make([]Span, 0, T)
		for i := 0; i < T; i++ {
			spans = append(spans, Span{Start: i, End: i + 1})
		}
		return spans
	}
	tile := func(alpha float64) []Span {
		var spans []Span
		for p := 0; p < T; {
			remaining := T - p
			capSize := int(math.Floor(alpha * float64(remaining)))
			if capSize < 1 {
				capSize = 1
			}
			size := largestDyadic(p, remaining, capSize)
			spans = append(spans, Span{Start: p, End: p + size})
			p += size
		}
		return spans
	}
	lo, hi := 0.0, float64(T)
	for i := 0; i < 60; i++ {
		mid := (lo + hi) / 2
		if len(tile(mid)) <= budget {
			hi = mid
		} else {
			lo = mid
		}
	}
	spans := tile(hi)
	// Spend leftover budget on the most recent (rightmost) splittable spans.
	for len(spans) < budget {
		idx := -1
		for i := len(spans) - 1; i >= 0; i-- {
			if spans[i].End-spans[i].Start > 1 {
				idx = i
				break
			}
		}
		if idx < 0 {
			break
		}
		s := spans[idx]
		mid := s.Start + (s.End-s.Start)/2
		left := Span{Start: s.Start, End: mid}
		right := Span{Start: mid, End: s.End}
		spans = append(spans[:idx], append([]Span{left, right}, spans[idx+1:]...)...)
	}
	return spans
}

// largestDyadic returns the largest power-of-two size with p%size==0,
// size <= remaining and size <= capSize. Size 1 always qualifies.
func largestDyadic(p, remaining, capSize int) int {
	limit := remaining
	if capSize < limit {
		limit = capSize
	}
	size := 1
	for size*2 <= limit && p%(size*2) == 0 {
		size *= 2
	}
	return size
}

// makePendingBlock builds the pending block for one closed dyadic interval.
// ok=false when the block has a valid summary or no active content.
func makePendingBlock(state *State, start, end int) (PendingBlock, bool) {
	size := end - start
	if _, ok := state.SummaryFor(start, end); ok {
		return PendingBlock{}, false
	}
	blk := PendingBlock{Start: start, End: end, Mode: ModeForSize(size)}
	if size <= RawMax {
		active := state.ActiveEpisodes(start, end)
		if len(active) == 0 {
			return PendingBlock{}, false
		}
		blk.Ready = true
		for _, ep := range active {
			blk.Inputs = append(blk.Inputs, ep.Text)
		}
		return blk, true
	}
	if state.ActiveCount(start, end) == 0 {
		return PendingBlock{}, false
	}
	mid := start + size/2
	var inputs []string
	leftActive := state.ActiveCount(start, mid) > 0
	rightActive := state.ActiveCount(mid, end) > 0
	left, lok := state.SummaryFor(start, mid)
	right, rok := state.SummaryFor(mid, end)
	if leftActive && lok {
		inputs = append(inputs, left.Summary)
	}
	if rightActive && rok {
		inputs = append(inputs, right.Summary)
	}
	blk.Inputs = inputs
	// A half whose episodes were all forgotten has no summary by design and
	// must not permanently deadlock ancestor merges.
	blk.Ready = (!leftActive || lok) && (!rightActive || rok) && len(inputs) > 0
	return blk, true
}

// JustClosedPending returns the block completed by the most recent Add: the
// largest dyadic block ending exactly at Total (size = lowbit(Total)), when
// it is pending. At powers of two this is the whole [0, Total) block.
func JustClosedPending(state *State) *PendingBlock {
	if state == nil || state.Total < 2 {
		return nil
	}
	size := state.Total & -state.Total
	if size < 2 {
		return nil
	}
	blk, ok := makePendingBlock(state, state.Total-size, state.Total)
	if !ok {
		return nil
	}
	return &blk
}

// PendingNodes lists every closed dyadic block (size >= 2, end <= Total)
// without a valid summary, ordered bottom-up (size, then start). Raw blocks
// (size <= RawMax) are summarized from their active episodes; merge blocks
// from their two child summaries and are Ready only when both children have
// valid summaries. Blocks whose episodes are all forgotten are not pending.
func PendingNodes(state *State) []PendingBlock {
	if state == nil || state.Total < 2 {
		return nil
	}
	var out []PendingBlock
	for size := 2; size <= state.Total; size *= 2 {
		for start := 0; start+size <= state.Total; start += size {
			end := start + size
			blk, ok := makePendingBlock(state, start, end)
			if !ok {
				continue
			}
			out = append(out, blk)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		si, sj := out[i].Size(), out[j].Size()
		if si != sj {
			return si < sj
		}
		return out[i].Start < out[j].Start
	})
	return out
}

// NextReadyPending returns the first pending block ready for compression
// (bottom-up), or nil when there is none.
func NextReadyPending(state *State) *PendingBlock {
	for _, b := range PendingNodes(state) {
		if b.Ready {
			blk := b
			return &blk
		}
	}
	return nil
}

// CompressResult reports a written summary node and the next ready block.
type CompressResult struct {
	Node        Node          `json:"node"`
	NextPending *PendingBlock `json:"next_pending,omitempty"`
}

// Compress validates a dyadic interval and summary (<= MaxEpisodeBytes, one
// line) and appends a summary record. Latest summary for a node wins.
func Compress(vaultRoot, scope string, start, end int, summary string) (CompressResult, error) {
	return compressWithGuard(vaultRoot, scope, start, end, summary, -1)
}

// compressWithGuard writes a summary under flock; when expectedActive >= 0 it
// verifies that no leaf inside [start, end) was forgotten concurrently (e.g.
// while an external LLM call was in flight), preventing forgotten episodes from
// being resurrected in a stale summary.
func compressWithGuard(vaultRoot, scope string, start, end int, summary string, expectedActive int) (CompressResult, error) {
	s, err := NormalizeScope(scope)
	if err != nil {
		return CompressResult{}, err
	}
	size, err := ValidateDyadic(start, end)
	if err != nil {
		return CompressResult{}, err
	}
	clean, err := NormalizeText(summary)
	if err != nil {
		return CompressResult{}, fmt.Errorf("episodic: invalid summary: %w", err)
	}
	release, err := acquireLock(vaultRoot)
	if err != nil {
		return CompressResult{}, err
	}
	defer release()

	st, err := LoadState(vaultRoot, s)
	if err != nil {
		return CompressResult{}, err
	}
	if end > st.Total {
		return CompressResult{}, fmt.Errorf("episodic: interval [%d,%d) exceeds total episodes %d", start, end, st.Total)
	}
	if expectedActive >= 0 && st.ActiveCount(start, end) != expectedActive {
		return CompressResult{}, errStalePendingBlock
	}
	node := Node{Start: start, End: end, Summary: clean, UpdatedAt: nowUTC(), Mode: ModeForSize(size)}
	rec := rawRecord{Type: RecordSummary, Start: intPtr(start), End: intPtr(end), Summary: clean, UpdatedAt: node.UpdatedAt}
	if err := appendRecords(vaultRoot, s, []rawRecord{rec}); err != nil {
		return CompressResult{}, err
	}
	// Reflect the write in memory for NextPending computation.
	replaced := false
	for i := range st.Summaries {
		if st.Summaries[i].Start == start && st.Summaries[i].End == end {
			st.Summaries[i] = node
			replaced = true
		}
	}
	if !replaced {
		st.Summaries = append(st.Summaries, node)
	}
	st.rebuildMaps()
	return CompressResult{Node: node, NextPending: NextReadyPending(st)}, nil
}

var errStalePendingBlock = errors.New("episodic: pending block invalidated by concurrent forget")

// populateSpan fills Text/Summary/Date/Pending/Mode/Forgotten for one span
// from state.
func populateSpan(st *State, span Span) Span {
	size := span.Size()
	span.Mode = ModeForSize(size)
	if size == 1 {
		ep, ok := st.EpisodeAt(span.Start)
		if !ok {
			span.Text = fmt.Sprintf("[missing episode #%d]", span.Start)
			return span
		}
		span.Date = ep.Date
		if ep.Forgotten {
			span.Forgotten = true
			span.Text = fmt.Sprintf("[episode #%d forgotten]", ep.Idx)
			return span
		}
		span.Text = ep.Text
		return span
	}
	if node, ok := st.SummaryFor(span.Start, span.End); ok {
		span.Summary = node.Summary
		span.Text = node.Summary
		span.Date = earliestActiveDate(st, span.Start, span.End)
		return span
	}
	active := st.ActiveCount(span.Start, span.End)
	span.Date = earliestActiveDate(st, span.Start, span.End)
	if active == 0 {
		span.Text = fmt.Sprintf("[%d-%d: no active episodes]", span.Start, span.End)
		return span
	}
	span.Pending = true
	span.Text = fmt.Sprintf("[pending summary: %d episodes, %d-%d)", active, span.Start, span.End)
	return span
}

func earliestActiveDate(st *State, start, end int) string {
	for _, ep := range st.ActiveEpisodes(start, end) {
		if ep.Date != "" {
			return ep.Date
		}
	}
	return ""
}

// Zoom returns the leaf for a size-1 interval, or the two populated children
// for larger dyadic intervals.
func Zoom(vaultRoot, scope string, start, end int) ([]Span, error) {
	s, err := NormalizeScope(scope)
	if err != nil {
		return nil, err
	}
	size, err := ValidateDyadic(start, end)
	if err != nil {
		return nil, err
	}
	st, err := LoadState(vaultRoot, s)
	if err != nil {
		return nil, err
	}
	if end > st.Total {
		return nil, fmt.Errorf("episodic: interval [%d,%d) exceeds total episodes %d", start, end, st.Total)
	}
	if size == 1 {
		return []Span{populateSpan(st, Span{Start: start, End: end})}, nil
	}
	mid := start + size/2
	return []Span{
		populateSpan(st, Span{Start: start, End: mid}),
		populateSpan(st, Span{Start: mid, End: end}),
	}, nil
}

// ancestors returns dyadic ancestors of [start, end) (strictly larger blocks
// containing it), smallest first.
func ancestors(start, end, total int) []Span {
	size := (end - start) * 2
	var out []Span
	for {
		aStart := (start / size) * size
		aEnd := aStart + size
		if aStart >= total && total > 0 {
			break
		}
		out = append(out, Span{Start: aStart, End: aEnd})
		if size > total && aEnd > total {
			// Larger ancestors only move further past Total; the next size
			// up still contains start but can hold no stored summary.
			if size > 2*total {
				break
			}
		}
		if total == 0 || size > 2*total {
			break
		}
		size *= 2
	}
	return out
}

// ForgetResult reports the summary nodes invalidated by a Forget.
type ForgetResult struct {
	Scope       string        `json:"scope"`
	Start       int           `json:"start"`
	End         int           `json:"end"`
	Invalidated []Node        `json:"invalidated"`
	NextPending *PendingBlock `json:"next_pending,omitempty"`
}

// Forget erases content. A leaf forgets its episode and invalidates every
// ancestor summary covering it. A larger block invalidates its own summary
// plus merge ancestors (size > RawMax) containing it — raw ancestors are
// summarized directly from episodes, so they stay valid.
func Forget(vaultRoot, scope string, start, end int) (ForgetResult, error) {
	s, err := NormalizeScope(scope)
	if err != nil {
		return ForgetResult{}, err
	}
	size, err := ValidateDyadic(start, end)
	if err != nil {
		return ForgetResult{}, err
	}
	release, err := acquireLock(vaultRoot)
	if err != nil {
		return ForgetResult{}, err
	}
	defer release()

	st, err := LoadState(vaultRoot, s)
	if err != nil {
		return ForgetResult{}, err
	}
	if end > st.Total {
		return ForgetResult{}, fmt.Errorf("episodic: interval [%d,%d) exceeds total episodes %d", start, end, st.Total)
	}

	var invalidated []Node
	invalidate := func(aStart, aEnd int) {
		if node, ok := st.SummaryFor(aStart, aEnd); ok {
			invalidated = append(invalidated, node)
		}
	}

	var recs []rawRecord
	if size == 1 {
		recs = append(recs, rawRecord{Type: RecordForgetEpisode, Idx: intPtr(start), UpdatedAt: nowUTC()})
		for _, anc := range ancestors(start, end, st.Total) {
			invalidate(anc.Start, anc.End)
		}
	} else {
		recs = append(recs, rawRecord{Type: RecordForgetSummary, Start: intPtr(start), End: intPtr(end), UpdatedAt: nowUTC()})
		invalidate(start, end)
		for _, anc := range ancestors(start, end, st.Total) {
			if anc.Size() > RawMax {
				invalidate(anc.Start, anc.End)
			}
		}
	}
	// One forget_summary record per invalidated node (deduplicated).
	seen := map[[2]int]bool{}
	for _, n := range invalidated {
		k := nodeKey(n.Start, n.End)
		if seen[k] {
			continue
		}
		seen[k] = true
		if size == 1 || (n.Start != start || n.End != end) {
			recs = append(recs, rawRecord{Type: RecordForgetSummary, Start: intPtr(n.Start), End: intPtr(n.End), UpdatedAt: nowUTC()})
		}
	}
	if err := appendRecords(vaultRoot, s, recs); err != nil {
		return ForgetResult{}, err
	}
	if invalidated == nil {
		invalidated = []Node{}
	}
	// Reload for an accurate NextPending.
	st2, err := LoadState(vaultRoot, s)
	if err != nil {
		return ForgetResult{}, err
	}
	return ForgetResult{
		Scope:       s,
		Start:       start,
		End:         end,
		Invalidated: invalidated,
		NextPending: NextReadyPending(st2),
	}, nil
}
