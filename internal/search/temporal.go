package search

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// TimeIntent is the deterministic bilingual (IT + EN) temporal reading of a query.
type TimeIntent struct {
	Since, Until string   // [Since, Until) YYYY-MM-DD; empty when no time expression
	Historical   bool     // query asks about the past / archive: include cold partition, flatten status
	BoostFolders []string // folder prefixes to boost (decisions/, persona/)
}

var (
	monthNames = map[string]int{
		"gennaio": 1, "febbraio": 2, "marzo": 3, "aprile": 4, "maggio": 5, "giugno": 6, "luglio": 7,
		"agosto": 8, "settembre": 9, "ottobre": 10, "novembre": 11, "dicembre": 12,
		"january": 1, "february": 2, "march": 3, "april": 4, "may": 5, "june": 6, "july": 7,
		"august": 8, "september": 9, "october": 10, "november": 11, "december": 12,
	}
	reMonthWord  = regexp.MustCompile(`(?i)\b(in|a|di|del|nel|during|of|since|da|dal|durante)?\s*(gennaio|febbraio|marzo|aprile|maggio|giugno|luglio|agosto|settembre|ottobre|novembre|dicembre|january|february|march|april|june|july|august|september|october|november|december)\b(?:\s+(\d{4}))?`)
	reMayEN      = regexp.MustCompile(`(?i)\b(in|during|since|of)\s+may\b(?:\s+(\d{4}))?`)
	reISODay     = regexp.MustCompile(`\b(\d{4})-(\d{2})-(\d{2})\b`)
	reISOMonth   = regexp.MustCompile(`\b(\d{4})-(\d{2})\b`)
	reHistorical = regexp.MustCompile(`(?i)\b(?:archivio|archiviat[oaie]|archive[ds]?|storico|storica|storia|history|historical|chius[oaie]|closed|previous(?:ly)?|precedente|precedenti|vecchi[oa]?|old|superat[oaie]|superseded|obsolet[oaie]|used\s+to|una\s+volta|in\s+passato|in\s+the\s+past|formerly|before\s+that)\b`)
	reYear       = regexp.MustCompile(`(?i)\b(nel|del|dal|durante|in|during|since|of)\s+((?:19|20)\d{2})\b`)
	reRetired    = regexp.MustCompile(`(?i)\b(?:dismess[oaie]|dismission[ei]|dismettere|abbandonat[oaie]|decommission(?:ed|ing)?|retired|deprecated|deprecat[oaie])\b`)
	reDecision   = regexp.MustCompile(`(?i)\b(?:decision[ie]?|decis[oaie]|decidere|decided|decisions?|scelt[oaie]|abbiamo\s+scelto|chose|choice|why\s+did\s+we|perch[eé]\s+abbiamo)\b`)
	rePreference = regexp.MustCompile(`(?i)\b(?:preferisc[oei]|preferenz[ae]|preferit[oaie]|stile|tono|style|tone|prefer(?:s|red|ence|ences)?|like\s+it|come\s+vuole|come\s+voglio|my\s+way)\b`)
)

func monthRange(y, m int) (string, string) {
	start := time.Date(y, time.Month(m), 1, 0, 0, 0, 0, time.UTC)
	return day(start), day(start.AddDate(0, 1, 0))
}

