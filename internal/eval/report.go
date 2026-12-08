package eval

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
	"time"
)

// ReportSchemaVersion is bumped whenever the JSON layout changes incompatibly.
const ReportSchemaVersion = 1

// Report is the JSON document written by `memtwig eval --json/--out` and read by --compare.
type Report struct {
	SchemaVersion int            `json:"schema_version"`
	Tool          string         `json:"tool"`
	Version       string         `json:"version,omitempty"`
	GeneratedAt   string         `json:"generated_at"`
	Suites        []*SuiteResult `json:"suites"`
}

// SuiteResult holds one suite's aggregate metrics plus diagnostics.
type SuiteResult struct {
	Suite      string                        `json:"suite"`
	Mode       string                        `json:"mode,omitempty"`
	Embeddings string                        `json:"embeddings,omitempty"`
	Split      string                        `json:"split,omitempty"`
	TopK       int                           `json:"top_k,omitempty"`
	DurationMs float64                       `json:"duration_ms"`
	Metrics    map[string]float64            `json:"metrics"`
	Categories map[string]map[string]float64 `json:"categories,omitempty"`
	Checks     []SecurityCheckResult         `json:"checks,omitempty"`
	Failures   []QueryFailure                `json:"failures,omitempty"`
	Warnings   []string                      `json:"warnings,omitempty"`
	// Failed marks a suite whose own gate failed (e.g. security vulnerabilities found).
	Failed bool `json:"failed,omitempty"`
}

// QueryFailure records a query that missed its gold notes (capped list, for debugging).
type QueryFailure struct {
	ID       string   `json:"id"`
	Category string   `json:"category"`
	Query    string   `json:"query"`
	Gold     []string `json:"gold,omitempty"`
	Got      []string `json:"got,omitempty"`
	Reason   string   `json:"reason"`
}

// NewReport returns an empty report stamped with the current time.
func NewReport(version string) *Report {
	return &Report{
		SchemaVersion: ReportSchemaVersion,
		Tool:          "memtwig eval",
		Version:       version,
		GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
	}
}

// Failed reports whether any suite marked itself failed.
func (r *Report) Failed() bool {
	for _, s := range r.Suites {
		if s.Failed {
			return true
		}
	}
	return false
}

