package adapters

import (
	"context"
	"fmt"
	"testing"

	"github.com/memtwig/memtwig/internal/eval"
)

func TestDevSetDeterministic500(t *testing.T) {
	ids := make([]string, 500)
	for i := range ids {
		ids[i] = fmt.Sprintf("q%04d", i)
	}
	dev := DevSet(ids)
	if len(dev) != 50 {
		t.Fatalf("dev size = %d, want 50 (50 dev / 450 heldout)", len(dev))
	}
	// Order-independent: reversing the input yields the same partition.
	rev := make([]string, len(ids))
	for i := range ids {
		rev[len(ids)-1-i] = ids[i]
	}
	dev2 := DevSet(rev)
	for id := range dev {
		if !dev2[id] {
			t.Fatalf("partition depends on input order (%s)", id)
		}
	}
	held := 0
	for _, id := range ids {
		if inSplit(SplitHeldout, id, dev) {
			held++
		}
		if inSplit(SplitDev, id, dev) == inSplit(SplitHeldout, id, dev) {
			t.Fatalf("%s must be in exactly one of dev/heldout", id)
		}
	}
	if held != 450 {
		t.Fatalf("heldout = %d, want 450", held)
	}
	if _, err := ValidateSplit("test"); err == nil {
		t.Fatal("ValidateSplit accepted an unknown split")
	}
}

func TestLongMemEvalAdapterEndToEnd(t *testing.T) {
	ctx := context.Background()
	all, err := RunLongMemEval(ctx, "testdata/longmemeval_tiny.json", SplitAll, eval.Options{Mode: eval.ModeBM25})
	if err != nil {
		t.Fatal(err)
	}
	// 10 questions, one _abs excluded from recall.
	if got := all.Metrics[eval.MetricQueries]; got != 9 {
		t.Fatalf("queries = %v, want 9", got)
	}
	if all.Metrics[eval.MetricRecall5] < 0.8 {
		t.Fatalf("R@5 = %v on a trivially separable fixture; adapter likely broken", all.Metrics[eval.MetricRecall5])
	}
	for _, k := range []string{eval.MetricRecall10, eval.MetricNDCG5, eval.MetricAvgInjectedTokens, eval.MetricLatencyP50, eval.MetricLatencyP95} {
		if _, ok := all.Metrics[k]; !ok {
			t.Fatalf("missing metric %s", k)
		}
	}
	if all.Metrics[eval.MetricAvgInjectedTokens] <= 0 {
		t.Fatal("injected tokens not measured")
	}
	dev, err := RunLongMemEval(ctx, "testdata/longmemeval_tiny.json", SplitDev, eval.Options{})
	if err != nil {
		t.Fatal(err)
	}
	held, err := RunLongMemEval(ctx, "testdata/longmemeval_tiny.json", SplitHeldout, eval.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if dev.Metrics["dev_questions"] != 1 {
		t.Fatalf("dev_questions = %v, want 1 of 10", dev.Metrics["dev_questions"])
	}
	if dev.Metrics[eval.MetricQueries]+held.Metrics[eval.MetricQueries] != all.Metrics[eval.MetricQueries] {
		t.Fatalf("dev (%v) + heldout (%v) != all (%v)", dev.Metrics[eval.MetricQueries], held.Metrics[eval.MetricQueries], all.Metrics[eval.MetricQueries])
	}
}

func TestLoCoMoAdapterEndToEnd(t *testing.T) {
	ctx := context.Background()
	all, err := RunLoCoMo(ctx, "testdata/locomo_tiny.json", SplitAll, eval.Options{Mode: eval.ModeBM25})
	if err != nil {
		t.Fatal(err)
	}
	// 10 QAs, one adversarial without evidence excluded.
	if got := all.Metrics[eval.MetricQueries]; got != 9 {
		t.Fatalf("queries = %v, want 9", got)
	}
	if all.Metrics[eval.MetricRecall10] < 0.8 {
		t.Fatalf("R@10 = %v; adapter likely broken", all.Metrics[eval.MetricRecall10])
	}
	if _, ok := all.Categories["multi_hop"]; !ok {
		t.Fatalf("missing per-category metrics: %v", all.Categories)
	}
	dev, err := RunLoCoMo(ctx, "testdata/locomo_tiny.json", SplitDev, eval.Options{})
	if err != nil {
		t.Fatal(err)
	}
	held, err := RunLoCoMo(ctx, "testdata/locomo_tiny.json", SplitHeldout, eval.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if dev.Metrics["conversations"] != 1 || held.Metrics["conversations"] != 2 {
		t.Fatalf("conversation split dev=%v heldout=%v, want 1/2", dev.Metrics["conversations"], held.Metrics["conversations"])
	}
	if _, err := RunLoCoMo(ctx, "", SplitAll, eval.Options{}); err == nil {
		t.Fatal("expected an error without --data")
	}
}

func TestLocomoGoldParsing(t *testing.T) {
	got := locomoGold([]string{"D1:3", "D1:5; D12:2", "bogus"})
	want := []string{"sessions/session-01.md", "sessions/session-12.md"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("locomoGold = %v, want %v", got, want)
	}
}
