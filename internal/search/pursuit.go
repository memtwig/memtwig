package search

import (
	"math"
	"strings"

	"github.com/memtwig/memtwig/internal/index"
)

// pursue selects up to k evidence chunks from score-sorted candidates.
//
// With vectors it runs a greedy sparse convex residual pursuit (MemPursuit,
// arXiv:2610.15642): each step picks the candidate that best explains the part
// of the query the selected set has NOT yet explained (residual r = q - q_hat,
// q_hat the non-negative least-squares fit over selected unit vectors), weighted
// by its fused relevance. Offline it falls back to token-Jaccard MMR. Both allow
// at most 2 chunks per note, from distinct headings, and stop at the token budget.
func pursue(list []*cand, q []float32, qt queryTerms, k, tokenBudget, maxChars int) []*cand {
	if len(list) == 0 || k <= 0 {
		return nil
	}
	top := list[0].score
	if top <= 0 {
		top = 1
	}
	useVec := len(q) > 0
	if useVec {
		withVec := 0
		for _, c := range list {
			if len(c.vec) == len(q) {
				withVec++
			}
		}
		useVec = withVec*2 >= len(list) // mostly vectorized pool
	}
	var qn []float32
	if useVec {
		qn = unitVec(q)
	}
	resid := append([]float32(nil), qn...)
	var sel []*cand
	var selVecs [][]float32
	perDoc := map[int64][]string{}
	used := make([]bool, len(list))
	tokens := 0
	var tokSets []map[string]bool
	for len(sel) < k {
		best, bestGain := -1, math.Inf(-1)
		for i, c := range list {
			if used[i] {
				continue
			}
			hs := perDoc[c.docID]
			docCap := maxPerDoc
			if c.sourceKind == "episode" {
				docCap = k
			}
			if len(hs) >= docCap || containsStr(hs, c.hpath) {
				continue
			}
			rel := c.score / top
			var gain float64
			switch {
			case useVec && len(c.vec) == len(q):
				align := float64(dot32(resid, c.vec))
				gain = rel * (0.55 + 0.45*math.Max(0, align)/math.Max(norm32(resid), 1e-6))
			case useVec:
				gain = rel * 0.55
			default:
				ts := tokenSet(c)
				var maxJ float64
				for _, o := range tokSets {
					maxJ = math.Max(maxJ, jaccard(ts, o))
				}
				gain = rel - 0.3*maxJ
			}
			if len(hs) > 0 {
				gain *= 0.85 // a second chunk of the same note must earn its slot
			}
			if gain > bestGain {
				best, bestGain = i, gain
			}
		}
		if best < 0 {
			break
		}
		c := list[best]
		est := (min(len([]rune(c.content)), maxChars) + 3) / 4
		if tokenBudget > 0 && len(sel) > 0 && tokens+est > tokenBudget {
			used[best] = true
			continue
		}
		used[best] = true
		tokens += est
		sel = append(sel, c)
		perDoc[c.docID] = append(perDoc[c.docID], c.hpath)
		if useVec && len(c.vec) == len(q) {
			selVecs = append(selVecs, c.vec)
			resid = residual(qn, selVecs)
		} else if !useVec {
			tokSets = append(tokSets, tokenSet(c))
		}
	}
	return sel
}

// residual returns q - sum(a_i v_i) with a = clip(+)(G^-1 V q) (projected NNLS).
func residual(q []float32, vs [][]float32) []float32 {
	n := len(vs)
	g := make([][]float64, n)
	b := make([]float64, n)
	for i := range vs {
		g[i] = make([]float64, n)
		for j := range vs {
			g[i][j] = float64(dot32(vs[i], vs[j]))
		}
		g[i][i] += 1e-3 // ridge keeps near-duplicate chunks well-conditioned
		b[i] = float64(dot32(vs[i], q))
	}
	a := solve(g, b)
	for i := range a {
		if a[i] < 0 {
			a[i] = 0
		}
	}
	r := append([]float32(nil), q...)
	for i, v := range vs {
		ai := float32(a[i])
		for d := range r {
			r[d] -= ai * v[d]
		}
	}
	return r
}

// solve runs Gaussian elimination with partial pivoting on a small dense system.
func solve(a [][]float64, b []float64) []float64 {
	n := len(b)
	m := make([][]float64, n)
	for i := range a {
		m[i] = append(append([]float64(nil), a[i]...), b[i])
	}
	for c := 0; c < n; c++ {
		p := c
		for r := c + 1; r < n; r++ {
			if math.Abs(m[r][c]) > math.Abs(m[p][c]) {
				p = r
			}
		}
		m[c], m[p] = m[p], m[c]
		if math.Abs(m[c][c]) < 1e-12 {
			continue
		}
		for r := c + 1; r < n; r++ {
			f := m[r][c] / m[c][c]
			for k := c; k <= n; k++ {
				m[r][k] -= f * m[c][k]
			}
		}
	}
	x := make([]float64, n)
	for i := n - 1; i >= 0; i-- {
		if math.Abs(m[i][i]) < 1e-12 {
			continue
		}
		s := m[i][n]
		for k := i + 1; k < n; k++ {
			s -= m[i][k] * x[k]
		}
		x[i] = s / m[i][i]
	}
	return x
}

func dot32(a, b []float32) float32 {
	var s float32
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

func norm32(a []float32) float64 { return math.Sqrt(float64(dot32(a, a))) }

func unitVec(v []float32) []float32 {
	n := norm32(v)
	out := make([]float32, len(v))
	if n == 0 {
		return out
	}
	for i, x := range v {
		out[i] = x / float32(n)
	}
	return out
}

func tokenSet(c *cand) map[string]bool {
	if c.toks != nil {
		return c.toks
	}
	m := map[string]bool{}
	for _, t := range index.Tokenize(c.content) {
		if len(t) > 2 && !isStop(t) {
			m[t] = true
		}
	}
	c.toks = m
	return m
}

func jaccard(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for t := range a {
		if b[t] {
			inter++
		}
	}
	return float64(inter) / float64(len(a)+len(b)-inter)
}

func containsStr(xs []string, s string) bool {
	for _, x := range xs {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}
