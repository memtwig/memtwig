package upgrade

import "testing"

func TestVersionAtMostComparesEveryPart(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"1.7.9", "1.7.10", true},
		{"1.7.10", "1.7.9", false},
		{"1.7.0", "1.7.1", true},
		{"1.7.1", "1.7.1", true},
		{"1.8.0", "1.7.99", false},
		{"1.7", "1.7.0", true},
		{"1.10.0", "1.9.9", false},
	}
	for _, c := range cases {
		if got := versionAtMost(c.a, c.b); got != c.want {
			t.Errorf("versionAtMost(%q, %q) = %t, want %t", c.a, c.b, got, c.want)
		}
	}
}
