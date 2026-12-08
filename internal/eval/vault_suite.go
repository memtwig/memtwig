package eval

import (
	"context"
	"fmt"
	"time"
)

// SuiteVaultITEN is the bilingual synthetic second-brain retrieval pack.
const SuiteVaultITEN = "vault-it-en"

// maxReportedFailures caps the per-query failure list in reports.
const maxReportedFailures = 40

type catAcc struct {
	ret        RetrievalAccumulator
	fresh, fN  int
	absFP, aN  int
	skipOK, sN int
}

// RunVaultITEN runs the vault-it-en pack in the given mode.
func RunVaultITEN(ctx context.Context, opts Options) (*SuiteResult, error) {
	opts, err := opts.Normalize()
	if err != nil {
		return nil, err
	}
	qs, err := LoadVaultITENQueries()
	if err != nil {
		return nil, err
	}
	start := time.Now()
	h, err := NewHarness(ctx, opts, func(dir string) error { return MaterializeFS(Fixtures, vaultITENRoot, dir) })
	if err != nil {
		return nil, err
	}
	defer h.Close()
	res, err := evaluateQueries(ctx, h, qs)
	if err != nil {
		return nil, err
	}
	res.Suite = SuiteVaultITEN
	res.Mode = opts.Mode
	res.Embeddings = h.Cfg.Embeddings.Provider
	res.TopK = opts.TopK
	res.DurationMs = round2(float64(time.Since(start).Microseconds()) / 1000)
	if opts.Mode == ModeHybrid && h.Cfg.Embeddings.Provider == "none" {
		res.Warnings = append(res.Warnings, "hybrid mode with --embeddings none degrades to BM25")
	}
	if opts.Mode == ModeHook {
		res.Warnings = append(res.Warnings, fmt.Sprintf("hook mode only sees the %d injected notes, so R@10 is capped at R@%d", opts.TopK, opts.TopK))
	}
	return res, nil
}

// evaluateQueries runs labelled queries through a harness and aggregates all metrics.
func evaluateQueries(ctx context.Context, h *Harness, qs []GoldQuery) (*SuiteResult, error) {
	res := &SuiteResult{Metrics: map[string]float64{}, Categories: map[string]map[string]float64{}}
	var all catAcc
	perCat := map[string]*catAcc{}
	var latencies []float64
	var tokens []float64
	warned := map[string]bool{}

	for _, q := range qs {
		ca := perCat[q.Category]
		if ca == nil {
			ca = &catAcc{}
			perCat[q.Category] = ca
		}
		// The hook-turn category always goes through the production gate; other queries
		// measure raw retrieval quality (in hook mode every query is gated by hook.Run).
		gate := q.Category == CatHookCourtesy
		r, err := h.Retrieve(ctx, q.Query, gate)
		if err != nil {
			return nil, fmt.Errorf("query %s: %w", q.ID, err)
		}
		if r.Warning != "" && !warned[r.Warning] {
			warned[r.Warning] = true
			res.Warnings = append(res.Warnings, r.Warning)
		}
		latencies = append(latencies, float64(r.Latency.Microseconds())/1000)
		if !q.ExpectSkip {
			tokens = append(tokens, float64(ApproxTokens(r.Injected)))
		}

		if q.Category == CatHookCourtesy {
			ok := r.Skipped == q.ExpectSkip
			for _, a := range []*catAcc{ca, &all} {
				a.sN++
				if ok {
					a.skipOK++
				}
			}
			if !ok {
				reason := "injected on a courtesy turn"
				if !q.ExpectSkip {
					reason = "skipped a substantive turn"
				}
				addFailure(res, q, r.Paths, reason)
			}
		}
		if q.Category == CatAbstention {
			fp := !r.Skipped && len(r.Paths) > 0
			for _, a := range []*catAcc{ca, &all} {
				a.aN++
				if fp {
					a.absFP++
				}
			}
			continue
		}
		if q.ExpectSkip || len(q.Gold) == 0 {
			continue
		}
		r5, _, _, _ := ca.ret.Add(r.Paths, q.Gold)
		all.ret.Add(r.Paths, q.Gold)
		if r5 == 0 {
			addFailure(res, q, r.Paths, "no gold note in top 5")
		}
		if q.Category == CatTemporal {
			ok := FreshnessCorrect(r.Paths, q.Gold, q.Distractors, metricsDepth)
			for _, a := range []*catAcc{ca, &all} {
				a.fN++
				if ok {
					a.fresh++
				}
			}
			if !ok && r5 > 0 {
				addFailure(res, q, r.Paths, "superseded/archived distractor ranked above the current note")
			}
		}
	}

	all.into(res.Metrics)
	res.Metrics[MetricQueries] = float64(len(qs))
	res.Metrics[MetricAvgInjectedTokens] = round2(Mean(tokens))
	res.Metrics[MetricLatencyP50] = round2(Percentile(latencies, 50))
	res.Metrics[MetricLatencyP95] = round2(Percentile(latencies, 95))
	for cat, ca := range perCat {
		m := map[string]float64{}
		ca.into(m)
		n := 0
		for _, q := range qs {
			if q.Category == cat {
				n++
			}
		}
		m[MetricQueries] = float64(n)
		res.Categories[cat] = m
	}
	return res, nil
}

func (a *catAcc) into(m map[string]float64) {
	a.ret.Into(m)
	if a.fN > 0 {
		m[MetricFreshnessAcc] = round4(Ratio(a.fresh, a.fN))
	}
	if a.aN > 0 {
		m[MetricAbstentionFPR] = round4(Ratio(a.absFP, a.aN))
	}
	if a.sN > 0 {
		m[MetricHookSkipAcc] = round4(Ratio(a.skipOK, a.sN))
	}
}

func addFailure(res *SuiteResult, q GoldQuery, got []string, reason string) {
	if len(res.Failures) >= maxReportedFailures {
		return
	}
	if len(got) > 5 {
		got = got[:5]
	}
	res.Failures = append(res.Failures, QueryFailure{ID: q.ID, Category: q.Category, Query: q.Query, Gold: q.Gold, Got: got, Reason: reason})
}
