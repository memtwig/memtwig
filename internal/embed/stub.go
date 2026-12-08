package embed

import (
	"context"
	"hash/fnv"
	"math"
	"strings"
	"unicode"
)

// StubDimensions matches bge-m3, the production cloud model, so stored vectors have the
// same size in staging and production.
const StubDimensions = 1024

// StubCosineThreshold is the cosine cut-off that fits stub vectors: related texts land
// around 0.3-0.6, unrelated ones near 0. Cloud search uses it when the provider is stub
// and no threshold is configured.
const StubCosineThreshold = 0.25

// stubProvider is a deterministic, offline embedder for staging and tests: words and
// their character trigrams are hashed into a fixed-size vector (feature hashing) and
// L2-normalised. Texts sharing words or word fragments get a high cosine; unrelated
// texts stay near 0. No network, no keys. Not a semantic model.
type stubProvider struct{}

func (stubProvider) Name() string { return "stub" }

func (stubProvider) Embed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, t := range texts {
		out[i] = stubVector(t)
	}
	return out, nil
}

func stubVector(text string) []float32 {
	v := make([]float64, StubDimensions)
	add := func(feature string, weight float64) {
		h := fnv.New64a()
		_, _ = h.Write([]byte(feature))
		sum := h.Sum64()
		idx := int(sum % StubDimensions)
		if sum>>63 == 1 {
			weight = -weight
		}
		v[idx] += weight
	}
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	for _, w := range words {
		add("w:"+w, 1)
		padded := []rune("^" + w + "$")
		for j := 0; j+3 <= len(padded); j++ {
			add("g:"+string(padded[j:j+3]), 0.5)
		}
	}
	var norm float64
	for _, x := range v {
		norm += x * x
	}
	res := make([]float32, StubDimensions)
	if norm == 0 {
		return res
	}
	norm = math.Sqrt(norm)
	for i, x := range v {
		res[i] = float32(x / norm)
	}
	return res
}
