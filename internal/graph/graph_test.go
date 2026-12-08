package graph

import (
	"fmt"
	"math/rand"
	"testing"
	"time"
)

func TestExtractAllKindsSkippingFences(t *testing.T) {
	body := "# Hub child\n" +
		"Parte di: [Memtwig](../memtwig.md)\n\n" +
		"See [infra](../../infra/server.md#dns) and [[Deploy Runbook|the runbook#Steps]] and [[ops/oncall]].\n" +
		"External [site](https://example.com/x.md) ignored.\n" +
		"- [2026-11-30 · invalidated] 3 line(s) moved to `progetti/archive/memtwig.md` (stale).\n" +
		"Tagged #postgres here.\n" +
		"```go\n" +
		"// [fake](fake.md) [[Ghost]] #notatag\n" +
		"```\n" +
		"~~~\n[[AlsoGhost]]\n~~~\n" +
		"`[inline](inline.md)` is code too.\n"
	refs := Extract("progetti/memtwig/sub.md", body, []string{"Infra", "#Work"})
	got := map[string]string{}
	for _, r := range refs {
		got[r.Target] = r.Kind
	}
	want := map[string]string{
		"doc:progetti/memtwig.md":         KindPartOf,
		"doc:infra/server.md":             KindMdLink,
		"wiki:deploy runbook":             KindWikilink,
		"doc:ops/oncall.md":               KindWikilink,
		"doc:progetti/archive/memtwig.md": KindArchivedTo,
		"tag:postgres":                    KindHasTag,
		"tag:infra":                       KindHasTag,
		"tag:work":                        KindHasTag,
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("missing %s (%s); got %v", k, v, got)
		}
	}
	for _, bad := range []string{"doc:progetti/memtwig/fake.md", "wiki:ghost", "wiki:alsoghost", "tag:notatag", "doc:progetti/memtwig/inline.md"} {
		if _, ok := got[bad]; ok {
			t.Errorf("fenced/inline-code reference leaked: %s", bad)
		}
	}
}

func TestExtractDecisionLine(t *testing.T) {
	refs := Extract("decisions/2026-12.md", "- 2026-12-01 Memtwig: switch to RaBitQ. -> progetti/memtwig.md\n", nil)
	if len(refs) != 1 || refs[0].Kind != KindDecides || refs[0].Target != "doc:progetti/memtwig.md" || refs[0].EventDate != "2026-12-01" {
		t.Fatalf("decision ref = %+v", refs)
	}
	if r := Extract("a/b.md", "[x](../../escape.md)", nil); len(r) != 0 {
		t.Fatalf("vault escape must be dropped: %+v", r)
	}
}

func TestTagWeightIDF(t *testing.T) {
	if !(TagWeight(1) > TagWeight(50)) || TagWeight(1) > 0.35 {
		t.Fatalf("tag weights not IDF-decreasing: %v %v", TagWeight(1), TagWeight(50))
	}
}

// chain: q -> a -> b ; distractor d isolated-ish. PPR from a seed on q must rank b
// (2 hops) above an unrelated node, proving multi-hop propagation.
func TestPPRMultiHop(t *testing.T) {
	b := NewBuilder()
	q, a, bb, d, e := b.Node("v\x00doc:q.md"), b.Node("v\x00doc:a.md"), b.Node("v\x00doc:b.md"), b.Node("v\x00doc:d.md"), b.Node("v\x00doc:e.md")
	b.AddEdge(q, a, KindMdLink, 0)
	b.AddEdge(a, bb, KindPartOf, 0)
	b.AddEdge(d, e, KindMdLink, 0)
	g := b.Build()
	ws := g.AcquireWorkspace()
	defer g.ReleaseWorkspace(ws)
	sc := g.PPR([]Seed{{Node: q, Weight: 1}}, false, DefaultDamping, DefaultIterations, ws)
	if !(sc[a] > sc[bb] && sc[bb] > sc[d] && sc[d] == 0) {
		t.Fatalf("unexpected PPR scores: %v", sc)
	}
	var sum float32
	for _, x := range sc {
		sum += x
	}
	if sum < 0.999 || sum > 1.001 {
		t.Fatalf("PPR mass not conserved: %v", sum)
	}
}

func TestArchivedToWeakLiveStrongHistorical(t *testing.T) {
	b := NewBuilder()
	live, arch := b.Node("v\x00doc:live.md"), b.Node("v\x00doc:archive/live.md")
	b.AddEdge(live, arch, KindArchivedTo, 0)
	g := b.Build()
	ws := NewWorkspace(g.NumNodes())
	l := g.PPR([]Seed{{Node: live, Weight: 1}}, false, 0.5, 15, ws)[arch]
	h := g.PPR([]Seed{{Node: live, Weight: 1}}, true, 0.5, 15, ws)[arch]
	if !(h > 4*l) {
		t.Fatalf("historical archived_to (%v) should dominate live (%v)", h, l)
	}
}

func randomGraph(n, deg int) *CSR {
	rng := rand.New(rand.NewSource(1))
	b := NewBuilder()
	for i := 0; i < n; i++ {
		b.Node(fmt.Sprintf("v\x00doc:%d.md", i))
	}
	for i := 0; i < n; i++ {
		for k := 0; k < deg; k++ {
			b.AddEdge(int32(i), int32(rng.Intn(n)), KindMdLink, 0)
		}
	}
	return b.Build()
}

func TestPPRZeroAllocsAndFast10K(t *testing.T) {
	g := randomGraph(10000, 2)
	ws := g.AcquireWorkspace()
	seeds := []Seed{{1, 1}, {50, 0.5}, {999, 0.3}, {4000, 0.2}, {7777, 0.1}}
	allocs := testing.AllocsPerRun(20, func() {
		g.PPR(seeds, false, DefaultDamping, DefaultIterations, ws)
	})
	if allocs != 0 {
		t.Fatalf("PPR allocated %v times per run, want 0", allocs)
	}
	start := time.Now()
	const runs = 50
	for i := 0; i < runs; i++ {
		g.PPR(seeds, false, DefaultDamping, DefaultIterations, ws)
	}
	per := time.Since(start) / runs
	t.Logf("PPR 10K nodes / %d edges: %v per query", g.NumEdges(), per)
	if per > 5*time.Millisecond { // generous for -race / loaded CI; typical < 1ms
		t.Fatalf("PPR too slow: %v", per)
	}
}

func BenchmarkPPR10K(b *testing.B) {
	g := randomGraph(10000, 2)
	ws := g.AcquireWorkspace()
	seeds := []Seed{{1, 1}, {50, 0.5}, {999, 0.3}}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		g.PPR(seeds, false, DefaultDamping, DefaultIterations, ws)
	}
}
