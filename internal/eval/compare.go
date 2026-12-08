package eval

import (
	"fmt"
	"io"
	"math"
	"sort"
	"text/tabwriter"
)

// MetricDelta is one row of a baseline-vs-current comparison.
type MetricDelta struct {
	Suite      string  `json:"suite"`
	Metric     string  `json:"metric"`
	Baseline   float64 `json:"baseline"`
	Current    float64 `json:"current"`
	Delta      float64 `json:"delta"`
	Primary    bool    `json:"primary"`
	Regression bool    `json:"regression"`
	Missing    string  `json:"missing,omitempty"` // "baseline" | "current" when one side lacks the metric
}

// Comparison is the result of Compare.
type Comparison struct {
	Threshold float64       `json:"threshold"`
	Rows      []MetricDelta `json:"rows"`
}

// Regressed reports whether any primary metric regressed beyond the threshold.
func (c *Comparison) Regressed() bool {
	for _, r := range c.Rows {
		if r.Regression {
			return true
		}
	}
	return false
}

// suiteKey identifies a suite run; mode/embeddings/split distinguish variants of one suite.
func suiteKey(s *SuiteResult) string {
	k := s.Suite
	if s.Mode != "" {
		k += "/" + s.Mode
	}
	if s.Embeddings != "" && s.Embeddings != "none" {
		k += "/" + s.Embeddings
	}
	if s.Split != "" {
		k += "/" + s.Split
	}
	return k
}

// Compare diffs every metric of every suite present in either report. A primary metric
// regresses when it moves in the bad direction by more than threshold (absolute for rates,
// relative for token counts). A primary metric that disappears from current also counts
// as a regression, so a suite cannot silently stop reporting.
func Compare(baseline, current *Report, threshold float64) *Comparison {
	cmp := &Comparison{Threshold: threshold}
	base := map[string]*SuiteResult{}
	var order []string
	for _, s := range baseline.Suites {
		k := suiteKey(s)
		if _, ok := base[k]; !ok {
			order = append(order, k)
		}
		base[k] = s
	}
	cur := map[string]*SuiteResult{}
	for _, s := range current.Suites {
		k := suiteKey(s)
		if _, ok := base[k]; !ok {
			if _, seen := cur[k]; !seen {
				order = append(order, k)
			}
		}
		cur[k] = s
	}
	for _, k := range order {
		b, c := base[k], cur[k]
		names := map[string]bool{}
		if b != nil {
			for n := range b.Metrics {
				names[n] = true
			}
		}
		if c != nil {
			for n := range c.Metrics {
				names[n] = true
			}
		}
		sorted := make([]string, 0, len(names))
		for n := range names {
			sorted = append(sorted, n)
		}
		sort.Strings(sorted)
		for _, n := range sorted {
			spec, known := MetricSpecs[n]
			row := MetricDelta{Suite: k, Metric: n, Primary: known && spec.Primary}
			var bv, cv float64
			var bok, cok bool
			if b != nil {
				bv, bok = b.Metrics[n]
			}
			if c != nil {
				cv, cok = c.Metrics[n]
			}
			row.Baseline, row.Current = bv, cv
			switch {
			case !bok:
				row.Missing = "baseline"
			case !cok:
				row.Missing = "current"
				row.Regression = row.Primary
			default:
				row.Delta = cv - bv
				if known && spec.Primary {
					row.Regression = isRegression(spec, bv, cv, threshold)
				}
			}
			cmp.Rows = append(cmp.Rows, row)
		}
	}
	return cmp
}

func isRegression(spec MetricSpec, base, cur, threshold float64) bool {
	worse := base - cur // positive when a higher-is-better metric dropped
	if !spec.HigherIsBetter {
		worse = cur - base
	}
	if spec.Relative {
		if base == 0 {
			return cur > 0 && !spec.HigherIsBetter && threshold >= 0 && worse > 0
		}
		worse /= math.Abs(base)
	}
	return worse > threshold+1e-9
}

// WriteText renders the comparison as a diff table.
func (c *Comparison) WriteText(w io.Writer) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprint(tw, "suite\tmetric\tbaseline\tcurrent\tdelta\tstatus\n")
	for _, r := range c.Rows {
		status := ""
		switch {
		case r.Missing != "":
			status = "missing in " + r.Missing
			if r.Regression {
				status += " REGRESSION"
			}
		case r.Regression:
			status = "REGRESSION"
		case r.Delta != 0 && r.Primary:
			if improved(r) {
				status = "improved"
			} else {
				status = "within threshold"
			}
		case !r.Primary:
			status = "info"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", r.Suite, r.Metric,
			fmtSide(r, r.Baseline, r.Missing == "baseline"), fmtSide(r, r.Current, r.Missing == "current"),
			fmtDelta(r), status)
	}
	tw.Flush()
	if c.Regressed() {
		fmt.Fprintf(w, "\nFAIL: at least one primary metric regressed by more than %.4f\n", c.Threshold)
	} else {
		fmt.Fprintf(w, "\nOK: no primary metric regressed by more than %.4f\n", c.Threshold)
	}
}

func improved(r MetricDelta) bool {
	spec := MetricSpecs[r.Metric]
	if spec.HigherIsBetter {
		return r.Delta > 0
	}
	return r.Delta < 0
}

func fmtSide(r MetricDelta, v float64, missing bool) string {
	if missing {
		return "-"
	}
	return fmtMetric(r.Metric, v)
}

func fmtDelta(r MetricDelta) string {
	if r.Missing != "" {
		return "-"
	}
	return fmt.Sprintf("%+.4f", r.Delta)
}
