package curator

import "testing"

func TestCueAnchorsCoverEveryCue(t *testing.T) {
	for _, c := range changeCues {
		if len(cueAnchors[c.label]) == 0 {
			t.Fatalf("cue %q has no prefilter anchors: lineCues would never fire it", c.label)
		}
	}
}

func TestLineCuesAndNumbers(t *testing.T) {
	cases := map[string]string{
		"il checkout passa a stripe checkout":              "passa a",
		"product search moved from elasticsearch to meili": "moved",
		"certbot is no longer installed":                   "no longer",
		"lo stand-up è diventato asincrono":                "diventato",
		"tutti i domini migrati su cloudflare":             "migrato",
	}
	for line, want := range cases {
		got := lineCues(line)
		found := false
		for _, g := range got {
			found = found || g == want
		}
		if !found {
			t.Errorf("lineCues(%q) = %v, want %q", line, got, want)
		}
	}
	if c := lineCues("tariffa 40 euro l'ora per i progetti react"); len(c) != 0 {
		t.Errorf("hourly rate misread as a cue: %v", c)
	}
	nums := lineNumbers("Redis 7 sulla porta 6380 e memoria 2 GB dal 2026-11-03")
	vals := map[string]bool{}
	for _, n := range nums {
		vals[n.val] = true
	}
	if !vals["6380"] || !vals["2"] || vals["2026"] {
		t.Errorf("lineNumbers = %+v", nums)
	}
}
