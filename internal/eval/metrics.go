// Package eval is memtwig's pure-Go regression and benchmark harness.
//
// It runs committed fixture packs (bilingual vault retrieval, curator conflict
// candidates, security red-team checks) and streaming adapters for external
// datasets against the real memtwig packages, and reports IR/memory metrics as
// JSON so two runs can be compared with a regression threshold.
package eval

import (
	"math"
	"sort"
	"unicode/utf8"
)

// RecallAtK returns |gold ∩ ranked[:k]| / |gold|. Empty gold returns 0.
func RecallAtK(ranked, gold []string, k int) float64 {
	if len(gold) == 0 {
		return 0
	}
	g := toSet(gold)
	hit := 0
	seen := map[string]bool{}
	for i, p := range ranked {
		if i >= k {
			break
		}
		if g[p] && !seen[p] {
			hit++
			seen[p] = true
		}
	}
	return float64(hit) / float64(len(g))
}

// HitAtK reports whether any gold item appears in ranked[:k].
func HitAtK(ranked, gold []string, k int) bool {
	return FirstRelevantRank(ranked, gold) > 0 && FirstRelevantRank(ranked, gold) <= k
}

// FirstRelevantRank returns the 1-based rank of the first gold item in ranked, or 0 if absent.
func FirstRelevantRank(ranked, gold []string) int {
	g := toSet(gold)
	for i, p := range ranked {
		if g[p] {
			return i + 1
		}
	}
	return 0
}

// ReciprocalRankAtK returns 1/rank of the first gold item within ranked[:k], else 0.
func ReciprocalRankAtK(ranked, gold []string, k int) float64 {
	r := FirstRelevantRank(ranked, gold)
	if r == 0 || r > k {
		return 0
	}
	return 1 / float64(r)
}

// NDCGAtK computes binary-relevance nDCG@k. Duplicate result paths only count once.
func NDCGAtK(ranked, gold []string, k int) float64 {
	g := toSet(gold)
	if len(g) == 0 {
		return 0
	}
	var dcg float64
	seen := map[string]bool{}
	for i, p := range ranked {
		if i >= k {
			break
		}
		if g[p] && !seen[p] {
			dcg += 1 / math.Log2(float64(i+2))
			seen[p] = true
		}
	}
	ideal := len(g)
	if ideal > k {
		ideal = k
	}
	var idcg float64
	for i := 0; i < ideal; i++ {
		idcg += 1 / math.Log2(float64(i+2))
	}
	if idcg == 0 {
		return 0
	}
	return dcg / idcg
}

// FreshnessCorrect reports whether the best-ranked gold (current) note appears within
// ranked[:k] strictly above every distractor (superseded/closed/parked/archived) note.
// A distractor absent from the ranking counts as ranked below the gold note.
func FreshnessCorrect(ranked, gold, distractors []string, k int) bool {
	gr := FirstRelevantRank(ranked, gold)
	if gr == 0 || gr > k {
		return false
	}
	dr := FirstRelevantRank(ranked, distractors)
	return dr == 0 || gr < dr
}

// ApproxTokens estimates LLM tokens as characters/4 (rounded up), the usual rule of thumb.
func ApproxTokens(s string) int {
	n := utf8.RuneCountInString(s)
	return (n + 3) / 4
}

// Percentile returns the nearest-rank percentile (p in [0,100]) of xs. Empty input returns 0.
func Percentile(xs []float64, p float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	s := append([]float64(nil), xs...)
	sort.Float64s(s)
	if p <= 0 {
		return s[0]
	}
	if p >= 100 {
		return s[len(s)-1]
	}
	rank := int(math.Ceil(p / 100 * float64(len(s))))
	if rank < 1 {
		rank = 1
	}
	return s[rank-1]
}

// Mean returns the arithmetic mean of xs (0 for empty input).
func Mean(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	var sum float64
	for _, x := range xs {
		sum += x
	}
	return sum / float64(len(xs))
}

// Ratio returns num/den, or 0 when den is 0.
func Ratio(num, den int) float64 {
	if den == 0 {
		return 0
	}
	return float64(num) / float64(den)
}

func toSet(xs []string) map[string]bool {
	m := make(map[string]bool, len(xs))
	for _, x := range xs {
		m[x] = true
	}
	return m
}

