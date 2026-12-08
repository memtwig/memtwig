package rerank

// RetrievalWeight is the QMD position-aware share kept by the first-stage retrieval
// score at 0-based rank i: ranks 1-3 trust retrieval (75/25), ranks 4-10 split 60/40,
// and the long tail (11+) leans on the cross-encoder (40/60).
func RetrievalWeight(rank int) float64 {
	switch {
	case rank < 3:
		return 0.75
	case rank < 10:
		return 0.60
	default:
		return 0.40
	}
}

// Blend combines retrieval scores (in rank order, already normalized to [0,1]) with
// reranker scores (aligned, normalized to [0,1]) using RetrievalWeight.
func Blend(retrieval, rerank []float64) []float64 {
	out := make([]float64, len(retrieval))
	for i, r := range retrieval {
		p := 0.0
		if i < len(rerank) {
			p = rerank[i]
		}
		w := RetrievalWeight(i)
		out[i] = w*r + (1-w)*p
	}
	return out
}

// Gate describes the first-stage ranking fed to the confidence gate.
type Gate struct {
	Candidates  int     // number of fused candidates
	Top1, Top2  float64 // fused scores of the two best candidates
	Top1Lexical bool    // top1 matched the BM25F channel
	Top1Dense   bool    // top1 matched the dense channel above its floor
	// NoDense marks a query without a dense channel (BM25-only install, embed failure):
	// dense confirmation is impossible there, so the lexical hit alone confirms top1.
	NoDense    bool
	MarginSkip float64 // config.RerankerConfig.EffectiveMarginSkip()
}

// ShouldSkip is the confidence-gated fast path: rerank only ambiguous queries.
// The margin is measured on scores normalized by top1 (so it is scale-free across
// convex-combination and RRF fusion) and requires top1 to be confirmed by both the
// lexical and the dense channel.
func (g Gate) ShouldSkip() bool {
	if g.Candidates < 2 {
		return true
	}
	if g.Top1 <= 0 {
		return false
	}
	margin := (g.Top1 - g.Top2) / g.Top1
	return margin >= g.MarginSkip && g.Top1Lexical && (g.Top1Dense || g.NoDense)
}
