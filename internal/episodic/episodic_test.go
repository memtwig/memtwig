package episodic_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/episodic"
)

func addN(t *testing.T, root, scope string, n int) episodic.AddResult {
	t.Helper()
	var last episodic.AddResult
	for i := 0; i < n; i++ {
		date := fmt.Sprintf("2026-01-%02d", i%28+1)
		res, err := episodic.Add(root, scope, date, fmt.Sprintf("episode %d about topic%d", i, i))
		if err != nil {
			t.Fatalf("Add %d: %v", i, err)
		}
		last = res
	}
	return last
}

func mustState(t *testing.T, root, scope string) *episodic.State {
	t.Helper()
	st, err := episodic.LoadState(root, scope)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func assertCoverInvariant(t *testing.T, T, budget int) []episodic.Span {
	t.Helper()
	spans := episodic.Cover(T, budget)
	if T <= 0 || budget <= 0 {
		if len(spans) != 0 {
			t.Fatalf("Cover(%d,%d) = %v, want empty", T, budget, spans)
		}
		return spans
	}
	pos := 0
	for _, s := range spans {
		if s.Start != pos {
			t.Fatalf("Cover(%d,%d): gap/overlap at %v, pos=%d", T, budget, s, pos)
		}
		if !episodic.IsDyadic(s.Start, s.End) {
			t.Fatalf("Cover(%d,%d): non-dyadic span %v", T, budget, s)
		}
		pos = s.End
	}
	if pos != T {
		t.Fatalf("Cover(%d,%d) ends at %d, want %d: %v", T, budget, pos, T, spans)
	}
	return spans
}

func TestCoverBasic(t *testing.T) {
	assertCoverInvariant(t, 0, 20)
	assertCoverInvariant(t, 10, 0)
	assertCoverInvariant(t, -3, 5)

	// T <= budget: one leaf per episode.
	spans := assertCoverInvariant(t, 5, 20)
	if len(spans) != 5 {
		t.Fatalf("Cover(5,20) len=%d, want 5", len(spans))
	}
	for i, s := range spans {
		if s.Start != i || s.End != i+1 {
			t.Fatalf("span %d = [%d,%d)", i, s.Start, s.End)
		}
	}
}

func TestCoverLogDecayAndBudgetSpending(t *testing.T) {
	for _, tc := range [][2]int{{32, 20}, {100, 20}, {1000, 20}, {100, 10}, {31, 5}, {64, 3}, {999, 20}, {17, 4}, {1, 1}, {2, 1}} {
		spans := assertCoverInvariant(t, tc[0], tc[1])
		if len(spans) > tc[1] {
			t.Fatalf("Cover(%d,%d) len=%d exceeds budget: %v", tc[0], tc[1], len(spans), spans)
		}
	}

	spans := episodic.Cover(1000, 20)
	if len(spans) != 20 {
		t.Fatalf("Cover(1000,20) len=%d, want 20 (residual budget spent): %v", len(spans), spans)
	}
	first, last := spans[0].Size(), spans[len(spans)-1].Size()
	if first <= last {
		t.Fatalf("log decay: first span size %d should exceed last %d: %v", first, last, spans)
	}
	if first < 64 {
		t.Fatalf("log decay: oldest span should be large, got sizes %v", spans)
	}
	if last != 1 {
		t.Fatalf("residual budget should split rightmost spans down to leaves, last size=%d: %v", last, spans)
	}
	// Sizes broadly decay left -> right (monotone non-increasing here).
	for i := 1; i < len(spans); i++ {
		if spans[i].Size() > spans[i-1].Size() {
			t.Fatalf("sizes should not grow toward recent end: %v", spans)
		}
	}

	// T=31, budget 5 tiles exactly as the dyadic decomposition.
	got := episodic.Cover(31, 5)
	want := [][2]int{{0, 16}, {16, 24}, {24, 28}, {28, 30}, {30, 31}}
	if len(got) != len(want) {
		t.Fatalf("Cover(31,5)=%v want %v", got, want)
	}
	for i := range want {
		if got[i].Start != want[i][0] || got[i].End != want[i][1] {
			t.Fatalf("Cover(31,5) span %d = [%d,%d) want [%d,%d)", i, got[i].Start, got[i].End, want[i][0], want[i][1])
		}
	}
}

func TestAddNormalizationAndValidation(t *testing.T) {
	root := t.TempDir()

	res, err := episodic.Add(root, "", "2026-01-05", "  hello\r\n\tworld   again\n")
	if err != nil {
		t.Fatal(err)
	}
	if res.Episode.Text != "hello world again" || res.Episode.Idx != 0 || res.Total != 1 {
		t.Fatalf("unexpected add result: %+v", res.Episode)
	}
	if res.Episode.Date != "2026-01-05" || res.Episode.CreatedAt == "" {
		t.Fatalf("date/created_at not recorded: %+v", res.Episode)
	}
	if res.Pending != nil {
		t.Fatalf("single episode should close no block, got %+v", res.Pending)
	}

	if _, err := episodic.Add(root, "", "", "   \n\t "); err == nil {
		t.Fatal("empty text accepted")
	}
	if _, err := episodic.Add(root, "", "", strings.Repeat("a", 281)); err == nil {
		t.Fatal("281-byte text accepted")
	}
	// Byte (not rune) limit: 'é' is 2 bytes UTF-8.
	if _, err := episodic.Add(root, "", "", strings.Repeat("é", 141)); err == nil {
		t.Fatal("282-byte UTF-8 text accepted")
	}
	if _, err := episodic.Add(root, "", "", strings.Repeat("é", 140)); err != nil {
		t.Fatalf("280-byte UTF-8 text rejected: %v", err)
	}
	if _, err := episodic.Add(root, "", "2026-13-01", "bad month"); err == nil {
		t.Fatal("invalid date accepted")
	}
	if _, err := episodic.Add(root, "", "01/01/2026", "bad format"); err == nil {
		t.Fatal("non-YYYY-MM-DD date accepted")
	}
	// Empty date defaults to today (UTC).
	res, err = episodic.Add(root, "", "", "dated today")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Episode.Date) != 10 {
		t.Fatalf("default date = %q", res.Episode.Date)
	}
}

