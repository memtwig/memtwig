package graph

import (
	"sort"
	"sync"
)

// Defaults for HippoRAG 2 style Personalized PageRank.
const (
	DefaultDamping    = 0.5
	DefaultIterations = 15
)

// Builder accumulates nodes and directed edges before freezing them into a CSR.
type Builder struct {
	keys  []string
	index map[string]int32
	edges map[[2]int32]edgeAcc
}

type edgeAcc struct {
	live, hist float32
}

// NewBuilder returns an empty graph builder.
func NewBuilder() *Builder {
	return &Builder{index: map[string]int32{}, edges: map[[2]int32]edgeAcc{}}
}

// Node returns the index of key, creating it when missing. Keys should be
// vault-qualified ("<vault>\x00doc:a.md") so vaults never share nodes.
func (b *Builder) Node(key string) int32 {
	if i, ok := b.index[key]; ok {
		return i
	}
	i := int32(len(b.keys))
	b.keys = append(b.keys, key)
	b.index[key] = i
	return i
}

// Lookup returns a node index without creating it.
func (b *Builder) Lookup(key string) (int32, bool) {
	i, ok := b.index[key]
	return i, ok
}

// AddEdge adds src->dst with the forward weight and dst->src with the backlink
// weight for kind (multiple edges between the same pair keep the max weight).
func (b *Builder) AddEdge(src, dst int32, kind string, weight float32) {
	if src == dst {
		return
	}
	fw, bw := Weights(kind)
	if weight > 0 {
		// Explicit weight (e.g. IDF tags) overrides both directions proportionally.
		bw = bw * weight / fw
		fw = weight
	}
	b.put(src, dst, fw, HistoricalWeight(kind, fw))
	b.put(dst, src, bw, HistoricalWeight(kind, bw))
}

func (b *Builder) put(s, d int32, live, hist float32) {
	k := [2]int32{s, d}
	cur := b.edges[k]
	if live > cur.live {
		cur.live = live
	}
	if hist > cur.hist {
		cur.hist = hist
	}
	b.edges[k] = cur
}

// CSR is an immutable compressed-sparse-row graph with row-normalized
// transition probabilities for both live and historical modes.
type CSR struct {
	Keys    []string
	index   map[string]int32
	offsets []int32
	targets []int32
	probs   []float32
	hist    []float32
	slack   []float32 // 1 - sum(probs) per row: weak rows leak mass back to the seeds
	slackH  []float32
	pool    sync.Pool
}

// Build freezes the builder into a CSR.
func (b *Builder) Build() *CSR {
	n := len(b.keys)
	type e struct {
		s, d       int32
		live, hist float32
	}
	list := make([]e, 0, len(b.edges))
	for k, v := range b.edges {
		list = append(list, e{k[0], k[1], v.live, v.hist})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].s != list[j].s {
			return list[i].s < list[j].s
		}
		return list[i].d < list[j].d
	})
	g := &CSR{Keys: b.keys, index: b.index, offsets: make([]int32, n+1), targets: make([]int32, len(list)), probs: make([]float32, len(list)), hist: make([]float32, len(list))}
	for _, x := range list {
		g.offsets[x.s+1]++
	}
	for i := 1; i <= n; i++ {
		g.offsets[i] += g.offsets[i-1]
	}
	for i, x := range list {
		g.targets[i] = x.d
		g.probs[i] = x.live
		g.hist[i] = x.hist
	}
	// Rows are normalized by max(sum, 1) so a lone weak edge (archived_to 0.10)
	// stays weak instead of becoming a certain transition.
	g.slack = make([]float32, n)
	g.slackH = make([]float32, n)
	for s := 0; s < n; s++ {
		lo, hi := g.offsets[s], g.offsets[s+1]
		var sl, sh float32
		for i := lo; i < hi; i++ {
			sl += g.probs[i]
			sh += g.hist[i]
		}
		if sl < 1 {
			sl = 1
		}
		if sh < 1 {
			sh = 1
		}
		var tl, th float32
		for i := lo; i < hi; i++ {
			g.probs[i] /= sl
			g.hist[i] /= sh
			tl += g.probs[i]
			th += g.hist[i]
		}
		g.slack[s], g.slackH[s] = 1-tl, 1-th
	}
	g.pool.New = func() any { return NewWorkspace(n) }
	return g
}

