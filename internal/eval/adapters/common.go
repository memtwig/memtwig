// Package adapters streams external long-term-memory benchmarks (LongMemEval, LoCoMo)
// into temporary Memtwig vaults and measures retrieval through the real index/search
// stack. Only retrieval metrics are reported here: no LLM judge, so numbers stay
// deterministic and comparable to published R@K figures.
package adapters

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"sort"
	"strings"

	"github.com/memtwig/memtwig/internal/eval"
)

// Split names accepted by --split.
const (
	SplitDev     = "dev"
	SplitHeldout = "heldout"
	SplitAll     = "all"
)

// DevFraction of items (questions for LongMemEval, conversations for LoCoMo) land in the
// dev split: 50 of LongMemEval's 500 questions. Tune only on dev, report heldout.
const DevFraction = 0.10

// splitSalt pins the deterministic partition; changing it invalidates every baseline.
const splitSalt = "memtwig-eval-split-v1"

// ValidateSplit normalises and checks a --split value.
func ValidateSplit(s string) (string, error) {
	switch s {
	case "":
		return SplitHeldout, nil
	case SplitDev, SplitHeldout, SplitAll:
		return s, nil
	}
	return "", fmt.Errorf("unknown --split %q (want dev|heldout|all)", s)
}

func splitRank(id string) string {
	sum := sha256.Sum256([]byte(splitSalt + "\x00" + id))
	return hex.EncodeToString(sum[:])
}

// DevSet returns the ids assigned to the dev split: the round(n*DevFraction) ids with the
// lowest salted SHA-256, so the partition is independent of file order and stable.
func DevSet(ids []string) map[string]bool {
	n := int(math.Round(float64(len(ids)) * DevFraction))
	if n == 0 && len(ids) > 1 {
		n = 1
	}
	ranked := append([]string(nil), ids...)
	sort.Slice(ranked, func(i, j int) bool { return splitRank(ranked[i]) < splitRank(ranked[j]) })
	dev := make(map[string]bool, n)
	for _, id := range ranked[:n] {
		dev[id] = true
	}
	return dev
}

// inSplit reports whether id belongs to split given the dev set.
func inSplit(split, id string, dev map[string]bool) bool {
	switch split {
	case SplitDev:
		return dev[id]
	case SplitHeldout:
		return !dev[id]
	}
	return true
}

// streamArray decodes a top-level JSON array element by element, so multi-hundred-MB
// datasets never sit fully in memory.
func streamArray(path string, fn func(dec *json.Decoder) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	tok, err := dec.Token()
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if d, ok := tok.(json.Delim); !ok || d != '[' {
		return fmt.Errorf("%s: expected a JSON array", path)
	}
	for dec.More() {
		if err := fn(dec); err != nil {
			return err
		}
	}
	if _, err := dec.Token(); err != nil && err != io.EOF {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// streamIDs collects one id per array element with a minimal struct decode.
func streamIDs(path string, idOf func(raw json.RawMessage) (string, error)) ([]string, error) {
	var ids []string
	err := streamArray(path, func(dec *json.Decoder) error {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return err
		}
		id, err := idOf(raw)
		if err != nil {
			return err
		}
		ids = append(ids, id)
		return nil
	})
	return ids, err
}

// slug makes a safe note filename component.
func slug(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-' || r == '_' || r == ':' || r == '.' || r == ' ' || r == '/':
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "x"
	}
	return out
}

// accumulator aggregates retrieval metrics overall and per category.
type accumulator struct {
	all       eval.RetrievalAccumulator
	cats      map[string]*eval.RetrievalAccumulator
	latencies []float64
	tokens    []float64
	skipped   map[string]int
}

func newAccumulator() *accumulator {
	return &accumulator{cats: map[string]*eval.RetrievalAccumulator{}, skipped: map[string]int{}}
}

func (a *accumulator) add(cat string, r eval.Retrieval, gold []string) {
	a.all.Add(r.Paths, gold)
	c := a.cats[cat]
	if c == nil {
		c = &eval.RetrievalAccumulator{}
		a.cats[cat] = c
	}
	c.Add(r.Paths, gold)
	a.latencies = append(a.latencies, float64(r.Latency.Microseconds())/1000)
	a.tokens = append(a.tokens, float64(eval.ApproxTokens(r.Injected)))
}

func (a *accumulator) into(res *eval.SuiteResult) {
	a.all.Into(res.Metrics)
	res.Metrics[eval.MetricQueries] = float64(a.all.N())
	res.Metrics[eval.MetricAvgInjectedTokens] = math.Round(eval.Mean(a.tokens)*100) / 100
	res.Metrics[eval.MetricLatencyP50] = math.Round(eval.Percentile(a.latencies, 50)*100) / 100
	res.Metrics[eval.MetricLatencyP95] = math.Round(eval.Percentile(a.latencies, 95)*100) / 100
	for cat, c := range a.cats {
		m := map[string]float64{eval.MetricQueries: float64(c.N())}
		c.Into(m)
		res.Categories[cat] = m
	}
	for cat, n := range a.skipped {
		res.Warnings = append(res.Warnings, fmt.Sprintf("%d %s question(s) excluded from retrieval metrics", n, cat))
	}
	sort.Strings(res.Warnings)
}
