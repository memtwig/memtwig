package search

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/memtwig/memtwig/internal/index"
)

// queryTerms is the lexical analysis of a query.
type queryTerms struct {
	phrases []string // quoted phrases, verbatim (lowercased)
	terms   []string // distinct content tokens (elisions stripped, stopwords removed)
	raw     []string // all tokens incl. stopwords (for entity matching)
	ident   bool     // looks like an identifier / path / exact lookup
	words   int      // natural-language word count
}

var (
	reQuoted   = regexp.MustCompile(`"([^"]{2,})"|“([^”]{2,})”`)
	reIdentish = regexp.MustCompile(`[/\\]|\.md\b|\w_\w|\b\d+\.\d+(?:\.\d+)?\b|\b(?:[0-9a-f]{7,40})\b|\b\d{1,3}(?:\.\d{1,3}){3}\b|\b[A-Z]{2,}[-_]?\d+\b|\b[a-z]+[A-Z][a-zA-Z]+\b|:\d{2,5}\b`)
	// ftsUnsafe strips characters that are FTS5 syntax.
	ftsUnsafe = strings.NewReplacer(`"`, ``, `*`, ``, `^`, ``, `:`, ` `, `(`, ` `, `)`, ` `, `{`, ` `, `}`, ` `, `+`, ` `)
	// queryStop adds conversational filler verbs to the shared IT+EN stopwords.
	queryStop = map[string]bool{
		"devo": true, "devi": true, "fammi": true, "dimmi": true, "spiega": true, "please": true, "ricordi": true,
		"ricorda": true, "remember": true, "tell": true, "know": true, "sai": true, "sapere": true, "mostra": true,
		"show": true, "find": true, "trova": true, "cerca": true, "search": true, "adesso": true, "ora": true,
		// quantity question words ("how many", "how much", "quanti") carry no topic
		"many": true, "much": true, "quanti": true, "quante": true, "quanto": true, "quanta": true,
	}
)

func isStop(w string) bool { return index.Stopwords[w] || queryStop[w] }

func analyzeQuery(q string) queryTerms {
	var qt queryTerms
	rest := q
	for _, m := range reQuoted.FindAllStringSubmatch(q, -1) {
		p := strings.TrimSpace(strings.ToLower(m[1] + m[2]))
		if p = strings.TrimSpace(ftsUnsafe.Replace(p)); p != "" {
			qt.phrases = append(qt.phrases, p)
		}
		rest = strings.Replace(rest, m[0], " ", 1)
	}
	qt.ident = reIdentish.MatchString(q) || len(qt.phrases) > 0
	seen := map[string]bool{}
	for _, tok := range index.Tokenize(rest) {
		qt.raw = append(qt.raw, tok)
		if len([]rune(tok)) < 2 || isStop(tok) || seen[tok] {
			continue
		}
		seen[tok] = true
		qt.terms = append(qt.terms, tok)
	}
	// Identifier parts (getUserID -> get, user, id) are already emitted by Tokenize;
	// drop parts that are pure stopwords but keep the whole identifier.
	qt.words = len(strings.FieldsFunc(q, func(r rune) bool { return unicode.IsSpace(r) }))
	return qt
}

// alpha returns the dense weight of the calibrated convex combination.
func (qt queryTerms) alpha() float64 {
	switch {
	case qt.ident:
		return 0.35
	case qt.words >= 7:
		return 0.78
	default:
		return 0.60
	}
}

// termGroup builds an FTS5 OR-group for one query term: exact (or prefix for long
// terms) plus its IT/EN Snowball stems on the stems column.
func termGroup(t string) string {
	clean := strings.TrimSpace(ftsUnsafe.Replace(t))
	if clean == "" {
		return ""
	}
	parts := []string{}
	if len([]rune(clean)) >= 5 && !strings.ContainsAny(clean, "_-. ") {
		parts = append(parts, `"`+clean+`"*`)
	} else {
		parts = append(parts, `"`+clean+`"`)
	}
	for _, st := range index.WordStems(clean) {
		if st != "" {
			parts = append(parts, `stems:"`+st+`"`)
		}
	}
	if len(parts) == 1 {
		return parts[0]
	}
	return "(" + strings.Join(parts, " OR ") + ")"
}

// ftsExprs returns the strict AND expression and the relaxed OR expression.
func (qt queryTerms) ftsExprs() (string, string, int) {
	var groups []string
	for _, p := range qt.phrases {
		groups = append(groups, `"`+p+`"`)
	}
	for _, t := range qt.terms {
		if g := termGroup(t); g != "" {
			groups = append(groups, g)
		}
	}
	if len(groups) == 0 {
		return "", "", 0
	}
	return strings.Join(groups, " AND "), strings.Join(groups, " OR "), len(groups)
}

// nearExpr returns a NEAR proximity expression for 2-4 plain terms ("" otherwise).
func (qt queryTerms) nearExpr() string {
	if len(qt.phrases) > 0 || len(qt.terms) < 2 || len(qt.terms) > 4 {
		return ""
	}
	var ps []string
	for _, t := range qt.terms {
		c := strings.TrimSpace(ftsUnsafe.Replace(t))
		if c == "" || strings.ContainsAny(c, "_-. ") {
			return ""
		}
		ps = append(ps, `"`+c+`"`)
	}
	return "NEAR(" + strings.Join(ps, " ") + ", 12)"
}

// coverage is the fraction of query terms (or their stems) present in text.
func (qt queryTerms) coverage(text, stems string) float64 {
	n := len(qt.terms) + len(qt.phrases)
	if n == 0 {
		return 0
	}
	low := strings.ToLower(text)
	stemSet := map[string]bool{}
	for _, s := range strings.Fields(stems) {
		stemSet[s] = true
	}
	hit := 0
	for _, p := range qt.phrases {
		if strings.Contains(low, p) {
			hit++
		}
	}
	for _, t := range qt.terms {
		if strings.Contains(low, t) {
			hit++
			continue
		}
		for _, st := range index.WordStems(t) {
			if stemSet[st] {
				hit++
				break
			}
		}
	}
	return float64(hit) / float64(n)
}
