package curator

import (
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// ForesightHeading introduces the time-bounded open-loops list inside an auto section.
const ForesightHeading = "### Open Loops / Foresight"

const (
	maxForesightItems    = 8
	maxForesightRunes    = 220
	maxForesightHorizonD = 120
)

// ForesightItem is one time-bounded open loop (EverMemOS-style foresight).
type ForesightItem struct {
	Text  string `json:"text"`
	Until string `json:"until"` // YYYY-MM-DD, inclusive
}

var (
	reUntil         = regexp.MustCompile(`(?i)\[\s*(?:until|fino al|scade)\s*:\s*(\d{4}-\d{2}-\d{2})\s*\]`)
	reForesightHead = regexp.MustCompile(`(?im)^#{2,4}\s*(?:open loops|foresight|open loops\s*/\s*foresight|cose aperte)\b.*$`)
)

// SplitForesight splits an auto section into its core text and the raw foresight block.
func SplitForesight(auto string) (core, foresight string) {
	loc := reForesightHead.FindStringIndex(auto)
	if loc == nil {
		return strings.TrimSpace(auto), ""
	}
	rest := auto[loc[1]:]
	// The foresight block runs until the next heading of the same or higher level.
	end := len(rest)
	if m := regexp.MustCompile(`(?m)^#{1,4}\s+\S`).FindStringIndex(rest); m != nil {
		end = m[0]
	}
	return strings.TrimSpace(auto[:loc[0]] + rest[end:]), strings.TrimSpace(rest[:end])
}

// ParseForesight extracts "- text [until: YYYY-MM-DD]" items from an auto section or any note text.
func ParseForesight(text string) []ForesightItem {
	var out []ForesightItem
	for _, line := range strings.Split(text, "\n") {
		m := reUntil.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		if _, err := time.Parse("2006-01-02", m[1]); err != nil {
			continue
		}
		t := strings.TrimSpace(reUntil.ReplaceAllString(line, ""))
		t = strings.TrimSpace(strings.TrimLeft(t, "-*+ "))
		if t == "" {
			continue
		}
		out = append(out, ForesightItem{Text: t, Until: m[1]})
	}
	return out
}

// PruneForesight drops expired (until < today) and malformed items.
func PruneForesight(items []ForesightItem, now time.Time) []ForesightItem {
	today := now.UTC().Format("2006-01-02")
	var out []ForesightItem
	for _, it := range items {
		if _, err := time.Parse("2006-01-02", it.Until); err != nil {
			continue
		}
		if it.Until < today {
			continue
		}
		out = append(out, it)
	}
	return out
}

// MergeForesight unions current and new items (new text wins on equal text), prunes expired
// ones, clamps horizons and keeps the soonest maxForesightItems.
func MergeForesight(current, incoming []ForesightItem, now time.Time) []ForesightItem {
	horizon := now.UTC().AddDate(0, 0, maxForesightHorizonD).Format("2006-01-02")
	seen := map[string]int{}
	var all []ForesightItem
	add := func(it ForesightItem) {
		it.Text = sanitizeForesightText(it.Text)
		it.Until = strings.TrimSpace(it.Until)
		if it.Text == "" {
			return
		}
		if _, err := time.Parse("2006-01-02", it.Until); err != nil {
			return
		}
		if it.Until > horizon {
			it.Until = horizon
		}
		k := strings.ToLower(it.Text)
		if i, ok := seen[k]; ok {
			all[i] = it
			return
		}
		seen[k] = len(all)
		all = append(all, it)
	}
	for _, it := range current {
		add(it)
	}
	for _, it := range incoming {
		add(it)
	}
	all = PruneForesight(all, now)
	sort.SliceStable(all, func(i, j int) bool { return all[i].Until < all[j].Until })
	if len(all) > maxForesightItems {
		all = all[:maxForesightItems]
	}
	return all
}

func sanitizeForesightText(s string) string {
	s = sanitizeAutoMarkdown(s)
	s = reUntil.ReplaceAllString(s, "")
	s = strings.Join(strings.Fields(strings.TrimLeft(strings.TrimSpace(s), "-*+ ")), " ")
	if utf8.RuneCountInString(s) > maxForesightRunes {
		s = strings.TrimSpace(truncateUTF8(s, maxForesightRunes))
	}
	return s
}

// RenderForesight renders items as "- text [until: YYYY-MM-DD]" lines.
func RenderForesight(items []ForesightItem) string {
	var b strings.Builder
	for _, it := range items {
		b.WriteString("- " + it.Text + " [until: " + it.Until + "]\n")
	}
	return strings.TrimSpace(b.String())
}

// ComposeAutoWithForesight renders core + foresight within maxChars, trimming the core
// first and dropping the furthest-out loops only when the core alone cannot fit.
func ComposeAutoWithForesight(core string, loops []ForesightItem, maxChars int) string {
	core = strings.TrimSpace(core)
	for {
		fs := RenderForesight(loops)
		out := core
		if fs != "" {
			if out != "" {
				out += "\n\n"
			}
			out += ForesightHeading + "\n" + fs
		}
		if maxChars <= 0 || len(out) <= maxChars {
			return strings.TrimSpace(out)
		}
		over := len(out) - maxChars
		if len(core) > over+40 {
			core = strings.TrimSpace(truncateUTF8(core, len(core)-over))
			continue
		}
		if len(loops) == 0 {
			return strings.TrimSpace(truncateUTF8(out, maxChars))
		}
		loops = loops[:len(loops)-1]
	}
}

// PruneExpiredForesightInAuto removes expired foresight items from an auto section
// deterministically (zero-LLM). It reports whether anything changed.
func PruneExpiredForesightInAuto(auto string, now time.Time) (string, bool) {
	core, fs := SplitForesight(auto)
	if fs == "" {
		return strings.TrimSpace(auto), false
	}
	loops := PruneForesight(ParseForesight(fs), now)
	out := ComposeAutoWithForesight(core, loops, 0)
	return out, out != strings.TrimSpace(auto)
}