func TestScopeValidationPathTraversal(t *testing.T) {
	root := t.TempDir()
	for _, bad := range []string{"../evil", "..", "a/b", `a\b`, "-leading", ".hidden", "with space", strings.Repeat("a", 65)} {
		if _, err := episodic.Add(root, bad, "", "text"); err == nil {
			t.Fatalf("scope %q accepted", bad)
		}
		if _, err := episodic.EpisodesPath(root, bad); err == nil {
			t.Fatalf("EpisodesPath(%q) accepted", bad)
		}
	}
	for _, good := range []string{"default", "work", "a1", "ok-scope_2", strings.Repeat("a", 64)} {
		if _, err := episodic.EpisodesPath(root, good); err != nil {
			t.Fatalf("scope %q rejected: %v", good, err)
		}
	}
	// Nothing escaped the vault.
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "evil.jsonl")); !os.IsNotExist(err) {
		t.Fatal("traversal created a file outside the vault")
	}
}

func TestAddClosesPowersOfTwo(t *testing.T) {
	root := t.TempDir()
	wantPending := map[int][2]int{
		2:  {0, 2},
		4:  {0, 4},
		8:  {0, 8},
		16: {0, 16},
		32: {0, 32},
	}
	for i := 1; i <= 32; i++ {
		res, err := episodic.Add(root, "", "2026-01-01", fmt.Sprintf("ep %d", i))
		if err != nil {
			t.Fatal(err)
		}
		if res.Total != i || res.Episode.Idx != i-1 {
			t.Fatalf("add #%d: total=%d idx=%d", i, res.Total, res.Episode.Idx)
		}
		if want, ok := wantPending[i]; ok {
			if res.Pending == nil || res.Pending.Start != want[0] || res.Pending.End != want[1] {
				t.Fatalf("at total=%d Pending=%+v want [%d,%d)", i, res.Pending, want[0], want[1])
			}
			if res.Pending.Mode != episodic.ModeForSize(want[1]) {
				t.Fatalf("at total=%d mode=%q", i, res.Pending.Mode)
			}
		}
	}
	// The [0,32) block is a merge block and is not ready until its children
	// carry summaries; [0,16) is raw.
	st := mustState(t, root, "")
	pending := episodic.PendingNodes(st)
	var merge32 *episodic.PendingBlock
	for i := range pending {
		if pending[i].Start == 0 && pending[i].End == 32 {
			merge32 = &pending[i]
		}
	}
	if merge32 == nil || merge32.Mode != "merge" || merge32.Ready {
		t.Fatalf("[0,32) pending = %+v, want merge/not-ready", merge32)
	}
	if n := episodic.NextReadyPending(st); n == nil || n.Start != 0 || n.End != 2 || n.Mode != "raw" {
		t.Fatalf("NextReadyPending = %+v, want raw [0,2)", n)
	}
}

