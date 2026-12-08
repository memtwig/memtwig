package search

import (
	"testing"
	"time"
)

func TestParseTemporalBilingual(t *testing.T) {
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC) // Tuesday
	cases := []struct {
		q            string
		since, until string
		hist         bool
	}{
		{"cosa ho fatto oggi", "2026-12-08", "2026-12-09", false},
		{"what did we decide yesterday", "2026-12-07", "2026-12-08", false},
		{"la settimana scorsa", "2026-11-30", "2026-12-07", false},
		{"last month deploys", "2026-11-01", "2026-12-01", false},
		{"cosa è successo in ottobre", "2026-10-01", "2026-11-01", true},
		{"in december 2025", "2025-12-01", "2026-01-01", true},
		{"note del 2026-09", "2026-09-01", "2026-10-01", true},
		{"progetti chiusi nell'archivio", "", "", true},
		{"previous hosting provider", "", "", true},
		{"quanto ho fatturato nel 2025", "2025-01-01", "2026-01-01", true},
		{"budget in 2026", "", "", false}, // current year is not a historical cue
		{"perché abbiamo dismesso Grafana", "", "", true},
		{"when was the old box decommissioned", "", "", true},
	}
	for _, c := range cases {
		ti := ParseTemporal(c.q, now)
		if ti.Since != c.since || ti.Until != c.until || ti.Historical != c.hist {
			t.Errorf("%q -> %+v", c.q, ti)
		}
	}
	if ti := ParseTemporal("perché abbiamo preso questa decisione?", now); len(ti.BoostFolders) == 0 || ti.BoostFolders[0] != "decisions/" {
		t.Errorf("decision boost missing: %+v", ti)
	}
	if ti := ParseTemporal("che stile preferisco nei messaggi", now); len(ti.BoostFolders) == 0 || ti.BoostFolders[0] != "persona/" {
		t.Errorf("persona boost missing: %+v", ti)
	}
}

func TestQueryAnalysisAlphaAndStopwords(t *testing.T) {
	qt := analyzeQuery("come faccio il deploy dell'api su fly")
	for _, bad := range []string{"come", "il", "dell", "su"} {
		for _, term := range qt.terms {
			if term == bad {
				t.Fatalf("stopword/elision %q kept: %v", bad, qt.terms)
			}
		}
	}
	if a := analyzeQuery("internal/index/index.go").alpha(); a != 0.35 {
		t.Fatalf("path alpha = %v", a)
	}
	if a := analyzeQuery(`"postgres 17"`).alpha(); a != 0.35 {
		t.Fatalf("quoted alpha = %v", a)
	}
	if a := analyzeQuery("why do we prefer small focused notes over long ones").alpha(); a != 0.78 {
		t.Fatalf("conceptual alpha = %v", a)
	}
	if a := analyzeQuery("deploy fly").alpha(); a != 0.60 {
		t.Fatalf("balanced alpha = %v", a)
	}
	if strict, _, n := analyzeQuery("dell'api").ftsExprs(); n != 1 || !contains(strict, `"api"`) {
		t.Fatalf("fts expr = %q", strict)
	}
}

func contains(s, sub string) bool { return len(s) >= len(sub) && (s == sub || indexOf(s, sub) >= 0) }
func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func TestFolderHalfLives(t *testing.T) {
	if halfLifeDays("persona/stile.md") != 0 || halfLifeDays("SOUL.md") != 0 {
		t.Fatal("persona/ and SOUL.md must be timeless")
	}
	if !(halfLifeDays("imported/x.md") < halfLifeDays("decisions/2026-12.md") && halfLifeDays("decisions/2026-12.md") < halfLifeDays("infra/a.md")) {
		t.Fatal("half-life ordering imported < decisions < infra")
	}
}

// Two near-duplicate top candidates vs a complementary one: residual pursuit must
// pick the complementary evidence for a two-aspect (multi-hop) query.
func TestMemPursuitPicksComplementaryEvidence(t *testing.T) {
	e1 := []float32{1, 0, 0}
	e1b := []float32{0.995, 0.0998, 0}
	e2 := []float32{0, 0, 1}
	q := []float32{0.7071, 0, 0.7071}
	list := []*cand{
		{id: 1, docID: 1, hpath: "A", score: 1.0, vec: e1, content: "a"},
		{id: 2, docID: 2, hpath: "B", score: 0.97, vec: e1b, content: "b"},
		{id: 3, docID: 3, hpath: "C", score: 0.80, vec: e2, content: "c"},
	}
	sel := pursue(list, q, queryTerms{}, 2, 0, 400)
	if len(sel) != 2 || sel[0].id != 1 || sel[1].id != 3 {
		var ids []int64
		for _, s := range sel {
			ids = append(ids, s.id)
		}
		t.Fatalf("MemPursuit selected %v, want [1 3]", ids)
	}
	// Offline MMR fallback still respects per-note caps.
	same := []*cand{
		{id: 1, docID: 1, hpath: "A", score: 1, content: "x y z"},
		{id: 2, docID: 1, hpath: "A", score: 0.9, content: "x y z"},
		{id: 3, docID: 1, hpath: "B", score: 0.8, content: "q r s"},
		{id: 4, docID: 1, hpath: "C", score: 0.7, content: "t u v"},
	}
	if sel := pursue(same, nil, queryTerms{}, 4, 0, 400); len(sel) != 2 || sel[1].id != 3 {
		t.Fatalf("per-note cap / distinct heading violated: %d selected", len(sel))
	}
}