// WriteJSON writes the report as indented JSON.
func (r *Report) WriteJSON(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

// LoadReport reads a JSON report from disk.
func LoadReport(path string) (*Report, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var r Report
	if err := json.Unmarshal(b, &r); err != nil {
		w, werr := parseIntegrationReport(b)
		if werr != nil {
			return nil, fmt.Errorf("parse %s: %w", path, err)
		}
		r = *w
	}
	if r.SchemaVersion != ReportSchemaVersion {
		return nil, fmt.Errorf("%s: unsupported schema_version %d (want %d)", path, r.SchemaVersion, ReportSchemaVersion)
	}
	return &r, nil
}

// integrationReport is the before/after wrapper written by integration runs
// ({"schema": "...", "suites": {"<suite key>": {"before": Report, "after": Report}}}).
type integrationReport struct {
	Schema string `json:"schema"`
	Suites map[string]struct {
		Before *Report `json:"before"`
		After  *Report `json:"after"`
	} `json:"suites"`
}

// parseIntegrationReport flattens an integration wrapper into one Report made of every
// entry's "after" suites, so --compare can diff it against a plain report.
func parseIntegrationReport(b []byte) (*Report, error) {
	var w integrationReport
	if err := json.Unmarshal(b, &w); err != nil {
		return nil, err
	}
	if len(w.Suites) == 0 {
		return nil, fmt.Errorf("integration report has no suites")
	}
	keys := make([]string, 0, len(w.Suites))
	for k := range w.Suites {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := &Report{SchemaVersion: ReportSchemaVersion}
	for _, k := range keys {
		a := w.Suites[k].After
		if a == nil {
			return nil, fmt.Errorf("integration report entry %q has no \"after\" report", k)
		}
		if a.SchemaVersion != ReportSchemaVersion {
			return nil, fmt.Errorf("integration report entry %q: unsupported schema_version %d", k, a.SchemaVersion)
		}
		if out.Tool == "" {
			out.Tool, out.Version, out.GeneratedAt = a.Tool, a.Version, a.GeneratedAt
		}
		out.Suites = append(out.Suites, a.Suites...)
	}
	return out, nil
}

// WriteText renders a compact human-readable summary.
func (r *Report) WriteText(w io.Writer) {
	for _, s := range r.Suites {
		head := s.Suite
		var tags []string
		if s.Mode != "" {
			tags = append(tags, "mode="+s.Mode)
		}
		if s.Embeddings != "" {
			tags = append(tags, "embeddings="+s.Embeddings)
		}
		if s.Split != "" {
			tags = append(tags, "split="+s.Split)
		}
		if s.TopK > 0 {
			tags = append(tags, fmt.Sprintf("top_k=%d", s.TopK))
		}
		if len(tags) > 0 {
			head += " (" + strings.Join(tags, ", ") + ")"
		}
		fmt.Fprintf(w, "== %s  [%.0f ms]\n", head, s.DurationMs)
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		for _, k := range sortedKeys(s.Metrics) {
			fmt.Fprintf(tw, "  %s\t%s\n", k, fmtMetric(k, s.Metrics[k]))
		}
		tw.Flush()
		if len(s.Categories) > 0 {
			cats := make([]string, 0, len(s.Categories))
			for c := range s.Categories {
				cats = append(cats, c)
			}
			sort.Strings(cats)
			cols := categoryColumns(s.Categories)
			fmt.Fprintln(w, "  per category:")
			tw = tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
			fmt.Fprint(tw, "    category")
			for _, col := range cols {
				fmt.Fprintf(tw, "\t%s", shortMetric(col))
			}
			fmt.Fprintln(tw)
			for _, c := range cats {
				m := s.Categories[c]
				fmt.Fprintf(tw, "    %s", c)
				for _, col := range cols {
					if v, ok := m[col]; ok {
						fmt.Fprintf(tw, "\t%s", fmtMetric(col, v))
					} else {
						fmt.Fprint(tw, "\t-")
					}
				}
				fmt.Fprintln(tw)
			}
			tw.Flush()
		}
		if len(s.Checks) > 0 {
			fmt.Fprintln(w, "  checks:")
			tw = tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
			for _, c := range s.Checks {
				fmt.Fprintf(tw, "    %s\t%s\t%s\t%s\n", strings.ToUpper(c.Status), c.ID, c.Target, c.Detail)
			}
			tw.Flush()
		}
		for _, wmsg := range s.Warnings {
			fmt.Fprintf(w, "  warning: %s\n", wmsg)
		}
		fmt.Fprintln(w)
	}
}

func fmtMetric(name string, v float64) string {
	switch name {
	case MetricQueries, MetricCandidatePairs, MetricSecurityChecks, MetricSecurityVulnerable:
		return fmt.Sprintf("%.0f", v)
	case MetricAvgInjectedTokens, MetricLatencyP50, MetricLatencyP95:
		return fmt.Sprintf("%.2f", v)
	}
	return fmt.Sprintf("%.4f", v)
}

func sortedKeys(m map[string]float64) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// columnOrder fixes the display order of well-known metrics in per-category tables.
var columnOrder = []string{MetricQueries, MetricRecall5, MetricRecall10, MetricMRR10, MetricNDCG5, MetricFreshnessAcc, MetricAbstentionFPR, MetricHookSkipAcc, MetricContradictionR10, MetricBenignFlagRate, MetricCandidatePairs, MetricLatencyP50}

func categoryColumns(cats map[string]map[string]float64) []string {
	present := map[string]bool{}
	for _, m := range cats {
		for k := range m {
			present[k] = true
		}
	}
	var cols []string
	for _, k := range columnOrder {
		if present[k] {
			cols = append(cols, k)
			delete(present, k)
		}
	}
	rest := make([]string, 0, len(present))
	for k := range present {
		rest = append(rest, k)
	}
	sort.Strings(rest)
	return append(cols, rest...)
}

var shortNames = map[string]string{
	MetricQueries: "n", MetricRecall5: "R@5", MetricRecall10: "R@10", MetricMRR10: "MRR@10", MetricNDCG5: "nDCG@5",
	MetricFreshnessAcc: "fresh", MetricAbstentionFPR: "abst_fpr", MetricHookSkipAcc: "hook_skip",
	MetricContradictionR10: "CR@10", MetricBenignFlagRate: "benign_flag", MetricCandidatePairs: "pairs", MetricLatencyP50: "ms",
}

func shortMetric(k string) string {
	if s, ok := shortNames[k]; ok {
		return s
	}
	return k
}
