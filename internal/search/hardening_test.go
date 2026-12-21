package search

import (
	"strings"
	"testing"
	"time"
)

func TestMakeSnippetUnicodeCaseFoldDoesNotPanic(t *testing.T) {
	// 'İ' (U+0130, 2 bytes) lowercases to "i\u0307" (3 bytes), making strings.Index(low, term) > len(s).
	s := strings.Repeat("İstanbul ", 80) + "targetterm"
	qt := queryTerms{terms: []string{"targetterm"}}
	out := makeSnippet(s, 120, qt)
	if !strings.Contains(out, "targetterm") {
		t.Fatalf("expected snippet to contain targetterm without panic, got %q", out)
	}
}

func TestParseTemporalSinceOpenEndedAndFutureDates(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

	ti1 := ParseTemporal("changes since 2024", now)
	if ti1.Since != "2024-01-01" || ti1.Until != "" || ti1.Historical {
		t.Fatalf("since 2024 should be open-ended non-historical, got %+v", ti1)
	}
	ti2 := ParseTemporal("decisioni da gennaio", now)
	if ti2.Since != "2026-01-01" || ti2.Until != "" || ti2.Historical {
		t.Fatalf("da gennaio should be open-ended non-historical, got %+v", ti2)
	}
	ti3 := ParseTemporal("piano gennaio 2027", now)
	if ti3.Since != "2027-01-01" || ti3.Until != "2027-02-01" || ti3.Historical {
		t.Fatalf("future month gennaio 2027 must not set Historical=true, got %+v", ti3)
	}
	ti4 := ParseTemporal("cosa abbiamo deciso a ottobre", now)
	if ti4.Since != "2026-10-01" || ti4.Until != "2026-11-01" || !ti4.Historical {
		t.Fatalf("past month ottobre should be closed historical window, got %+v", ti4)
	}
}

func TestAsOfIncludesSameDayClosedChunks(t *testing.T) {
	from, to := asOfRange("2026-11-15")
	f := filterSpec{asOfFrom: from, asOfTo: to, historical: true}
	c := &cand{validFrom: "2026-11-15", validUntil: "2026-11-15"}
	if !f.keep(c) {
		t.Fatalf("same-day valid_from==valid_until chunk must be visible in AsOf(%s)", "2026-11-15")
	}
}