// ParseTemporal extracts a time window and intent flags from a query.
func ParseTemporal(q string, now time.Time) TimeIntent {
	low := strings.ToLower(q)
	ti := TimeIntent{}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	set := func(a, b time.Time) { ti.Since, ti.Until = day(a), day(b) }
	weekday := (int(today.Weekday()) + 6) % 7 // Monday = 0
	monday := today.AddDate(0, 0, -weekday)
	switch {
	case containsAny(low, "l'altro ieri", "altro ieri", "day before yesterday"):
		set(today.AddDate(0, 0, -2), today.AddDate(0, 0, -1))
	case containsWord(low, "ieri") || containsWord(low, "yesterday"):
		set(today.AddDate(0, 0, -1), today)
	case containsWord(low, "oggi") || containsWord(low, "today") || containsAny(low, "stamattina", "this morning", "stasera", "tonight"):
		set(today, today.AddDate(0, 0, 1))
	case containsAny(low, "settimana scorsa", "scorsa settimana", "last week", "previous week", "la settimana passata"):
		set(monday.AddDate(0, 0, -7), monday)
	case containsAny(low, "questa settimana", "this week", "in settimana"):
		set(monday, today.AddDate(0, 0, 1))
	case containsAny(low, "mese scorso", "scorso mese", "last month", "previous month", "il mese passato"):
		pm := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -1, 0)
		ti.Since, ti.Until = monthRange(pm.Year(), int(pm.Month()))
	case containsAny(low, "questo mese", "this month"):
		ti.Since, ti.Until = monthRange(today.Year(), int(today.Month()))
	case containsAny(low, "anno scorso", "scorso anno", "last year", "previous year"):
		set(time.Date(today.Year()-1, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(today.Year(), 1, 1, 0, 0, 0, 0, time.UTC))
		ti.Historical = true
	}
	if ti.Since == "" {
		if m := reISODay.FindStringSubmatch(q); m != nil {
			if t, err := time.Parse("2006-01-02", m[0]); err == nil {
				set(t, t.AddDate(0, 0, 1))
				ti.Historical = t.Before(today.AddDate(0, 0, -1))
			}
		} else if m := reISOMonth.FindStringSubmatch(q); m != nil {
			y, _ := strconv.Atoi(m[1])
			mo, _ := strconv.Atoi(m[2])
			if mo >= 1 && mo <= 12 && y > 1900 {
				ti.Since, ti.Until = monthRange(y, mo)
				ti.Historical = ti.Until <= day(time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC))
			}
		} else if m := reMonthWord.FindStringSubmatch(low); m != nil {
			ti.setMonth(monthNames[m[2]], m[3], isOpenSincePrep(m[1]), today)
		} else if m := reMayEN.FindStringSubmatch(low); m != nil {
			ti.setMonth(5, m[2], isOpenSincePrep(m[1]), today)
		} else if m := reYear.FindStringSubmatch(low); m != nil {
			y, _ := strconv.Atoi(m[2])
			if isOpenSincePrep(m[1]) {
				if y <= today.Year() {
					ti.Since = day(time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC))
				}
			} else if y < today.Year() {
				// "nel 2025" / "in 2024": a whole past year is a question about that period.
				set(time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(y+1, 1, 1, 0, 0, 0, 0, time.UTC))
				ti.Historical = true
			}
		}
	}
	if reHistorical.MatchString(low) || reRetired.MatchString(low) {
		ti.Historical = true
	}
	if reDecision.MatchString(low) {
		ti.BoostFolders = append(ti.BoostFolders, "decisions/", "decisioni/")
	}
	if rePreference.MatchString(low) {
		ti.BoostFolders = append(ti.BoostFolders, "persona/", "SOUL.md")
	}
	return ti
}

func isOpenSincePrep(prep string) bool {
	switch strings.ToLower(strings.TrimSpace(prep)) {
	case "since", "da", "dal":
		return true
	}
	return false
}

func (ti *TimeIntent) setMonth(mo int, yearStr string, openSince bool, today time.Time) {
	y := today.Year()
	if yearStr != "" {
		y, _ = strconv.Atoi(yearStr)
	} else if mo > int(today.Month()) {
		y--
	}
	start, end := monthRange(y, mo)
	ti.Since = start
	if openSince {
		ti.Until = ""
		return
	}
	ti.Until = end
	// Only strictly past months trigger historical mode (never future dates like "gennaio 2027").
	if y < today.Year() || (y == today.Year() && mo < int(today.Month())) {
		ti.Historical = true
	}
}

func containsAny(s string, subs ...string) bool {
	for _, x := range subs {
		if strings.Contains(s, x) {
			return true
		}
	}
	return false
}

var reWordBoundary = func() map[string]*regexp.Regexp {
	m := map[string]*regexp.Regexp{}
	for _, w := range []string{"ieri", "yesterday", "oggi", "today"} {
		m[w] = regexp.MustCompile(`\b` + w + `\b`)
	}
	return m
}()

func containsWord(s, w string) bool {
	if re, ok := reWordBoundary[w]; ok {
		return re.MatchString(s)
	}
	return strings.Contains(s, w)
}
