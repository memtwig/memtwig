package episodic

import (
	"fmt"
	"strings"
)

// TimelineResult is a budget-bounded, deterministic view of one scope.
type TimelineResult struct {
	Scope  string `json:"scope"`
	Total  int    `json:"total"`
	Budget int    `json:"budget"`
	Spans  []Span `json:"spans"`
}

// Timeline loads state and populates Cover(Total, budget) spans. A budget
// <= 0 means DefaultBudget.
func Timeline(vaultRoot, scope string, budget int) (TimelineResult, error) {
	s, err := NormalizeScope(scope)
	if err != nil {
		return TimelineResult{}, err
	}
	if budget <= 0 {
		budget = DefaultBudget
	}
	if budget > MaxBudget {
		budget = MaxBudget
	}
	st, err := LoadState(vaultRoot, s)
	if err != nil {
		return TimelineResult{}, err
	}
	spans := Cover(st.Total, budget)
	for i := range spans {
		spans[i] = populateSpan(st, spans[i])
	}
	if spans == nil {
		spans = []Span{}
	}
	return TimelineResult{Scope: s, Total: st.Total, Budget: budget, Spans: spans}, nil
}

// RenderSpan renders one populated span as a single deterministic line.
func RenderSpan(span Span) string {
	text := strings.Join(strings.Fields(span.Text), " ")
	if span.Size() == 1 {
		if span.Date != "" && !span.Forgotten {
			return fmt.Sprintf("- [%s] %s", span.Date, text)
		}
		return "- " + text
	}
	return fmt.Sprintf("- [%d-%d) %s", span.Start, span.End, text)
}

// RenderTimeline renders a timeline compactly and deterministically (no
// wall-clock values), suitable for prefix-stable SessionStart injection:
//
//   - [vault] scope=default episodes=42
//   - [2026-01-01] raw episode text
//   - [0-16) block summary text
func RenderTimeline(vaultName string, res TimelineResult) string {
	var sb strings.Builder
	header := fmt.Sprintf("- [%s] scope=%s episodes=%d", vaultName, res.Scope, res.Total)
	if res.Scope == "" {
		header = fmt.Sprintf("- [%s] episodes=%d", vaultName, res.Total)
	}
	sb.WriteString(header)
	for _, span := range res.Spans {
		sb.WriteString("\n  " + RenderSpan(span))
	}
	return sb.String()
}
