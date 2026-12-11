package episodic_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/memtwig/memtwig/internal/episodic"
)

// P1-8: corrupt/hostile JSONL must never panic or OOM LoadState. Negative and
// out-of-sequence idx are skipped; non-dyadic summaries are dropped.
func TestLoadStateDefensiveRecords(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".episodes")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	lines := []string{
		`{"type":"episode","idx":-1,"date":"2026-01-01","text":"negative idx must be skipped"}`,
		`{"type":"episode","idx":999999999,"date":"2026-01-01","text":"giant idx must be skipped"}`,
		`{"type":"episode","idx":0,"date":"2026-01-01","text":"first real episode","created_at":"2026-01-01T00:00:00Z"}`,
		`{"type":"episode","idx":1,"date":"2026-01-02","text":"second real episode","created_at":"2026-01-02T00:00:00Z"}`,
		`{"type":"episode","idx":50,"date":"2026-01-03","text":"gap idx must be skipped"}`,
		`{"type":"summary","start":0,"end":3,"summary":"non dyadic summary must drop","updated_at":"2026-01-03T00:00:00Z"}`,
		`{"type":"summary","start":2,"end":2,"summary":"empty interval must drop","updated_at":"2026-01-03T00:00:00Z"}`,
		`{"type":"summary","start":-4,"end":4,"summary":"negative start must drop","updated_at":"2026-01-03T00:00:00Z"}`,
		`{"type":"summary","start":0,"end":2,"summary":"valid dyadic pair","updated_at":"2026-01-03T00:00:00Z"}`,
		`{"type":"forget_episode","idx":-5}`,
		`{"type":"forget_episode","idx":99999}`,
	}
	if err := os.WriteFile(filepath.Join(dir, "default.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := episodic.LoadState(root, "default")
	if err != nil {
		t.Fatalf("LoadState: %v", err)
	}
	if st.Total != 2 || len(st.Episodes) != 2 {
		t.Fatalf("total=%d episodes=%d, want 2/2", st.Total, len(st.Episodes))
	}
	if st.Episodes[0].Text != "first real episode" || st.Episodes[1].Text != "second real episode" {
		t.Fatalf("episodes: %+v", st.Episodes)
	}
	if len(st.Summaries) != 1 || st.Summaries[0].Start != 0 || st.Summaries[0].End != 2 {
		t.Fatalf("summaries=%+v, want only valid [0,2)", st.Summaries)
	}
	for _, ep := range st.Episodes {
		if ep.Forgotten {
			t.Fatalf("bogus forget records must not forget real episodes: %+v", ep)
		}
	}
}

// P1-9: over-long LLM output is normalized and truncated UTF-8-safely on a
// word boundary instead of failing validation.
func TestTrimToMaxEpisodeBytesUTF8(t *testing.T) {
	long := strings.Repeat("café résumé naïve über word ", 40) + "\n\t extra   spaces here"
	out := episodic.TrimToMaxEpisodeBytes(long)
	if len(out) > episodic.MaxEpisodeBytes {
		t.Fatalf("len=%d > %d: %q", len(out), episodic.MaxEpisodeBytes, out)
	}
	if !utf8.ValidString(out) {
		t.Fatalf("truncated text is not valid UTF-8: %q", out)
	}
	if strings.ContainsAny(out, "\n\t") || strings.Contains(out, "  ") {
		t.Fatalf("whitespace not normalized: %q", out)
	}
	// Truncation lands on a word boundary.
	full := strings.Join(strings.Fields(long), " ")
	if !strings.HasPrefix(full, out) {
		t.Fatalf("truncated %q is not a prefix of normalized %q", out, full)
	}
	if len(out) < len(full) && len(out) > 0 && full[len(out)] != ' ' {
		t.Fatalf("cut mid-word at byte %d of %q", len(out), full)
	}
}

func TestCompressPendingTruncatesLongLLMSummary(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 2; i++ {
		if _, err := episodic.Add(root, "default", "2026-01-01", "episode about lingerie fitting session one two three four five six"); err != nil {
			t.Fatal(err)
		}
	}
	fn := func(ctx context.Context, blk episodic.PendingBlock) (string, error) {
		return strings.Repeat("a very long summary word with café accents ", 30), nil
	}
	res, err := episodic.CompressPending(context.Background(), root, "default", fn, 1)
	if err != nil {
		t.Fatalf("CompressPending with over-long LLM summary: %v", err)
	}
	if res.Compressed != 1 || len(res.Nodes) != 1 {
		t.Fatalf("compressed=%d nodes=%v", res.Compressed, res.Nodes)
	}
	sum := res.Nodes[0].Summary
	if len(sum) > episodic.MaxEpisodeBytes || !utf8.ValidString(sum) {
		t.Fatalf("node summary len=%d valid=%v %q", len(sum), utf8.ValidString(sum), sum)
	}
}

// P2-13: Timeline caps any budget at MaxBudget.
func TestTimelineMaxBudgetCap(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 300; i++ {
		if _, err := episodic.Add(root, "default", "2026-01-01", "cap probe episode text here"); err != nil {
			t.Fatal(err)
		}
	}
	res, err := episodic.Timeline(root, "default", 99999)
	if err != nil {
		t.Fatal(err)
	}
	if res.Budget != episodic.MaxBudget {
		t.Fatalf("budget=%d want MaxBudget=%d", res.Budget, episodic.MaxBudget)
	}
	if len(res.Spans) > episodic.MaxBudget {
		t.Fatalf("spans=%d exceeds cap", len(res.Spans))
	}
}

// P1-7: the flock lock file is created and left in place (never unlinked
// while held); sequential writes keep working.
func TestLockFilePersistsAfterRelease(t *testing.T) {
	root := t.TempDir()
	if _, err := episodic.Add(root, "default", "2026-01-01", "lock persistence probe episode"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, ".episodes", ".lock")); err != nil {
		t.Fatalf("lock file should persist after release: %v", err)
	}
	if _, err := episodic.Add(root, "default", "2026-01-01", "second lock persistence probe"); err != nil {
		t.Fatalf("second add after release: %v", err)
	}
}