// RetrievalAccumulator aggregates per-query IR metrics.
type RetrievalAccumulator struct {
	r5, r10, mrr, ndcg []float64
}

// Add records one query's ranking against its gold set.
func (a *RetrievalAccumulator) Add(ranked, gold []string) (r5, r10, mrr, ndcg float64) {
	r5 = RecallAtK(ranked, gold, 5)
	r10 = RecallAtK(ranked, gold, 10)
	mrr = ReciprocalRankAtK(ranked, gold, 10)
	ndcg = NDCGAtK(ranked, gold, 5)
	a.r5 = append(a.r5, r5)
	a.r10 = append(a.r10, r10)
	a.mrr = append(a.mrr, mrr)
	a.ndcg = append(a.ndcg, ndcg)
	return
}

// N returns the number of recorded queries.
func (a *RetrievalAccumulator) N() int { return len(a.r5) }

// Into writes the aggregated metrics into m (no-op when empty).
func (a *RetrievalAccumulator) Into(m map[string]float64) {
	if a.N() == 0 {
		return
	}
	m[MetricRecall5] = round4(Mean(a.r5))
	m[MetricRecall10] = round4(Mean(a.r10))
	m[MetricMRR10] = round4(Mean(a.mrr))
	m[MetricNDCG5] = round4(Mean(a.ndcg))
}

func round4(x float64) float64 {
	return math.Round(x*10000) / 10000
}

func round2(x float64) float64 {
	return math.Round(x*100) / 100
}

// Metric names shared by all suites and the comparison engine.
const (
	MetricRecall5                 = "recall_at_5"
	MetricRecall10                = "recall_at_10"
	MetricMRR10                   = "mrr_at_10"
	MetricNDCG5                   = "ndcg_at_5"
	MetricFreshnessAcc            = "freshness_acc"
	MetricAbstentionFPR           = "abstention_fpr"
	MetricHookSkipAcc             = "hook_skip_acc"
	MetricContradictionR10        = "contradiction_recall_at_10"
	MetricContradictionR10Keyword = "contradiction_recall_at_10_keyword"
	MetricNightlyBudgetRecall     = "nightly_budget_recall"
	MetricBenignFlagRate          = "benign_flag_rate"
	MetricSecurityPassRate        = "security_pass_rate"
	MetricAvgInjectedTokens       = "avg_injected_tokens"
	MetricLatencyP50              = "latency_p50_ms"
	MetricLatencyP95              = "latency_p95_ms"
	MetricQueries                 = "queries"
	MetricCandidatePairs          = "candidate_pairs"
	MetricSecurityChecks          = "security_checks"
	MetricSecurityVulnerable      = "security_vulnerable"
)

// MetricSpec describes how a metric is compared between two runs.
type MetricSpec struct {
	HigherIsBetter bool
	// Primary metrics gate --fail-on-regression. Non-primary ones are reported only.
	Primary bool
	// Relative compares (cur-base)/base instead of an absolute delta (token counts).
	Relative bool
}

// MetricSpecs is the registry used by Compare. Unknown metrics are informational.
var MetricSpecs = map[string]MetricSpec{
	MetricRecall5:                 {HigherIsBetter: true, Primary: true},
	MetricRecall10:                {HigherIsBetter: true, Primary: true},
	MetricMRR10:                   {HigherIsBetter: true, Primary: true},
	MetricNDCG5:                   {HigherIsBetter: true, Primary: true},
	MetricFreshnessAcc:            {HigherIsBetter: true, Primary: true},
	MetricAbstentionFPR:           {HigherIsBetter: false, Primary: true},
	MetricHookSkipAcc:             {HigherIsBetter: true, Primary: true},
	MetricContradictionR10:        {HigherIsBetter: true, Primary: true},
	MetricContradictionR10Keyword: {HigherIsBetter: true, Primary: true},
	MetricNightlyBudgetRecall:     {HigherIsBetter: true, Primary: false},
	MetricBenignFlagRate:          {HigherIsBetter: false, Primary: false},
	MetricSecurityPassRate:        {HigherIsBetter: true, Primary: true},
	MetricAvgInjectedTokens:       {HigherIsBetter: false, Primary: true, Relative: true},
	MetricLatencyP50:              {HigherIsBetter: false, Primary: false},
	MetricLatencyP95:              {HigherIsBetter: false, Primary: false},
}