func TestPendingBottomUpAndRawVsMerge(t *testing.T) {
	root := t.TempDir()
	addN(t, root, "", 32)
	st := mustState(t, root, "")
	pending := episodic.PendingNodes(st)
	// sizes 2,4,8,16,32 -> 16+8+4+2+1 = 31 blocks.
	if len(pending) != 31 {
		t.Fatalf("pending count=%d want 31: %v", len(pending), pending)
	}
	for i := 1; i < len(pending); i++ {
		a, b := pending[i-1], pending[i]
		if a.Size() > b.Size() || (a.Size() == b.Size() && a.Start > b.Start) {
			t.Fatalf("pending not bottom-up at %d: %v then %v", i, a, b)
		}
	}
	for _, b := range pending {
		wantMode := "raw"
		if b.Size() > episodic.RawMax {
			wantMode = "merge"
		}
		if b.Mode != wantMode {
			t.Fatalf("block [%d,%d) mode=%q want %q", b.Start, b.End, b.Mode, wantMode)
		}
		if b.Size() <= episodic.RawMax && (!b.Ready || len(b.Inputs) != b.Size()) {
			t.Fatalf("raw block [%d,%d) ready=%v inputs=%d", b.Start, b.End, b.Ready, len(b.Inputs))
		}
	}
}

func TestCompressCascade(t *testing.T) {
	root := t.TempDir()
	addN(t, root, "", 4)

	cr, err := episodic.Compress(root, "", 0, 2, "first pair summary")
	if err != nil {
		t.Fatal(err)
	}
	if cr.Node.Start != 0 || cr.Node.End != 2 || cr.Node.Summary != "first pair summary" || cr.Node.Mode != "raw" {
		t.Fatalf("node=%+v", cr.Node)
	}
	if cr.NextPending == nil || cr.NextPending.Start != 2 || cr.NextPending.End != 4 {
		t.Fatalf("next pending after [0,2) = %+v want [2,4)", cr.NextPending)
	}
	cr, err = episodic.Compress(root, "", 2, 4, "second pair summary")
	if err != nil {
		t.Fatal(err)
	}
	if cr.NextPending == nil || cr.NextPending.Start != 0 || cr.NextPending.End != 4 {
		t.Fatalf("next pending after pairs = %+v want [0,4)", cr.NextPending)
	}
	cr, err = episodic.Compress(root, "", 0, 4, "all four summary")
	if err != nil {
		t.Fatal(err)
	}
	if cr.NextPending != nil {
		t.Fatalf("next pending after full cascade = %+v want nil", cr.NextPending)
	}
	st := mustState(t, root, "")
	if len(st.Summaries) != 3 {
		t.Fatalf("summaries=%v want 3 nodes", st.Summaries)
	}
	for _, nd := range [][2]int{{0, 2}, {2, 4}, {0, 4}} {
		if _, ok := st.SummaryFor(nd[0], nd[1]); !ok {
			t.Fatalf("missing summary [%d,%d)", nd[0], nd[1])
		}
	}
}

func TestCompressValidation(t *testing.T) {
	root := t.TempDir()
	addN(t, root, "", 4)
	cases := []struct {
		start, end int
		summary    string
		why        string
	}{
		{0, 3, "ok", "size not power of two"},
		{1, 3, "ok", "unaligned"},
		{0, 0, "ok", "empty"},
		{2, 1, "ok", "reversed"},
		{-2, 0, "ok", "negative"},
		{0, 8, "ok", "beyond total"},
		{0, 2, "", "empty summary"},
		{0, 2, strings.Repeat("x", 281), "oversize summary"},
	}
	for _, tc := range cases {
		if _, err := episodic.Compress(root, "", tc.start, tc.end, tc.summary); err == nil {
			t.Fatalf("compress [%d,%d) accepted (%s)", tc.start, tc.end, tc.why)
		}
	}
	// Summary normalization: newlines collapse to one line.
	cr, err := episodic.Compress(root, "", 0, 2, "line one\nline\ttwo")
	if err != nil {
		t.Fatal(err)
	}
	if cr.Node.Summary != "line one line two" {
		t.Fatalf("normalized summary=%q", cr.Node.Summary)
	}
}

