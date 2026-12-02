package embed

import (
	"context"
	"math"
	"testing"

	"github.com/memtwig/memtwig/internal/config"
)

func cosine(a, b []float32) float64 {
	var dot float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
	}
	return dot
}

func TestStubProviderDeterministicAndRelevant(t *testing.T) {
	p := New(config.EmbeddingsConfig{Provider: "stub"})
	if p.Name() != "stub" {
		t.Fatalf("name %s", p.Name())
	}
	vecs, err := p.Embed(context.Background(), []string{
		"kangaroos hopping",
		"# Kangaroo\n\nThe kangaroo hops around Australia.",
		"# Taxes\n\nFile the yearly return before June.",
		"kangaroos hopping",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(vecs[0]) != StubDimensions {
		t.Fatalf("dim %d", len(vecs[0]))
	}
	var n float64
	for _, x := range vecs[0] {
		n += float64(x) * float64(x)
	}
	if math.Abs(n-1) > 1e-5 {
		t.Fatalf("not normalised: %f", n)
	}
	if cosine(vecs[0], vecs[3]) < 0.9999 {
		t.Fatal("not deterministic")
	}
	rel, unrel := cosine(vecs[0], vecs[1]), cosine(vecs[0], vecs[2])
	t.Logf("cos relevant=%.3f unrelated=%.3f", rel, unrel)
	if rel < StubCosineThreshold || unrel >= StubCosineThreshold/2 {
		t.Fatalf("stub must separate related (%.3f) from unrelated (%.3f) around %.2f", rel, unrel, StubCosineThreshold)
	}
}
