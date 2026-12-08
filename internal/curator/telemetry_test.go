package curator_test

import (
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/memtwig/memtwig/internal/curator"
	"github.com/memtwig/memtwig/internal/index"
)

func TestFSRSRetrievabilityCalibration(t *testing.T) {
	for _, s := range []float64{1, 7, 30, 180} {
		if r := curator.Retrievability(s, s); math.Abs(r-0.9) > 1e-9 {
			t.Fatalf("R(S,S) = %v, want 0.9 (S=%v)", r, s)
		}
	}
	if curator.Retrievability(0, 10) != 1 {
		t.Fatal("R(0,S) must be 1")
	}
	want := math.Pow(1+19.0/81.0*3, -0.5)
	if got := curator.Retrievability(30, 10); math.Abs(got-want) > 1e-12 {
		t.Fatalf("R(30,10) = %v want %v", got, want)
	}
	// Spacing effect: recall after a long gap (low R) grows stability more than massed recall.
	if curator.FSRSStabilityAfterRecall(10, 0.6) <= curator.FSRSStabilityAfterRecall(10, 0.95) {
		t.Fatal("spaced recall must grow stability more than massed recall")
	}
}

func TestACTRBaseLevelActivation(t *testing.T) {
	// Exact formula when every use is in the k window: ln(sum t^-d).
	ages := []float64{1, 4, 9}
	want := math.Log(math.Pow(1, -0.5) + math.Pow(4, -0.5) + math.Pow(9, -0.5))
	if got := curator.BaseLevelActivation(ages, 3, 9, 0.5); math.Abs(got-want) > 1e-9 {
		t.Fatalf("B = %v want %v", got, want)
	}
	// Petrov tail: more historical uses beyond the k window raise activation.
	k := []float64{1, 2, 3, 4, 5, 6, 7, 8}
	if curator.BaseLevelActivation(k, 40, 300, 0.5) <= curator.BaseLevelActivation(k, 8, 8, 0.5) {
		t.Fatal("power-law tail must add activation for older uses")
	}
	// Recency: same count, more recent uses -> higher activation.
	if curator.BaseLevelActivation([]float64{1, 2}, 2, 2, 0.5) <= curator.BaseLevelActivation([]float64{30, 60}, 2, 60, 0.5) {
		t.Fatal("recent uses must dominate")
	}
}

func TestMemRLBeamDampedUpdate(t *testing.T) {
	q, n := curator.MemRLUpdate(0, 0, 1, 1)
	if math.Abs(q-0.30) > 1e-9 || n != 1 {
		t.Fatalf("first update q=%v n=%v", q, n)
	}
	// Damping: the same reward moves Q less once evidence accumulates.
	q1, _ := curator.MemRLUpdate(0, 0, 1, 1)
	q2, _ := curator.MemRLUpdate(0, 20, 1, 1)
	if q2 >= q1 {
		t.Fatalf("damped update must be smaller: %v vs %v", q2, q1)
	}
	if q, _ := curator.MemRLUpdate(0.9, 0, -1, 1); q >= 0.9 {
		t.Fatal("negative reward must lower Q")
	}
}

func TestTelemetrySQLiteLifecycleAndFadeMem(t *testing.T) {
	dbFile := filepath.Join(t.TempDir(), "index.db")
	st, err := index.Open(dbFile) // index schema creates memory_telemetry first
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	tel, err := curator.OpenTelemetry(dbFile)
	if err != nil {
		t.Fatal(err)
	}
	defer tel.Close()
	t0 := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)

	r, err := tel.RecordExposure("v", "projects/a.md", "", t0)
	if err != nil || r.Exposures != 1 || r.Reads != 0 {
		t.Fatalf("exposure: %+v %v", r, err)
	}
	for i := 0; i < 12; i++ {
		if r, err = tel.RecordReadConversion("v", "projects/a.md", "", t0.Add(time.Duration(i)*72*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if len(r.RecentUses) != curator.ActRRecentK || r.Uses != 12 || r.Reads != 12 {
		t.Fatalf("ring buffer k=8 broken: recent=%d uses=%d reads=%d", len(r.RecentUses), r.Uses, r.Reads)
	}
	if r.QUtility <= 0 || r.StabilityDays <= curator.InitialStabilityDays("projects/a.md") {
		t.Fatalf("reads must raise Q and stability: %+v", r)
	}
	if r.Tier != curator.TierLML {
		t.Fatalf("frequently read note must reach lml, got %s", r.Tier)
	}
	before := r.QUtility
	if r, err = tel.RecordCorrectionPenalty("v", "projects/a.md", "", t0.Add(40*24*time.Hour)); err != nil || r.QUtility >= before || r.CorrectionsAfter != 1 {
		t.Fatalf("correction penalty: %+v %v", r, err)
	}
	if r, err = tel.RecordEdit("v", "projects/a.md", "", t0.Add(41*24*time.Hour)); err != nil || r.Edits != 1 {
		t.Fatalf("edit: %+v %v", r, err)
	}
	got, err := tel.Get("v", "projects/a.md", curator.NoteChunkKey("projects/a.md"))
	if err != nil || got == nil || got.Reads != 12 || got.Edits != 1 {
		t.Fatalf("persisted row: %+v %v", got, err)
	}

	// Seeded, never-used notes decay to cold; pinned paths never do.
	old := t0.Add(-400 * 24 * time.Hour)
	for _, rel := range []string{"projects/old.md", "persona/vittorio.md", "decisions/2025-01.md"} {
		if _, err := tel.SeedNote("v", rel, old); err != nil {
			t.Fatal(err)
		}
	}
	cands, err := tel.DecayCandidates("v", "", t0.Add(200*24*time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range cands {
		if c.RelPath == "persona/vittorio.md" || c.RelPath == "decisions/2025-01.md" {
			t.Fatalf("pinned path offered for decay: %+v", c)
		}
		if c.RelPath == "projects/a.md" {
			t.Fatalf("recently used note offered for decay: %+v", c)
		}
		if c.RelPath == "projects/old.md" {
			found = true
		}
	}
	if !found {
		t.Fatalf("idle note not offered for decay: %+v", cands)
	}
}

func TestFadeMemHysteresis(t *testing.T) {
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	r := &curator.TelemetryRow{RelPath: "projects/x.md", StabilityDays: 30, LastUsed: now.Add(-20 * 24 * time.Hour), FirstSeen: now.Add(-60 * 24 * time.Hour), RecentUses: []time.Time{now.Add(-20 * 24 * time.Hour)}, Uses: 1}
	v := curator.MemoryStrength(r, now)
	r.Tier = curator.TierLML
	lml := curator.NextTier(r, now)
	r.Tier = curator.TierSML
	sml := curator.NextTier(r, now)
	// Inside the hysteresis band (demote <= v < promote) a note keeps its current layer.
	if v >= 0.38 && v < 0.62 && (lml != curator.TierLML || sml != curator.TierSML) {
		t.Fatalf("hysteresis violated at v=%.3f: lml->%s sml->%s", v, lml, sml)
	}
	p := &curator.TelemetryRow{RelPath: "persona/profile.md", Tier: curator.TierCold}
	if curator.NextTier(p, now) != curator.TierPinned {
		t.Fatal("persona/ must stay pinned")
	}
}