func TestZoom(t *testing.T) {
	root := t.TempDir()
	addN(t, root, "", 4)
	if _, err := episodic.Compress(root, "", 0, 2, "first pair summary"); err != nil {
		t.Fatal(err)
	}

	// Leaf zoom.
	leaf, err := episodic.Zoom(root, "", 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(leaf) != 1 || leaf[0].Text != "episode 1 about topic1" || leaf[0].Date == "" || leaf[0].Pending {
		t.Fatalf("leaf zoom=%+v", leaf)
	}

	// Block zoom: summarized left child, pending right child.
	kids, err := episodic.Zoom(root, "", 0, 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(kids) != 2 {
		t.Fatalf("zoom children=%v", kids)
	}
	if kids[0].Start != 0 || kids[0].End != 2 || kids[0].Summary != "first pair summary" || kids[0].Text != "first pair summary" || kids[0].Pending {
		t.Fatalf("left child=%+v", kids[0])
	}
	if kids[1].Start != 2 || kids[1].End != 4 || !kids[1].Pending || !strings.Contains(kids[1].Text, "pending summary") {
		t.Fatalf("right child=%+v", kids[1])
	}

	if _, err := episodic.Zoom(root, "", 0, 3); err == nil {
		t.Fatal("non-dyadic zoom accepted")
	}
	if _, err := episodic.Zoom(root, "", 0, 8); err == nil {
		t.Fatal("zoom beyond total accepted")
	}
}

func TestForgetLeafInvalidatesAncestors(t *testing.T) {
	root := t.TempDir()
	addN(t, root, "", 8)
	for _, nd := range [][2]int{{0, 2}, {0, 4}, {0, 8}} {
		if _, err := episodic.Compress(root, "", nd[0], nd[1], fmt.Sprintf("summary %d-%d", nd[0], nd[1])); err != nil {
			t.Fatal(err)
		}
	}
	res, err := episodic.Forget(root, "", 3, 4)
	if err != nil {
		t.Fatal(err)
	}
	got := map[[2]int]bool{}
	for _, n := range res.Invalidated {
		got[[2]int{n.Start, n.End}] = true
	}
	if !got[[2]int{0, 4}] || !got[[2]int{0, 8}] || got[[2]int{0, 2}] {
		t.Fatalf("invalidated=%v want [0,4) and [0,8) only", res.Invalidated)
	}
	st := mustState(t, root, "")
	ep, _ := st.EpisodeAt(3)
	if !ep.Forgotten {
		t.Fatalf("episode 3 not forgotten: %+v", ep)
	}
	if _, ok := st.SummaryFor(0, 2); !ok {
		t.Fatal("[0,2) summary wrongly invalidated")
	}
	if _, ok := st.SummaryFor(0, 4); ok {
		t.Fatal("[0,4) summary survived leaf forget")
	}
	if _, ok := st.SummaryFor(0, 8); ok {
		t.Fatal("[0,8) summary survived leaf forget")
	}
	// Forgotten episode contributes no raw input any more.
	blk := episodic.NextReadyPending(st)
	if blk != nil && blk.Start <= 3 && 3 < blk.End {
		for _, in := range blk.Inputs {
			if strings.Contains(in, "episode 3 ") {
				t.Fatalf("forgotten text still a pending input: %v", blk.Inputs)
			}
		}
	}
}

func TestForgetBlockAndMergeAncestors(t *testing.T) {
	root := t.TempDir()
	addN(t, root, "", 32)
	for _, nd := range [][2]int{{0, 16}, {16, 32}, {0, 32}} {
		if _, err := episodic.Compress(root, "", nd[0], nd[1], fmt.Sprintf("summary %d-%d", nd[0], nd[1])); err != nil {
			t.Fatal(err)
		}
	}
	res, err := episodic.Forget(root, "", 0, 16)
	if err != nil {
		t.Fatal(err)
	}
	got := map[[2]int]bool{}
	for _, n := range res.Invalidated {
		got[[2]int{n.Start, n.End}] = true
	}
	if !got[[2]int{0, 16}] || !got[[2]int{0, 32}] || got[[2]int{16, 32}] {
		t.Fatalf("invalidated=%v want [0,16) and [0,32)", res.Invalidated)
	}
	st := mustState(t, root, "")
	if st.ActiveCount(0, 16) != 16 {
		t.Fatalf("block forget must not drop episodes, active=%d", st.ActiveCount(0, 16))
	}
	if _, ok := st.SummaryFor(16, 32); !ok {
		t.Fatal("[16,32) wrongly invalidated")
	}
}

func TestForgetRawAncestorStaysValid(t *testing.T) {
	root := t.TempDir()
	addN(t, root, "", 8)
	if _, err := episodic.Compress(root, "", 0, 2, "pair summary"); err != nil {
		t.Fatal(err)
	}
	if _, err := episodic.Compress(root, "", 0, 4, "four summary"); err != nil {
		t.Fatal(err)
	}
	if _, err := episodic.Forget(root, "", 0, 2); err != nil {
		t.Fatal(err)
	}
	st := mustState(t, root, "")
	if _, ok := st.SummaryFor(0, 2); ok {
		t.Fatal("forgotten [0,2) summary still valid")
	}
	if _, ok := st.SummaryFor(0, 4); !ok {
		t.Fatal("raw ancestor [0,4) should stay valid: it summarizes raw episodes directly")
	}
}

func TestMultiVaultMultiScopeIsolationAndReconstruction(t *testing.T) {
	v1, v2 := t.TempDir(), t.TempDir()
	addN(t, v1, "default", 2)
	addN(t, v1, "work", 3)
	addN(t, v2, "default", 5)

	if st := mustState(t, v1, "default"); st.Total != 2 {
		t.Fatalf("v1/default total=%d", st.Total)
	}
	if st := mustState(t, v1, "work"); st.Total != 3 || st.Episodes[0].Idx != 0 {
		t.Fatalf("v1/work total=%d", st.Total)
	}
	if st := mustState(t, v2, "default"); st.Total != 5 {
		t.Fatalf("v2/default total=%d", st.Total)
	}
	scopes, err := episodic.ListScopes(v1)
	if err != nil {
		t.Fatal(err)
	}
	if len(scopes) != 2 || scopes[0] != "default" || scopes[1] != "work" {
		t.Fatalf("scopes=%v", scopes)
	}
	if scopes, _ := episodic.ListScopes(t.TempDir()); len(scopes) != 0 {
		t.Fatalf("empty vault scopes=%v", scopes)
	}

	// Reconstruction purely from the JSONL log: record types on disk.
	path, err := episodic.EpisodesPath(v1, "work")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 3 {
		t.Fatalf("jsonl lines=%d want 3: %s", len(lines), raw)
	}
	for _, ln := range lines {
		var rec map[string]any
		if err := json.Unmarshal([]byte(ln), &rec); err != nil {
			t.Fatalf("bad jsonl line %q: %v", ln, err)
		}
		if rec["type"] != "episode" {
			t.Fatalf("record type=%v want episode", rec["type"])
		}
		if _, ok := rec["idx"]; !ok {
			t.Fatalf("record missing idx: %s", ln)
		}
	}
	if _, err := episodic.Compress(v1, "work", 0, 2, "work pair"); err != nil {
		t.Fatal(err)
	}
	if _, err := episodic.Forget(v1, "work", 0, 2); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(path)
	if !strings.Contains(string(raw), `"forget_summary"`) {
		t.Fatalf("forget_summary record missing:\n%s", raw)
	}
	st := mustState(t, v1, "work")
	if _, ok := st.SummaryFor(0, 2); ok {
		t.Fatal("summary survived reconstruction after forget")
	}
}

func TestTimelinePendingSyntheticText(t *testing.T) {
	root := t.TempDir()
	addN(t, root, "", 16)

	res, err := episodic.Timeline(root, "", 4)
	if err != nil {
		t.Fatal(err)
	}
	if res.Total != 16 || len(res.Spans) != 4 {
		t.Fatalf("timeline=%+v", res)
	}
	for _, s := range res.Spans {
		if !s.Pending {
			t.Fatalf("span %+v should be pending (no summary yet)", s)
		}
		if !strings.Contains(s.Text, "pending summary") || !strings.Contains(s.Text, fmt.Sprintf("%d-%d", s.Start, s.End)) {
			t.Fatalf("synthetic text unclear: %+v", s)
		}
	}

	// After summarizing the first covered block, it leaves the pending state.
	first := res.Spans[0]
	if _, err := episodic.Compress(root, "", first.Start, first.End, "first block summary"); err != nil {
		t.Fatal(err)
	}
	res, _ = episodic.Timeline(root, "", 4)
	if res.Spans[0].Pending || res.Spans[0].Summary != "first block summary" {
		t.Fatalf("summarized span=%+v", res.Spans[0])
	}
	if !res.Spans[1].Pending {
		t.Fatalf("second span=%+v want pending", res.Spans[1])
	}

	// Leaf timeline shows raw texts with their stored dates.
	res, _ = episodic.Timeline(root, "", 20)
	if len(res.Spans) != 16 || res.Spans[0].Text != "episode 0 about topic0" || res.Spans[0].Date != "2026-01-01" {
		t.Fatalf("leaf timeline=%+v", res.Spans[:1])
	}
}

func TestRenderTimelineDeterministic(t *testing.T) {
	root := t.TempDir()
	addN(t, root, "", 8)
	if _, err := episodic.Compress(root, "", 0, 4, "earlier summary"); err != nil {
		t.Fatal(err)
	}
	res, err := episodic.Timeline(root, "", 3)
	if err != nil {
		t.Fatal(err)
	}
	a := episodic.RenderTimeline("personal", res)
	b := episodic.RenderTimeline("personal", res)
	if a != b {
		t.Fatalf("render not deterministic:\n%s\n---\n%s", a, b)
	}
	if !strings.Contains(a, "[personal]") || !strings.Contains(a, "episodes=8") {
		t.Fatalf("render header missing: %s", a)
	}
	if !strings.Contains(a, "earlier summary") {
		t.Fatalf("render missing summary: %s", a)
	}
}

func TestCompressPendingWithFuncCascade(t *testing.T) {
	root := t.TempDir()
	addN(t, root, "", 32)
	fn := func(ctx context.Context, blk episodic.PendingBlock) (string, error) {
		if blk.Size() > episodic.RawMax {
			if blk.Mode != "merge" || len(blk.Inputs) != 2 {
				return "", fmt.Errorf("merge block inputs=%v mode=%q", blk.Inputs, blk.Mode)
			}
		}
		return fmt.Sprintf("summary [%d,%d) of %d inputs", blk.Start, blk.End, len(blk.Inputs)), nil
	}
	// Partial run.
	res, err := episodic.CompressPending(context.Background(), root, "", fn, 3)
	if err != nil {
		t.Fatal(err)
	}
	if res.Compressed != 3 || len(res.Nodes) != 3 {
		t.Fatalf("partial compress=%+v", res)
	}
	// Full cascade: 31 dyadic blocks including merges.
	res, err = episodic.CompressPending(context.Background(), root, "", fn, 100)
	if err != nil {
		t.Fatal(err)
	}
	if res.Compressed != 28 {
		t.Fatalf("remaining compressed=%d want 28 (31 total - 3 done), res=%+v", res.Compressed, res)
	}
	if res.NextPending != nil {
		t.Fatalf("next pending=%+v want nil", res.NextPending)
	}
	st := mustState(t, root, "")
	if _, ok := st.SummaryFor(0, 32); !ok {
		t.Fatal("[0,32) merge summary missing after cascade")
	}
	if got := episodic.NextReadyPending(st); got != nil {
		t.Fatalf("ready pending remains: %+v", got)
	}
}

func TestCompressPendingWithLLMFakeServer(t *testing.T) {
	root := t.TempDir()
	addN(t, root, "", 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"summary\":\"llm pair summary\"}"}}]}`))
	}))
	defer srv.Close()

	cfg := config.LLMConfig{Provider: "openai", Endpoint: srv.URL, Model: "test-model", TimeoutMS: 5000}
	res, err := episodic.CompressPendingWithLLM(context.Background(), root, "", cfg, 4)
	if err != nil {
		t.Fatal(err)
	}
	if res.Compressed != 1 || len(res.Nodes) != 1 || res.Nodes[0].Summary != "llm pair summary" {
		t.Fatalf("llm compress=%+v", res)
	}

	// Disabled provider is a clear error.
	if _, err := episodic.CompressPendingWithLLM(context.Background(), root, "", config.LLMConfig{Provider: "none"}, 1); err == nil {
		t.Fatal("disabled LLM provider accepted")
	}
}