// NumNodes returns the node count.
func (g *CSR) NumNodes() int {
	if g == nil {
		return 0
	}
	return len(g.Keys)
}

// NumEdges returns the directed edge count.
func (g *CSR) NumEdges() int {
	if g == nil {
		return 0
	}
	return len(g.targets)
}

// Lookup returns the node index of key.
func (g *CSR) Lookup(key string) (int32, bool) {
	if g == nil {
		return 0, false
	}
	i, ok := g.index[key]
	return i, ok
}

// Neighbors returns the outgoing neighbor indices of node i.
func (g *CSR) Neighbors(i int32) []int32 {
	return g.targets[g.offsets[i]:g.offsets[i+1]]
}

// Seed is a personalization (reset) mass on a node.
type Seed struct {
	Node   int32
	Weight float32
}

// Workspace holds reusable PPR buffers so queries allocate nothing.
type Workspace struct {
	p, next, reset []float32
	seeds          []int32
}

// NewWorkspace allocates buffers for an n-node graph.
func NewWorkspace(n int) *Workspace {
	return &Workspace{p: make([]float32, n), next: make([]float32, n), reset: make([]float32, n), seeds: make([]int32, 0, 64)}
}

// AcquireWorkspace borrows a pooled workspace; release it with ReleaseWorkspace.
func (g *CSR) AcquireWorkspace() *Workspace { return g.pool.Get().(*Workspace) }

// ReleaseWorkspace returns a workspace to the pool.
func (g *CSR) ReleaseWorkspace(ws *Workspace) { g.pool.Put(ws) }

// PPR runs Personalized PageRank: p = (1-d)*r + d*P^T p for iters rounds, with
// dangling mass returned to the reset vector. It returns ws-owned scores (valid
// until the workspace is reused) and performs zero heap allocations.
func (g *CSR) PPR(seeds []Seed, historical bool, damping float32, iters int, ws *Workspace) []float32 {
	n := len(g.Keys)
	if n == 0 || len(seeds) == 0 {
		return nil
	}
	if damping <= 0 || damping >= 1 {
		damping = DefaultDamping
	}
	if iters <= 0 {
		iters = DefaultIterations
	}
	p, next, reset := ws.p[:n], ws.next[:n], ws.reset[:n]
	for i := range reset {
		reset[i] = 0
	}
	var total float32
	for _, s := range seeds {
		if s.Node >= 0 && int(s.Node) < n && s.Weight > 0 {
			reset[s.Node] += s.Weight
			total += s.Weight
		}
	}
	if total == 0 {
		return nil
	}
	seedIdx := ws.seeds[:0]
	for i := range p {
		p[i] = 0
	}
	for _, s := range seeds {
		i := s.Node
		if i >= 0 && int(i) < n && s.Weight > 0 && p[i] == 0 {
			reset[i] /= total
			p[i] = reset[i]
			seedIdx = append(seedIdx, i)
		}
	}
	probs, slack := g.probs, g.slack
	if historical {
		probs, slack = g.hist, g.slackH
	}
	for it := 0; it < iters; it++ {
		var dangling float32
		for i := range next {
			next[i] = 0
		}
		for s := 0; s < n; s++ {
			ps := p[s]
			if ps == 0 {
				continue
			}
			lo, hi := g.offsets[s], g.offsets[s+1]
			if lo == hi {
				dangling += ps
				continue
			}
			dangling += ps * slack[s]
			ps *= damping
			tg, pr := g.targets[lo:hi], probs[lo:hi]
			pr = pr[:len(tg)]
			for k, t := range tg {
				next[t] += ps * pr[k]
			}
		}
		base := (1 - damping) + damping*dangling
		for _, i := range seedIdx {
			next[i] += base * reset[i]
		}
		p, next = next, p
	}
	// Ensure the result lives in ws.p for callers.
	if &p[0] != &ws.p[0] {
		copy(ws.p[:n], p)
	}
	return ws.p[:n]
}
