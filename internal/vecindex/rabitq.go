package vecindex

import (
	"encoding/binary"
	"errors"
	"math"
	"math/bits"
)

const (
	// RaBitQBits is the number of bits per rotated coordinate (Extended RaBitQ).
	RaBitQBits = 4
	// RaBitQRounds is the number of randomized FWHT rounds composing the rotation.
	RaBitQRounds = 3
	// QueryBits is the number of bit-planes the rotated query is quantized to.
	QueryBits = 5

	levelMax = (1 << RaBitQBits) - 1 // 15: grid levels are odd integers in [-15, 15]
	queryMax = (1 << QueryBits) - 1  // 31
)

// NextPow2 returns the smallest power of two >= n (n <= 0 -> 1).
func NextPow2(n int) int {
	if n <= 1 {
		return 1
	}
	return 1 << bits.Len(uint(n-1))
}

// PaddedDim returns the rotation width used for dim: next power of two, at least 64
// so each bit-plane fills whole uint64 words.
func PaddedDim(dim int) int {
	p := NextPow2(dim)
	if p < 64 {
		p = 64
	}
	return p
}

// fwht runs an in-place unnormalized Fast Walsh-Hadamard Transform (len(x) power of two).
func fwht(x []float32) {
	n := len(x)
	for h := 1; h < n; h <<= 1 {
		for i := 0; i < n; i += h << 1 {
			for j := i; j < i+h; j++ {
				a, b := x[j], x[j+h]
				x[j], x[j+h] = a+b, a-b
			}
		}
	}
}

// splitmix64 is a tiny deterministic PRNG (no math/rand global state).
type splitmix64 uint64

func (s *splitmix64) next() uint64 {
	*s += 0x9E3779B97F4A7C15
	z := uint64(*s)
	z = (z ^ (z >> 30)) * 0xBF58476D1CE4E5B9
	z = (z ^ (z >> 27)) * 0x94D049BB133111EB
	return z ^ (z >> 31)
}

// Quantizer is a deterministic, centroid-centered Extended RaBitQ encoder.
// Its state is fully reproducible from (Dim, Seed, Centroid).
type Quantizer struct {
	Dim      int
	PadDim   int
	Seed     uint64
	Centroid []float32
	words    int
	signs    [RaBitQRounds][]float32
	norm     float32 // (1/sqrt(PadDim))^Rounds keeps the rotation orthonormal
}

// NewQuantizer builds a quantizer for dim-dimensional vectors. centroid may be nil (zero).
func NewQuantizer(dim int, seed uint64, centroid []float32) (*Quantizer, error) {
	if dim <= 0 {
		return nil, errors.New("vecindex: dimension must be positive")
	}
	if centroid != nil && len(centroid) != dim {
		return nil, errors.New("vecindex: centroid dimension mismatch")
	}
	pad := PaddedDim(dim)
	q := &Quantizer{Dim: dim, PadDim: pad, Seed: seed, words: pad / 64}
	q.Centroid = make([]float32, dim)
	copy(q.Centroid, centroid)
	rng := splitmix64(seed)
	for r := 0; r < RaBitQRounds; r++ {
		s := make([]float32, pad)
		var w uint64
		for i := 0; i < pad; i++ {
			if i%64 == 0 {
				w = rng.next()
			}
			if w&1 == 1 {
				s[i] = 1
			} else {
				s[i] = -1
			}
			w >>= 1
		}
		q.signs[r] = s
	}
	q.norm = float32(math.Pow(1/math.Sqrt(float64(pad)), RaBitQRounds))
	return q, nil
}

// Words returns the number of uint64 words per bit-plane.
func (q *Quantizer) Words() int { return q.words }

// CodeWords returns the number of uint64 words of one full code (all planes).
func (q *Quantizer) CodeWords() int { return q.words * RaBitQBits }

// CodeBytes is the serialized bit-plane size (excluding the 3 float32 factors).
func (q *Quantizer) CodeBytes() int { return q.CodeWords() * 8 }

