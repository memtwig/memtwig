package vecindex

import (
	"math"
	"testing"
)

func TestEncodeSQ8HandlesNaNAndInf(t *testing.T) {
	v := []float32{float32(math.NaN()), float32(math.Inf(1)), 1.0, -0.5}
	codes, scale := EncodeSQ8(v)
	if math.IsNaN(float64(scale)) || math.IsInf(float64(scale), 0) || scale <= 0 {
		t.Fatalf("expected finite positive scale, got %v", scale)
	}
	if codes[0] != 0 || codes[1] != 0 {
		t.Fatalf("expected NaN/Inf slots to encode as 0, got %+v", codes)
	}
}
