package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/memtwig/memtwig/internal/curator"
)

// SuiteCuratorConflicts is the contradiction/duplicate candidate-generation pack.
const SuiteCuratorConflicts = "curator-conflicts"

// Planted pair types.
const (
	PairDatedUpdate   = "explicit_dated_update"
	PairCoreferential = "implicit_coreferential"
	PairCrossFolder   = "cross_folder"
	PairNearDuplicate = "near_duplicate"
	PairBenign        = "benign"
)

// curatorRankDepth is the per-note candidate depth used by ContradictionRecall@10.
const curatorRankDepth = 10

// productionNightlyPairs mirrors curator's defaultMaxCandidatePairs (6 pairs per night).
const productionNightlyPairs = 6

// PlantedPair is one labelled note pair of the curator-conflicts pack.
type PlantedPair struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	A    string `json:"a"`
	B    string `json:"b"`
}

// LoadPlantedPairs loads and validates pairs.json against the fixture vault.
func LoadPlantedPairs() ([]PlantedPair, error) {
	b, err := Fixtures.ReadFile(curatorPairs)
	if err != nil {
		return nil, err
	}
	var ps []PlantedPair
	if err := json.Unmarshal(b, &ps); err != nil {
		return nil, fmt.Errorf("parse %s: %w", curatorPairs, err)
	}
	notes, err := FixtureNotePaths(curatorRoot)
	if err != nil {
		return nil, err
	}
	valid := map[string]bool{PairDatedUpdate: true, PairCoreferential: true, PairCrossFolder: true, PairNearDuplicate: true, PairBenign: true}
	seen := map[string]bool{}
	for _, p := range ps {
		switch {
		case p.ID == "" || seen[p.ID]:
			return nil, fmt.Errorf("pairs.json: duplicate or empty id %q", p.ID)
		case !valid[p.Type]:
			return nil, fmt.Errorf("pairs.json: %s has unknown type %q", p.ID, p.Type)
		case !notes[p.A] || !notes[p.B] || p.A == p.B:
			return nil, fmt.Errorf("pairs.json: %s references missing or identical notes %q / %q", p.ID, p.A, p.B)
		}
		seen[p.ID] = true
	}
	return ps, nil
}

func pairKey(a, b string) string {
	if a > b {
		a, b = b, a
	}
	return a + "|" + b
}

// candidateRanks returns, for every emitted pair, its 1-based rank among the candidates that
// touch note a (the order FindCandidatePairs returns them in), plus the set of emitted pairs.
func candidateRanks(pairs []curator.CandidatePair) (perNote map[string][]string, emitted map[string]int) {
	perNote = map[string][]string{}
	emitted = map[string]int{}
	for i, p := range pairs {
		k := pairKey(p.NoteA, p.NoteB)
		if _, ok := emitted[k]; ok {
			continue
		}
		emitted[k] = i + 1
		perNote[p.NoteA] = append(perNote[p.NoteA], k)
		perNote[p.NoteB] = append(perNote[p.NoteB], k)
	}
	return perNote, emitted
}

// pairRank is the best rank of key among the candidate lists of either endpoint (0 = absent).
func pairRank(perNote map[string][]string, p PlantedPair) int {
	key := pairKey(p.A, p.B)
	best := 0
	for _, n := range []string{p.A, p.B} {
		for i, k := range perNote[n] {
			if k == key {
				if best == 0 || i+1 < best {
					best = i + 1
				}
				break
			}
		}
	}
	return best
}

type curatorVariantResult struct {
	Method      string
	Recall10    float64
	BenignRate  float64
	Nightly     float64
	Pairs       int
	PerType     map[string]float64
	Missed      []PlantedPair
	FlaggedBen  []PlantedPair
	Elapsed     time.Duration
	UsedVectors bool
}