// rotate writes R(x) (x zero-padded to PadDim) into dst (len PadDim).
func (q *Quantizer) rotate(dst, x []float32) {
	copy(dst, x)
	for i := len(x); i < len(dst); i++ {
		dst[i] = 0
	}
	for r := 0; r < RaBitQRounds; r++ {
		s := q.signs[r]
		for i := range dst {
			dst[i] *= s[i]
		}
		fwht(dst)
	}
	for i := range dst {
		dst[i] *= q.norm
	}
}

// Rotate returns the orthonormal rotation of x (padded to PadDim). Exposed for tests.
func (q *Quantizer) Rotate(x []float32) []float32 {
	out := make([]float32, q.PadDim)
	q.rotate(out, x)
	return out
}

// Code is one Extended RaBitQ encoded vector: MSB-first bit-planes plus the
// three float32 correction factors (4*D/8 + 12 bytes, i.e. 524 B at D=1024).
type Code struct {
	Planes  []uint64 // RaBitQBits planes x Words; plane 0 is the MSB (= 1-bit RaBitQ sign code)
	SqNorm  float32  // ||v - c||^2
	SumLvl  float32  // sum of odd grid levels l_i in [-15, 15]
	InvCorr float32  // ||o||^2 / <l, o>: rescales <l, q_rot> into an unbiased <o, q_rot>
}

// Encode quantizes v (len Dim) to a Code.
func (q *Quantizer) Encode(v []float32) Code {
	o := make([]float32, q.PadDim)
	tmp := make([]float32, q.Dim)
	for i := 0; i < q.Dim && i < len(v); i++ {
		tmp[i] = v[i] - q.Centroid[i]
	}
	q.rotate(o, tmp)
	planes := make([]uint64, q.CodeWords())
	return q.encodeRotated(o, planes)
}

func (q *Quantizer) encodeRotated(o []float32, planes []uint64) Code {
	var norm2, maxAbs float64
	for _, x := range o {
		norm2 += float64(x) * float64(x)
		if a := math.Abs(float64(x)); a > maxAbs {
			maxAbs = a
		}
	}
	for i := range planes {
		planes[i] = 0
	}
	if norm2 == 0 || maxAbs == 0 {
		// Degenerate (vector == centroid): contributes nothing beyond <c, q>.
		for i := 0; i < q.words; i++ {
			planes[i] = ^uint64(0) // c = 8 -> l = +1 everywhere
		}
		return Code{Planes: planes, SqNorm: 0, SumLvl: float32(q.PadDim), InvCorr: 0}
	}
	// Search the grid scale t maximizing cos(l(t), o) (Extended RaBitQ optimal rescaling).
	tMax := float64(levelMax) / maxAbs
	bestT, bestCos := tMax, -1.0
	for k := 6; k <= 48; k += 2 {
		t := tMax * float64(k) / 32
		var dot, ll float64
		for _, x := range o {
			l := float64(2*levelIndex(float64(x)*t) - levelMax)
			dot += l * float64(x)
			ll += l * l
		}
		if ll == 0 {
			continue
		}
		if c := dot / math.Sqrt(ll); c > bestCos {
			bestCos, bestT = c, t
		}
	}
	var dot, sumLvl float64
	for i, x := range o {
		c := levelIndex(float64(x) * bestT)
		l := float64(2*c - levelMax)
		dot += l * float64(x)
		sumLvl += l
		w, bit := i>>6, uint(i&63)
		for p := 0; p < RaBitQBits; p++ {
			if (c>>(RaBitQBits-1-p))&1 == 1 {
				planes[p*q.words+w] |= 1 << bit
			}
		}
	}
	inv := 0.0
	if dot != 0 {
		inv = norm2 / dot
	}
	return Code{Planes: planes, SqNorm: float32(norm2), SumLvl: float32(sumLvl), InvCorr: float32(inv)}
}

// levelIndex maps a scaled coordinate to its nearest odd grid level index c in [0, 15]
// (level l = 2c - 15).
func levelIndex(x float64) int {
	c := int(math.Floor((x + float64(levelMax) + 1) / 2))
	if c < 0 {
		return 0
	}
	if c > levelMax {
		return levelMax
	}
	return c
}

