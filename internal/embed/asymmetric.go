package embed

import (
	"context"
	"errors"
	"strings"

	"github.com/memtwig/memtwig/internal/vecindex"
)

// EmbedDoc is one document to embed asymmetrically (title + contextualized text).
type EmbedDoc struct {
	Title string
	Text  string
}

// AsymmetricProvider is implemented by providers whose models use different
// prompts/fields for documents and queries (Qwen3-Embedding, EmbeddingGemma).
// Callers should prefer it via the EmbedDocuments / EmbedQuery helpers.
type AsymmetricProvider interface {
	Provider
	EmbedDocuments(ctx context.Context, docs []EmbedDoc) ([][]float32, error)
	EmbedQuery(ctx context.Context, query string) ([]float32, error)
}

// EmbedDocuments embeds docs with p's native document format, falling back to
// Provider.Embed over the doc texts.
func EmbedDocuments(ctx context.Context, p Provider, docs []EmbedDoc) ([][]float32, error) {
	if ap, ok := p.(AsymmetricProvider); ok {
		return ap.EmbedDocuments(ctx, docs)
	}
	texts := make([]string, len(docs))
	for i, d := range docs {
		texts[i] = d.Text
	}
	return p.Embed(ctx, texts)
}

// EmbedQuery embeds a search query with p's native query format, falling back
// to Provider.Embed.
func EmbedQuery(ctx context.Context, p Provider, query string) ([]float32, error) {
	if ap, ok := p.(AsymmetricProvider); ok {
		return ap.EmbedQuery(ctx, query)
	}
	vecs, err := p.Embed(ctx, []string{query})
	if err != nil {
		return nil, err
	}
	if len(vecs) == 0 {
		return nil, errors.New("embed: provider returned no vector")
	}
	return vecs[0], nil
}

// Signature identifies an embedding space: vectors with different signatures are
// never mixed (it keys the content-addressed embedding cache).
func Signature(provider, model string, dims int) string {
	return strings.ToLower(strings.TrimSpace(provider)) + "|" + strings.TrimSpace(model) + "|" + itoa(dims)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

func supportsMRL(model string) bool { return vecindex.SupportsMRL(model) }

// truncateMRL keeps the first dims coordinates of v when the model is Matryoshka
// trained (never for bge-m3 & co). model == "mrl" forces truncation.
func truncateMRL(v []float32, dims int, model string) []float32 {
	if dims <= 0 || len(v) <= dims {
		return v
	}
	if model != "mrl" && !supportsMRL(model) {
		return v
	}
	return v[:dims]
}