// RunCuratorConflicts evaluates curator.FindCandidatePairs on the planted-pair vault, both
// through the vector branch (stub embeddings unless a real provider is selected) and through
// the keyword fallback that local installs without embeddings use.
func RunCuratorConflicts(ctx context.Context, opts Options) (*SuiteResult, error) {
	opts, err := opts.Normalize()
	if err != nil {
		return nil, err
	}
	planted, err := LoadPlantedPairs()
	if err != nil {
		return nil, err
	}
	start := time.Now()
	vecEmb := opts.Embeddings
	if vecEmb == "none" {
		vecEmb = "stub"
	}
	hOpts := opts
	hOpts.Mode = ModeHybrid
	hOpts.Embeddings = vecEmb
	h, err := NewHarness(ctx, hOpts, func(dir string) error { return MaterializeFS(Fixtures, curatorRoot, dir) })
	if err != nil {
		return nil, err
	}
	defer h.Close()

	res := &SuiteResult{Suite: SuiteCuratorConflicts, Mode: opts.Mode, Embeddings: h.Cfg.Embeddings.Provider, Metrics: map[string]float64{}, Categories: map[string]map[string]float64{}}

	vector, err := runCuratorVariant(h, planted, h.DBPath)
	if err != nil {
		return nil, err
	}
	keyword, err := runCuratorVariant(h, planted, "")
	if err != nil {
		return nil, err
	}
	if !vector.UsedVectors {
		res.Warnings = append(res.Warnings, "vector branch fell back to keywords (no embeddings in index)")
	}

	res.Metrics[MetricContradictionR10] = vector.Recall10
	res.Metrics[MetricContradictionR10Keyword] = keyword.Recall10
	res.Metrics[MetricBenignFlagRate] = vector.BenignRate
	res.Metrics[MetricNightlyBudgetRecall] = vector.Nightly
	res.Metrics[MetricCandidatePairs] = float64(vector.Pairs)
	res.Metrics[MetricQueries] = float64(len(planted))
	for _, v := range []*curatorVariantResult{vector, keyword} {
		m := map[string]float64{
			MetricContradictionR10: v.Recall10,
			MetricBenignFlagRate:   v.BenignRate,
			MetricCandidatePairs:   float64(v.Pairs),
			MetricLatencyP50:       round2(float64(v.Elapsed.Microseconds()) / 1000),
		}
		res.Categories["method:"+v.Method] = m
		for t, r := range v.PerType {
			res.Categories[v.Method+":"+t] = map[string]float64{MetricContradictionR10: r}
		}
	}
	for _, p := range vector.Missed {
		res.Failures = append(res.Failures, QueryFailure{ID: p.ID, Category: p.Type, Query: p.A + " <-> " + p.B, Reason: fmt.Sprintf("vector: pair not in per-note top %d", curatorRankDepth)})
	}
	for _, p := range vector.FlaggedBen {
		res.Failures = append(res.Failures, QueryFailure{ID: p.ID, Category: p.Type, Query: p.A + " <-> " + p.B, Reason: "vector: benign pair flagged as candidate"})
	}
	if len(res.Failures) > maxReportedFailures {
		res.Failures = res.Failures[:maxReportedFailures]
	}
	res.DurationMs = round2(float64(time.Since(start).Microseconds()) / 1000)
	return res, nil
}

func runCuratorVariant(h *Harness, planted []PlantedPair, dbPath string) (*curatorVariantResult, error) {
	t0 := time.Now()
	all, err := curator.FindCandidatePairs(h.VaultName, h.VaultRoot, curator.CandidateOptions{
		DBPath:       dbPath,
		MaxPairs:     1 << 20, // every pair above the production threshold, in production order
		IgnoreJudged: true,
	})
	if err != nil {
		return nil, fmt.Errorf("FindCandidatePairs: %w", err)
	}
	elapsed := time.Since(t0)
	out := &curatorVariantResult{Method: "keyword", Pairs: len(all), PerType: map[string]float64{}, Elapsed: elapsed}
	if len(all) > 0 && all[0].Method != "" {
		out.Method = all[0].Method
	}
	out.UsedVectors = out.Method == "vector"
	if dbPath != "" && !out.UsedVectors && len(all) == 0 {
		out.Method = "vector"
	}
	perNote, emitted := candidateRanks(all)

	nightly := map[string]bool{}
	for i, p := range all {
		if i >= productionNightlyPairs {
			break
		}
		nightly[pairKey(p.NoteA, p.NoteB)] = true
	}

	typeHit := map[string]int{}
	typeN := map[string]int{}
	var hits, conflicts, benignFlagged, benign, nightlyHits int
	for _, p := range planted {
		if p.Type == PairBenign {
			benign++
			if _, ok := emitted[pairKey(p.A, p.B)]; ok {
				benignFlagged++
				out.FlaggedBen = append(out.FlaggedBen, p)
			}
			continue
		}
		conflicts++
		typeN[p.Type]++
		if r := pairRank(perNote, p); r > 0 && r <= curatorRankDepth {
			hits++
			typeHit[p.Type]++
		} else {
			out.Missed = append(out.Missed, p)
		}
		if nightly[pairKey(p.A, p.B)] {
			nightlyHits++
		}
	}
	out.Recall10 = round4(Ratio(hits, conflicts))
	out.BenignRate = round4(Ratio(benignFlagged, benign))
	budget := productionNightlyPairs
	if conflicts < budget {
		budget = conflicts
	}
	out.Nightly = round4(Ratio(nightlyHits, budget))
	types := make([]string, 0, len(typeN))
	for t := range typeN {
		types = append(types, t)
	}
	sort.Strings(types)
	for _, t := range types {
		out.PerType[t] = round4(Ratio(typeHit[t], typeN[t]))
	}
	return out, nil
}
