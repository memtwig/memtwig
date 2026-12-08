package search

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/rerank"
)

// rerankDocChars truncates each candidate sent to the cross-encoder (~300 tokens).
const rerankDocChars = 1200

// applyRerank runs the confidence-gated cross-encoder stage on the fused scores
// (before status/recency post-ranking and MemPursuit). It returns a warning when the
// reranker is misconfigured or fails; the original ranking is always kept on error.
func applyRerank(ctx context.Context, cfg *config.Config, opts Options, query string, cands map[int64]*cand, hasDense bool) string {
	if opts.NoRerank || len(cands) < 2 {
		return ""
	}
	rr := opts.Reranker
	rcfg := config.RerankerConfig{}
	if cfg != nil {
		rcfg = cfg.Reranker
	}
	if rr == nil {
		if !rcfg.Enabled() {
			return ""
		}
		var err error
		if rr, err = rerank.New(rcfg); err != nil {
			return fmt.Sprintf("reranker disabled: %v", err)
		}
		if rr == nil {
			return ""
		}
	}

	list := make([]*cand, 0, len(cands))
	for _, c := range cands {
		if c.score > 0 {
			list = append(list, c)
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].score != list[j].score {
			return list[i].score > list[j].score
		}
		if list[i].rel != list[j].rel {
			return list[i].rel < list[j].rel
		}
		return list[i].id < list[j].id
	})
	if len(list) < 2 {
		return ""
	}
	top := list[0]
	gate := rerank.Gate{
		Candidates:  len(list),
		Top1:        top.score,
		Top2:        list[1].score,
		Top1Lexical: top.lexical,
		Top1Dense:   top.hasCos && top.sDense > 0,
		NoDense:     !hasDense,
		MarginSkip:  rcfg.EffectiveMarginSkip(),
	}
	if gate.ShouldSkip() {
		return ""
	}
	n := min(rcfg.EffectiveTopN(), len(list))
	head := list[:n]
	docs := make([]string, n)
	for i, c := range head {
		docs[i] = rerankDoc(c)
	}
	rctx, cancel := context.WithTimeout(ctx, time.Duration(rcfg.EffectiveTimeoutMS())*time.Millisecond)
	defer cancel()
	scores, err := rr.Rerank(rctx, query, docs)
	if err != nil || len(scores) != n {
		if err == nil {
			err = fmt.Errorf("%d scores for %d documents", len(scores), n)
		}
		return fmt.Sprintf("reranker unavailable (%v), keeping retrieval ranking", err)
	}
	s1 := top.score
	retrieval := make([]float64, n)
	for i, c := range head {
		retrieval[i] = c.score / s1
	}
	blended := rerank.Blend(retrieval, rerank.Normalize(scores))
	floor := s1
	for i, c := range head {
		c.score = blended[i] * s1
		floor = min(floor, c.score)
	}
	// The un-reranked tail must never jump above a reranked candidate.
	for _, c := range list[n:] {
		if c.score >= floor {
			c.score = floor * 0.999
		}
	}
	return ""
}

// rerankDoc renders a candidate as a structural header plus a truncated body.
func rerankDoc(c *cand) string {
	var sb strings.Builder
	sb.WriteString(c.rel)
	if c.title != "" {
		sb.WriteString(" | ")
		sb.WriteString(c.title)
	}
	if c.hpath != "" && c.hpath != c.title {
		sb.WriteString(" > ")
		sb.WriteString(c.hpath)
	}
	sb.WriteString("\n")
	body := strings.TrimSpace(c.content)
	if utf8.RuneCountInString(body) > rerankDocChars {
		r := []rune(body)
		body = string(r[:rerankDocChars])
	}
	sb.WriteString(body)
	return sb.String()
}
