package vecindex

import (
	"math"
	"math/rand"
	"sort"
	"testing"
)

func randUnit(rng *rand.Rand, d int) []float32 {
	v := make([]float32, d)
	for i := range v {
		v[i] = float32(rng.NormFloat64())
	}
	return unit(v)
}

// anisotropicCone mimics real sentence embeddings: a strong shared mean direction
// (all pairwise cosines high) plus noise with a decaying per-dimension spectrum.
func anisotropicCone(rng *rand.Rand, n, d int) [][]float32 {
	mean := randUnit(rng, d)
	out := make([][]float32, n)
	for i := range out {
		v := make([]float32, d)
		for j := range v {
			sd := 0.6 / math.Sqrt(1+float64(j)/8)
			v[j] = 0.9*mean[j]*float32(math.Sqrt(float64(d))) + float32(rng.NormFloat64()*sd*math.Sqrt(float64(d))/4)
		}
		out[i] = unit(v)
	}
	return out
}

func dot(a, b []float32) float32 {
	var s float32
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

func TestSQ8RoundTripAndSize(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	v := randUnit(rng, 1024)
	codes, scale := EncodeSQ8(v)
	blob := MarshalSQ8(codes, scale)
	if len(blob) != 1028 || SQ8Bytes(1024) != 1028 {
		t.Fatalf("SQ8 blob = %d bytes, want 1028", len(blob))
	}
	c2, s2, ok := UnmarshalSQ8(blob)
	if !ok || s2 != scale || len(c2) != 1024 {
		t.Fatal("unmarshal mismatch")
	}
	dec := DecodeSQ8(c2, s2)
	if cos := dot(dec, v) / float32(math.Sqrt(float64(dot(dec, dec)))); cos < 0.9999 {
		t.Fatalf("SQ8 cosine fidelity %.6f < 0.9999", cos)
	}
	q := randUnit(rng, 1024)
	if d := math.Abs(float64(DotSQ8(codes, scale, q) - dot(v, q))); d > 2e-3 {
		t.Fatalf("DotSQ8 error %.5f", d)
	}
	ratio := float64(1024*4) / float64(len(blob))
	if ratio < 3.98 {
		t.Fatalf("compression ratio %.3f < 3.98", ratio)
	}
}

func TestRotationOrthonormalAndPadding(t *testing.T) {
	for _, d := range []int{2, 100, 300, 768, 1024} {
		q, err := NewQuantizer(d, 42, nil)
		if err != nil {
			t.Fatal(err)
		}
		if q.PadDim < d || q.PadDim&(q.PadDim-1) != 0 || q.PadDim%64 != 0 {
			t.Fatalf("bad pad dim %d for %d", q.PadDim, d)
		}
		rng := rand.New(rand.NewSource(int64(d)))
		a, b := randUnit(rng, d), randUnit(rng, d)
		ra, rb := q.Rotate(a), q.Rotate(b)
		if math.Abs(float64(dot(ra, ra)-1)) > 1e-4 || math.Abs(float64(dot(ra, rb)-dot(a, b))) > 1e-4 {
			t.Fatalf("rotation not orthonormal at d=%d", d)
		}
	}
}

func TestRaBitQCodeSize1024(t *testing.T) {
	q, _ := NewQuantizer(1024, 7, nil)
	c := q.Encode(randUnit(rand.New(rand.NewSource(3)), 1024))
	if got := len(MarshalPlanes(c.Planes)) + 12; got != 524 {
		t.Fatalf("RaBitQ 4-bit code = %d bytes, want 524", got)
	}
	if UnmarshalPlanes(MarshalPlanes(c.Planes))[5] != c.Planes[5] {
		t.Fatal("plane round trip")
	}
}

func TestRaBitQEstimatorAccuracy(t *testing.T) {
	rng := rand.New(rand.NewSource(9))
	d := 768
	data := anisotropicCone(rng, 400, d)
	hp, err := Build(entriesOf(data), nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	q := anisotropicCone(rng, 1, d)[0]
	qq := hp.Q.NewQuery()
	qq.Prepare(q)
	var maxErr float64
	for r := 0; r < hp.N; r++ {
		est := qq.Score(hp.codes[r*hp.cw:(r+1)*hp.cw], hp.sumLvl[r], hp.invCorr[r])
		if e := math.Abs(float64(est - dot(hp.Vector(r), q))); e > maxErr {
			maxErr = e
		}
	}
	if maxErr > 0.03 {
		t.Fatalf("max |est - exact| = %.4f, want <= 0.03", maxErr)
	}
}

func entriesOf(data [][]float32) []Entry {
	es := make([]Entry, len(data))
	for i, v := range data {
		es[i] = Entry{ChunkID: int64(i + 1), DocID: int64(i/2 + 1), Vault: "v", Vec: v}
	}
	return es
}

func TestRaBitQ4BitRecallAt10OnAnisotropicCone(t *testing.T) {
	rng := rand.New(rand.NewSource(2026))
	const d, n, nq = 384, 4000, 40
	data := anisotropicCone(rng, n, d)
	hp, err := Build(entriesOf(data), nil, 99)
	if err != nil {
		t.Fatal(err)
	}
	// Queries: perturbed data points (realistic near-duplicate retrieval) from the same cone.
	var hits, total int
	for qi := 0; qi < nq; qi++ {
		base := data[rng.Intn(n)]
		noise := randUnit(rng, d)
		q := make([]float32, d)
		for i := range q {
			q[i] = base[i] + 0.15*noise[i]
		}
		q = unit(q)
		type sc struct {
			i int
			s float32
		}
		exact := make([]sc, n)
		for i := range data {
			exact[i] = sc{i, dot(data[i], q)}
		}
		sort.Slice(exact, func(a, b int) bool { return exact[a].s > exact[b].s })
		truth := map[int64]bool{}
		for _, e := range exact[:10] {
			truth[int64(e.i+1)] = true
		}
		cands := hp.Search(q, 50, nil)
		cands = hp.Rescore(q, cands)
		for _, c := range cands[:10] {
			if truth[c.ChunkID] {
				hits++
			}
		}
		total += 10
	}
	recall := float64(hits) / float64(total)
	t.Logf("Extended RaBitQ 4-bit + top-50 SQ8 rescore Recall@10 = %.4f", recall)
	if recall < 0.95 {
		t.Fatalf("Recall@10 = %.4f < 0.95", recall)
	}
}

func TestHotPlaneFiltersAndNoiseFloor(t *testing.T) {
	rng := rand.New(rand.NewSource(5))
	var es []Entry
	for i := 0; i < 120; i++ {
		v := "a"
		if i%2 == 1 {
			v = "b"
		}
		var fl uint8
		if i == 4 {
			fl = FlagSuperseded
		}
		es = append(es, Entry{ChunkID: int64(i + 1), DocID: int64(i + 1), Vault: v, Flags: fl, Vec: randUnit(rng, 64)})
	}
	es = append(es, Entry{ChunkID: 999, DocID: 999, Vault: "a", Vec: []float32{1, 2}}) // wrong dim, dropped
	hp, err := Build(es, nil, 3)
	if err != nil {
		t.Fatal(err)
	}
	if hp.N != 120 {
		t.Fatalf("N = %d, want 120", hp.N)
	}
	q := es[4].Vec
	f := &Filter{VaultAllowed: hp.VaultMask([]string{"a"}), ExcludeFlags: FlagSuperseded}
	for _, c := range hp.Search(q, 200, f) {
		if hp.Vaults[hp.VaultIdx[c.Row]] != "a" || c.ChunkID == 5 {
			t.Fatalf("filter leak: %+v", c)
		}
	}
	nf, ok := hp.NoiseFloor("a")
	mu, sigma, _ := hp.NoiseStats("a")
	if !ok || math.Abs(float64(nf-(mu+2*sigma))) > 1e-5 || nf <= 0 || nf > 0.6 {
		t.Fatalf("noise floor = %v ok=%v (mu=%v sigma=%v)", nf, ok, mu, sigma)
	}
	small, _ := Build(es[:10], nil, 3)
	if _, ok := small.NoiseFloor("a"); ok {
		t.Fatal("noise floor must need >= 50 chunks")
	}
	// Persisted codes are reused verbatim.
	c0 := hp.CodeOf(0)
	es2 := []Entry{{ChunkID: 1, DocID: 1, Vault: "a", SQ8: hp.sq8[:64], SQ8Scale: hp.scale[0], Code: &c0}}
	hp2, _ := Build(es2, hp.Q, 0)
	if hp2.Encoded != 0 {
		t.Fatal("persisted code should not be re-encoded")
	}
}

func TestSupportsMRL(t *testing.T) {
	cases := map[string]bool{
		"bge-m3": false, "@cf/baai/bge-m3": false, "BAAI/bge-m3": false,
		"@cf/qwen/qwen3-embedding-0.6b": true, "qwen3-embedding:4b": true,
		"@cf/google/embeddinggemma-2": true, "embeddinggemma": true,
		"text-embedding-3-small": true, "openai/text-embedding-3-large": true,
		"snowflake-arctic-embed-l-v2.0": true, "jina-embeddings-v3": true, "jina-embeddings-v4": true,
		"": false, "mystery-model": false, "text-embedding-ada-002": false,
	}
	for m, want := range cases {
		if got := SupportsMRL(m); got != want {
			t.Errorf("SupportsMRL(%q) = %v, want %v", m, got, want)
		}
	}
}

func BenchmarkHotPlaneSearch10K(b *testing.B) {
	rng := rand.New(rand.NewSource(1))
	data := anisotropicCone(rng, 10000, 1024)
	hp, _ := Build(entriesOf(data), nil, 1)
	q := data[17]
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		hp.Rescore(q, hp.Search(q, 100, nil))
	}
}
