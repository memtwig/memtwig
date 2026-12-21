// Package vecindex holds memtwig's pure-Go (zero CGO, zero SIMD intrinsics) vector
// quantizers and the in-RAM copy-on-write hot plane used by hybrid search:
//
//   - SQ8: symmetric int8 scalar quantization with one float32 scale (D+4 bytes,
//     ~3.98x smaller than float32 at D=1024) used for exact rescoring and storage.
//   - Extended RaBitQ (arXiv:2409.09913), 4 bits per dimension, centroid-centered,
//     rotated by a 3-round randomized Fast Walsh-Hadamard Transform, stored as
//     MSB-first bit-planes and scored against a 5-plane quantized query with
//     math/bits.OnesCount64 only (no LUT).
//   - HotPlane: contiguous codes + metadata arrays for zero-SQL pre-filtering and
//     top-K candidate generation, plus an empirical per-vault cosine noise floor.
package vecindex

import (
	"encoding/binary"
	"math"
)

// SQ8Bytes is the serialized size of one SQ8 vector (int8 codes + float32 scale).
func SQ8Bytes(dim int) int { return dim + 4 }

// EncodeSQ8 quantizes v symmetrically to int8 with scale = max|v_i| / 127.
func EncodeSQ8(v []float32) ([]int8, float32) {
	codes := make([]int8, len(v))
	scale := EncodeSQ8Into(codes, v)
	return codes, scale
}

// EncodeSQ8Into writes SQ8 codes for v into dst (len(dst) >= len(v)) and returns the scale.
func EncodeSQ8Into(dst []int8, v []float32) float32 {
	var maxAbs float32
	for _, x := range v {
		f := float64(x)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			continue
		}
		if a := float32(math.Abs(f)); a > maxAbs {
			maxAbs = a
		}
	}
	scale := maxAbs / 127
	if maxAbs == 0 || scale == 0 || math.IsInf(float64(1/scale), 0) {
		for i := range v {
			dst[i] = 0
		}
		return 0
	}
	inv := float64(1) / float64(scale)
	for i, x := range v {
		f := float64(x)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			dst[i] = 0
			continue
		}
		q := math.Round(f * inv)
		if q > 127 {
			q = 127
		} else if q < -127 {
			q = -127
		}
		dst[i] = int8(q)
	}
	return scale
}

// DecodeSQ8 reconstructs the float32 vector from SQ8 codes.
func DecodeSQ8(codes []int8, scale float32) []float32 {
	out := make([]float32, len(codes))
	for i, c := range codes {
		out[i] = float32(c) * scale
	}
	return out
}

// DotSQ8 returns <decode(codes, scale), q> (asymmetric: float32 query, int8 data).
func DotSQ8(codes []int8, scale float32, q []float32) float32 {
	n := len(codes)
	if len(q) < n {
		n = len(q)
	}
	var s0, s1, s2, s3 float32
	i := 0
	for ; i+4 <= n; i += 4 {
		s0 += float32(codes[i]) * q[i]
		s1 += float32(codes[i+1]) * q[i+1]
		s2 += float32(codes[i+2]) * q[i+2]
		s3 += float32(codes[i+3]) * q[i+3]
	}
	for ; i < n; i++ {
		s0 += float32(codes[i]) * q[i]
	}
	return (s0 + s1 + s2 + s3) * scale
}

// NormSQ8 returns the L2 norm of the decoded SQ8 vector.
func NormSQ8(codes []int8, scale float32) float32 {
	var s int64
	for _, c := range codes {
		s += int64(c) * int64(c)
	}
	return float32(math.Sqrt(float64(s))) * scale
}

// MarshalSQ8 serializes codes followed by the little-endian float32 scale (D+4 bytes).
func MarshalSQ8(codes []int8, scale float32) []byte {
	b := make([]byte, len(codes)+4)
	for i, c := range codes {
		b[i] = byte(c)
	}
	binary.LittleEndian.PutUint32(b[len(codes):], math.Float32bits(scale))
	return b
}

// UnmarshalSQ8 parses a MarshalSQ8 blob.
func UnmarshalSQ8(b []byte) ([]int8, float32, bool) {
	if len(b) < 5 {
		return nil, 0, false
	}
	n := len(b) - 4
	codes := make([]int8, n)
	for i := 0; i < n; i++ {
		codes[i] = int8(b[i])
	}
	return codes, math.Float32frombits(binary.LittleEndian.Uint32(b[n:])), true
}

// CodesToBytes reinterprets int8 codes as raw bytes (for the emb_sq8 column).
func CodesToBytes(codes []int8) []byte {
	b := make([]byte, len(codes))
	for i, c := range codes {
		b[i] = byte(c)
	}
	return b
}

// BytesToCodes reinterprets raw bytes as int8 codes.
func BytesToCodes(b []byte) []int8 {
	c := make([]int8, len(b))
	for i, x := range b {
		c[i] = int8(x)
	}
	return c
}