// MarshalPlanes serializes the bit-planes little-endian (4*D/8 bytes).
func MarshalPlanes(planes []uint64) []byte {
	b := make([]byte, len(planes)*8)
	for i, w := range planes {
		binary.LittleEndian.PutUint64(b[i*8:], w)
	}
	return b
}

// UnmarshalPlanes parses MarshalPlanes output.
func UnmarshalPlanes(b []byte) []uint64 {
	if len(b) == 0 || len(b)%8 != 0 {
		return nil
	}
	out := make([]uint64, len(b)/8)
	for i := range out {
		out[i] = binary.LittleEndian.Uint64(b[i*8:])
	}
	return out
}

// Query is a rotated, 5-bit quantized query ready for POPCNT scoring.
type Query struct {
	q      *Quantizer
	planes []uint64 // QueryBits planes x Words; plane j holds bit j (LSB first)
	lo     float32
	delta  float32
	sumQ   float32 // exact sum of rotated query coordinates
	cDot   float32 // <centroid, q>
	rot    []float32
}

// NewQuery allocates a reusable query buffer for this quantizer.
func (q *Quantizer) NewQuery() *Query {
	return &Query{q: q, planes: make([]uint64, QueryBits*q.words), rot: make([]float32, q.PadDim)}
}

// Prepare rotates and quantizes vec into the query buffer (no allocations).
func (qq *Query) Prepare(vec []float32) {
	q := qq.q
	n := q.Dim
	if len(vec) < n {
		n = len(vec)
	}
	var cDot float32
	for i := 0; i < n; i++ {
		cDot += q.Centroid[i] * vec[i]
	}
	qq.cDot = cDot
	q.rotate(qq.rot, vec[:n])
	lo, hi := qq.rot[0], qq.rot[0]
	var sum float32
	for _, x := range qq.rot {
		if x < lo {
			lo = x
		}
		if x > hi {
			hi = x
		}
		sum += x
	}
	qq.lo, qq.sumQ = lo, sum
	qq.delta = (hi - lo) / queryMax
	for i := range qq.planes {
		qq.planes[i] = 0
	}
	if qq.delta == 0 {
		return
	}
	inv := 1 / qq.delta
	for i, x := range qq.rot {
		v := int(math.Round(float64((x - lo) * inv)))
		if v < 0 {
			v = 0
		} else if v > queryMax {
			v = queryMax
		}
		w, bit := i>>6, uint(i&63)
		for j := 0; j < QueryBits; j++ {
			if (v>>j)&1 == 1 {
				qq.planes[j*q.words+w] |= 1 << bit
			}
		}
	}
}

// Score estimates <v, q> for an encoded data vector from its bit-planes and factors.
// It only uses AND + math/bits.OnesCount64 (4 data planes x 5 query planes).
func (qq *Query) Score(planes []uint64, sumLvl, invCorr float32) float32 {
	W := qq.q.words
	var acc uint64
	for p := 0; p < RaBitQBits; p++ {
		dp := planes[p*W : (p+1)*W]
		shiftData := uint(RaBitQBits - 1 - p)
		for j := 0; j < QueryBits; j++ {
			qp := qq.planes[j*W : (j+1)*W]
			var c int
			for w := 0; w < W; w++ {
				c += bits.OnesCount64(dp[w] & qp[w])
			}
			acc += uint64(c) << (shiftData + uint(j))
		}
	}
	sumC := (sumLvl + float32(levelMax*qq.q.PadDim)) / 2
	cq := qq.delta*float32(acc) + qq.lo*sumC // ~ <c_vec, q_rot>
	lq := 2*cq - float32(levelMax)*qq.sumQ   // ~ <l, q_rot>
	return qq.cDot + invCorr*lq
}

// EncodeSQ8Unit encodes the unit-normalized decoded form of an SQ8 vector, exactly
// matching the representation the HotPlane encodes in RAM.
func (q *Quantizer) EncodeSQ8Unit(codes []int8, scale float32) Code {
	return q.Encode(unit(DecodeSQ8(codes, scale)))
}
