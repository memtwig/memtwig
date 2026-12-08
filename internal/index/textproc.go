package index

import (
	"regexp"
	"strings"
	"unicode"

	snowball "github.com/blevesearch/snowballstem"
	"github.com/blevesearch/snowballstem/english"
	"github.com/blevesearch/snowballstem/italian"
)

// reElision strips Italian (and French-style) apostrophe elisions so "dell'api",
// "nell'indice", "l'utente", "quest'anno", "un'altra" yield "api", "indice", ...
var reElision = regexp.MustCompile(`(?i)\b(?:l|un|dell|nell|all|dall|sull|coll|pell|quest|quell|bell|sant|tutt|cent|c|d|s|m|t|v|n|gl)['’]`)

var reToken = regexp.MustCompile(`[\p{L}\p{N}]+(?:[_.-][\p{L}\p{N}]+)*`)

// Stopwords is the bilingual IT + EN stopword list used for query analysis and
// stem extraction (~200 words).
var Stopwords = buildStopwords(`
il lo la i gli le un uno una di a da in con su per tra fra e ed o od ma se che chi cui non
del dello della dei degli delle al allo alla ai agli alle dal dallo dalla dai dagli dalle
nel nello nella nei negli nelle sul sullo sulla sui sugli sulle col coi come dove quando quanto
quale quali questo questa questi queste quello quella quelli quelle sono sei siamo siete era
erano essere stato stata stati state ho hai ha abbiamo avete hanno avere anche ancora gia già
piu più molto poco tutto tutti tutte ogni mio mia miei mie tuo tua suo sua nostro nostra vostro
loro me te lui lei noi voi ci vi si ne c d l s m t v n po qui qua li là cosa perche perché
oppure quindi allora poi pure nemmeno neanche mai sempre solo cioe cioè ecco tipo
the a an and or but if of to in on at by for with from as is are was were be been being am
this that these those it its it's i me my we our you your he him his she her they them their
what which who whom whose when where why how all any both each few more most other some such
no nor not only own same so than too very can will just should now do does did doing have has
had having into about against between through during before after above below up down out off
over under again further then once here there would could also may might must shall let lets
`)

func buildStopwords(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

// StripElisions removes Italian apostrophe elision prefixes.
func StripElisions(s string) string {
	return reElision.ReplaceAllString(s, "")
}

// Tokenize lowercases s, strips elisions and returns word tokens. Identifiers
// like camelCase, snake_case, kebab-case and dotted.names are kept whole AND
// split into their parts. Stopwords are kept (callers filter as needed).
func Tokenize(s string) []string {
	s = StripElisions(s)
	var out []string
	for _, raw := range reToken.FindAllString(s, -1) {
		parts := splitIdentifier(raw)
		low := strings.ToLower(raw)
		if len(parts) > 1 {
			out = append(out, low)
			for _, p := range parts {
				out = append(out, strings.ToLower(p))
			}
			continue
		}
		out = append(out, low)
	}
	return out
}

// splitIdentifier splits snake_case / kebab-case / dotted / camelCase identifiers.
func splitIdentifier(s string) []string {
	var parts []string
	for _, seg := range strings.FieldsFunc(s, func(r rune) bool { return r == '_' || r == '-' || r == '.' }) {
		parts = append(parts, splitCamel(seg)...)
	}
	if len(parts) <= 1 {
		return []string{s}
	}
	return parts
}

func splitCamel(s string) []string {
	rs := []rune(s)
	var parts []string
	start := 0
	for i := 1; i < len(rs); i++ {
		prev, cur := rs[i-1], rs[i]
		boundary := unicode.IsLower(prev) && unicode.IsUpper(cur) ||
			unicode.IsLetter(prev) && unicode.IsDigit(cur) ||
			unicode.IsDigit(prev) && unicode.IsLetter(cur) ||
			(i+1 < len(rs) && unicode.IsUpper(prev) && unicode.IsUpper(cur) && unicode.IsLower(rs[i+1]))
		if boundary {
			parts = append(parts, string(rs[start:i]))
			start = i
		}
	}
	parts = append(parts, string(rs[start:]))
	return parts
}

// StemIT returns the Italian Snowball stem of a lowercase word.
func StemIT(w string) string {
	env := snowball.NewEnv(w)
	italian.Stem(env)
	return env.Current()
}

// StemEN returns the English (Porter2) Snowball stem of a lowercase word.
func StemEN(w string) string {
	env := snowball.NewEnv(w)
	english.Stem(env)
	return env.Current()
}

// WordStems returns the distinct IT and EN stems of one token (stopwords and
// 1-char tokens yield nothing; numbers are returned as-is).
func WordStems(tok string) []string {
	if len([]rune(tok)) < 2 || Stopwords[tok] {
		return nil
	}
	if isNumeric(tok) {
		return []string{tok}
	}
	it, en := StemIT(tok), StemEN(tok)
	if it == en {
		return []string{it}
	}
	return []string{it, en}
}

func isNumeric(s string) bool {
	for _, r := range s {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return s != ""
}

// StemText analyzes text into a space-separated list of distinct IT + EN stems
// (insertion order), stored in chunks.stems for the BM25F stems column.
func StemText(text string) string {
	seen := map[string]bool{}
	var out []string
	for _, tok := range Tokenize(text) {
		for _, st := range WordStems(tok) {
			if !seen[st] {
				seen[st] = true
				out = append(out, st)
			}
		}
	}
	return strings.Join(out, " ")
}
