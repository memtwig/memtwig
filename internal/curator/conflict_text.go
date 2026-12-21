package curator

import (
	"path"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"unicode"

	"github.com/memtwig/memtwig/internal/vault"
)

// Deterministic, language-light text analysis shared by the v3 conflict engine
// (candidates), the sleep brief and the dossier builder. Italian + English, no models.

const stemRunes = 6

var curatorStopwords = func() map[string]bool {
	words := strings.Fields(`
ieri oggi domani stamattina stasera yesterday today tomorrow
il lo la i gli le un uno una di a da in con su per tra fra del dello della dei degli delle al allo alla ai agli alle
dal dallo dalla dai dagli dalle nel nello nella nei negli nelle sul sullo sulla sui sugli sulle col coi e ed o od che
non più piu è e' sono era erano essere stato stata stati state ha hanno ho abbiamo come anche ma se si ci ne vi
quello quella quelli quelle questo questa questi queste ogni tutto tutti tutta tutte solo sola soltanto dopo prima entro
poi già gia ancora molto meno l d c s un' quando dove chi cui suo sua suoi sue loro nostro nostra nostri nostre
mio mia tuo tua lui lei noi voi essi esse sempre mai via circa oltre senza sotto sopra dentro fuori verso fino ora qui
the a an of to in on at for with by from and or is are was were be been being has have had this that these those it
its as not no only all every each into after before then now than over under about any can will would should must may
also more most per etc their there they them our we you your he she his her do does did done so such out up down off
just very via while when where which who whom whose how why what if else both either neither nor yet new
`)
	m := make(map[string]bool, len(words))
	for _, w := range words {
		m[w] = true
	}
	return m
}()

// genericTitleStems are structural title/slug words that never identify a subject.
var genericTitleStems = map[string]bool{
	"note": true, "notes": true, "nota": true, "index": true, "readme": true, "todo": true, "misc": true,
	"varie": true, "aggior": true, "update": true, "v1": true, "v2": true, "v3": true, "new": true, "old": true,
}

var (
	reDateBullet  = regexp.MustCompile(`^\s*(?:[-*+]|\d+\.)\s+\[?(\d{4}-\d{2}-\d{2})`)
	reISODate     = regexp.MustCompile(`\d{4}-\d{2}-\d{2}`)
	reBacktick    = regexp.MustCompile("`([^`\n]{2,80})`")
	reDomain      = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}@./-])((?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,24})(?:$|[^\p{L}\p{N}-])`)
	reIPv4        = regexp.MustCompile(`(?:^|[^\d.])((?:\d{1,3}\.){3}\d{1,3})(?:$|[^\d.])`)
	reEmail       = regexp.MustCompile(`(?i)[a-z0-9._%+-]+@[a-z0-9.-]+\.[a-z]{2,}`)
	reNumber      = regexp.MustCompile(`(?:^|[^\p{L}\p{N}\-_./:])(\d{1,3}(?::\d{2})|\d+(?:[.,]\d+)?)(\s*%)?`)
	reMdLinkRel   = regexp.MustCompile(`\[[^\]]*\]\(([^)\s#]+\.md)(?:#[^)]*)?\)`)
	reHeaderLineV = regexp.MustCompile(`(?i)^(?:status|stato|updated|aggiornato|owner|proprietario|trust|valido dal|valid_from|valid_until|tags|tag|source|fonte)\s*:`)
)

// changeCue is one negation/switch cue: a regexp over the lower-cased line and its label.
type changeCue struct {
	label string
	re    *regexp.Regexp
}

func cueRe(alt string) *regexp.Regexp {
	return regexp.MustCompile(`(?:^|[^\p{L}\p{N}])(?:` + alt + `)(?:$|[^\p{L}\p{N}])`)
}

var changeCues = []changeCue{
	{"non più", cueRe(`non (?:è |e |si \p{L}+ |viene \p{L}+ )?più`)},
	{"niente più", cueRe(`niente più|nessun[oa]? più`)},
	{"passa a", cueRe(`pass(?:a|ano|ato|ata|ati|ate) (?:a|al|alla|allo|ai|su|sul|sulla)`)},
	{"spostato", cueRe(`spostat[aoie]`)},
	{"migrato", cueRe(`migrat[aoie]|migrated|migrating`)},
	{"sostituito", cueRe(`sostituit[aoie]|rimpiazzat[aoie]`)},
	{"dismesso", cueRe(`dismess[aoie]|disdett[aoie]|disattivat[aoie]|abbandonat[aoie]|deprecat[aoie]|rimoss[aoie]|eliminat[aoie]`)},
	{"trasferito", cueRe(`trasferit[aoie]`)},
	{"diventato", cueRe(`diventat[aoie]|divent(?:a|ano)`)},
	{"svuotato", cueRe(`svuotat[aoie]`)},
	{"aggiornato a", cueRe(`aggiornat[aoie] a|portat[aoie] a|sale a|salgono a|scende a|scendono a`)},
	{"invece", cueRe(`invece|al posto d[ei]`)},
	{"dal", cueRe(`dal (?:rinnovo|prossimo|\d{4})`)},
	{"adesso", cueRe(`adesso|d'ora in poi|da ora`)},
	{"no longer", cueRe(`no longer|not anymore|not used anymore|any more`)},
	{"now", cueRe(`now`)},
	{"switched", cueRe(`switch(?:ed|es)? (?:to|from)|switched`)},
	{"moved", cueRe(`moved (?:from|to|off|away)`)},
	{"replaced", cueRe(`replaced|superseded`)},
	{"deprecated", cueRe(`deprecated|discontinued|retired|decommissioned`)},
	{"removed", cueRe(`removed|dropped|shut down|turned off|disabled`)},
	{"rewritten", cueRe(`rewritten|frozen|sunset`)},
	{"instead", cueRe(`instead`)},
	{"upgraded", cueRe(`upgraded to|downgraded to|bumped to|raised to|lowered to`)},
	{"as of", cueRe(`as of|starting (?:from|in|on)|effective (?:from|on)`)},
}

// reOraAdverb matches Italian "ora" used as "now" (not the noun "hour": "40 euro l'ora", "euro/ora").
var reOraWord = regexp.MustCompile(`(?:^|[^\p{L}\p{N}'’/])ora\s+\p{L}`)

var weekdays = map[string]bool{
	"lunedì": true, "martedì": true, "mercoledì": true, "giovedì": true, "venerdì": true, "sabato": true, "domenica": true,
	"lunedi": true, "martedi": true, "mercoledi": true, "giovedi": true, "venerdi": true,
	"monday": true, "tuesday": true, "wednesday": true, "thursday": true, "friday": true, "saturday": true, "sunday": true,
}

// numVal is one numeric value with its local slot context.
type numVal struct {
	val  string // normalized number ("99.5", "18:00")
	unit string // following stem or "%"
	prev string // previous content stem
}

// textLine is one content line of a note.
type textLine struct {
	num    int // 1-based line number in the file
	text   string
	lower  string
	stems  []string
	set    map[string]bool
	date   string // leading dated-bullet date
	cues   []string
	nums   []numVal
	names  map[string]bool // proper nouns, products, backticks, domains (lower-case)
	weight float64         // sum of idf over set (filled by the engine)
}

// noteDoc is the analysed form of a note used by the conflict engine.
type noteDoc struct {
	note       vault.Note
	rel        string
	dir        string
	slug       string
	slugToks   []string
	titleStems map[string]bool
	tf         map[string]float64
	length     float64
	lines      []textLine
	entities   map[string]bool
	stems      map[string]bool
	bigrams    map[string]bool
	dirty      bool
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// wordTokens splits text into lower-case word tokens (letters/digits only).
func wordTokens(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !isWordRune(r) })
}

func stemOf(w string) string {
	r := []rune(w)
	if len(r) > stemRunes {
		r = r[:stemRunes]
	}
	return string(r)
}

func hasLetter(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) {
			return true
		}
	}
	return false
}

// contentStems returns the ordered content stems of s (stopwords and pure numbers removed).
func contentStems(s string) []string {
	toks := wordTokens(s)
	out := make([]string, 0, len(toks))
	for _, t := range toks {
		if !hasLetter(t) || curatorStopwords[t] || len([]rune(t)) < 2 {
			continue
		}
		out = append(out, stemOf(t))
	}
	return out
}

// lineCues returns the change/negation cue labels found in a lower-cased line.
// cueAnchors are literal substrings at least one of which must occur for a cue's regex to
// match; strings.Contains on them skips the regex engine on almost every line.
var cueAnchors = map[string][]string{
	"non più": {"più"}, "niente più": {"più"}, "passa a": {"pass"}, "spostato": {"spostat"},
	"migrato": {"migrat"}, "sostituito": {"sostituit", "rimpiazzat"},
	"dismesso":   {"dismess", "disdett", "disattivat", "abbandonat", "deprecat", "rimoss", "eliminat"},
	"trasferito": {"trasferit"}, "diventato": {"divent"}, "svuotato": {"svuotat"},
	"aggiornato a": {"aggiornat", "portat", "sale a", "salgono a", "scende a", "scendono a"},
	"invece":       {"invece", "al posto d"}, "dal": {"dal "}, "adesso": {"adesso", "d'ora", "da ora"},
	"no longer": {"longer", "anymore", "any more"}, "now": {"now"}, "switched": {"switch"},
	"moved": {"moved "}, "replaced": {"replaced", "superseded"},
	"deprecated": {"deprecated", "discontinued", "retired", "decommissioned"},
	"removed":    {"removed", "dropped", "shut down", "turned off", "disabled"},
	"rewritten":  {"rewritten", "frozen", "sunset"}, "instead": {"instead"},
	"upgraded": {"graded to", "bumped to", "raised to", "lowered to"},
	"as of":    {"as of", "starting ", "effective "},
}

func lineCues(lower string) []string {
	var out []string
	for _, c := range changeCues {
		hit := false
		for _, a := range cueAnchors[c.label] {
			if strings.Contains(lower, a) {
				hit = true
				break
			}
		}
		if hit && c.re.MatchString(lower) {
			out = append(out, c.label)
		}
	}
	if strings.Contains(lower, "ora ") && reOraWord.MatchString(lower) && !strings.Contains(lower, "euro l'ora") {
		out = append(out, "ora")
	}
	return out
}

// lineNumbers extracts numeric values with their slot context.
func lineNumbers(raw string) []numVal {
	if strings.IndexAny(raw, "0123456789") < 0 {
		return nil
	}
	lower := raw
	if strings.IndexByte(raw, '`') >= 0 {
		lower = reBacktick.ReplaceAllString(raw, " ")
	}
	lower = strings.ToLower(lower)
	if strings.IndexByte(lower, '-') >= 0 {
		lower = reISODate.ReplaceAllString(lower, " ")
	}
	if strings.IndexAny(lower, "0123456789") < 0 {
		return nil
	}
	var out []numVal
	for _, m := range reNumber.FindAllStringSubmatchIndex(lower, -1) {
		v := lower[m[2]:m[3]]
		if len(v) == 4 && (strings.HasPrefix(v, "19") || strings.HasPrefix(v, "20")) && !strings.ContainsAny(v, ".,:") {
			continue // a year
		}
		nv := numVal{val: strings.ReplaceAll(v, ",", ".")}
		if m[4] >= 0 {
			nv.unit = "%"
		} else {
			rest := contentStemsOrStop(lower[m[3]:])
			if len(rest) > 0 {
				nv.unit = rest[0]
			}
		}
		// Only the last word before the number matters: tokenise a short tail, not the line.
		head := lower[:m[2]]
		if len(head) > 48 {
			head = head[len(head)-48:]
			if k := strings.IndexByte(head, ' '); k >= 0 {
				head = head[k+1:]
			}
		}
		before := contentStems(head)
		if len(before) > 0 {
			nv.prev = before[len(before)-1]
		}
		out = append(out, nv)
	}
	return out
}

// contentStemsOrStop returns the first couple of content stems after a number, skipping
// connective stopwords so "6379, memoria" keeps "memori" but "8 ore" keeps "ore".
func contentStemsOrStop(s string) []string {
	toks := wordTokens(s)
	if len(toks) > 3 {
		toks = toks[:3]
	}
	for i, t := range toks {
		if i == 0 && hasLetter(t) && len([]rune(t)) >= 2 {
			return []string{stemOf(t)}
		}
		if !hasLetter(t) {
			return nil
		}
		break
	}
	return nil
}

// lineNames extracts proper nouns, products, backticked identifiers and domains from a line.
func lineNames(raw string) map[string]bool {
	out := map[string]bool{}
	// Cheap byte guards skip the regex engines on the vast majority of lines.
	hasTick := strings.IndexByte(raw, '`') >= 0
	if hasTick {
		for _, m := range reBacktick.FindAllStringSubmatch(raw, -1) {
			out[strings.ToLower(strings.TrimSpace(m[1]))] = true
		}
	}
	if hasDottedToken(raw) {
		for _, m := range reDomain.FindAllStringSubmatch(raw, -1) {
			out[strings.ToLower(m[1])] = true
		}
		for _, m := range reIPv4.FindAllStringSubmatch(raw, -1) {
			out[m[1]] = true
		}
	}
	if strings.IndexByte(raw, '@') >= 0 {
		for _, m := range reEmail.FindAllString(raw, -1) {
			out[strings.ToLower(m)] = true
		}
	}
	clean := raw
	if hasTick {
		clean = reBacktick.ReplaceAllString(raw, " ")
	}
	clean = strings.TrimLeft(clean, " \t-*+>")
	if m := reDateBullet.FindStringIndex(raw); m != nil {
		clean = raw[m[1]:]
		if i := strings.Index(clean, "]"); i >= 0 && i < 40 {
			clean = clean[i+1:]
		}
	}
	words := strings.FieldsFunc(clean, func(r rune) bool {
		return !(isWordRune(r) || r == '.' || r == '\'' || r == '’')
	})
	sentenceStart := true
	for _, rawWord := range words {
		endsSentence := strings.HasSuffix(rawWord, ".")
		w := strings.Trim(rawWord, ".'’")
		if w == "" {
			if endsSentence {
				sentenceStart = true
			}
			continue
		}
		r := []rune(w)
		isName := false
		if unicode.IsUpper(r[0]) && len(r) >= 2 {
			upperCount := 0
			for _, x := range r {
				if unicode.IsUpper(x) {
					upperCount++
				}
			}
			// Mid-sentence capitalised words, CamelCase (PayPal) and acronyms are names.
			isName = !sentenceStart || upperCount >= 2
		}
		lw := strings.ToLower(w)
		if weekdays[lw] {
			isName = true
		}
		if isName && !curatorStopwords[lw] {
			out[lw] = true
		}
		sentenceStart = endsSentence
	}
	return out
}

// noteEntities extracts canonical note-level entities: multi-word proper names,
// backticks, domains, IPs, emails and linked note slugs.
func noteEntities(raw string) map[string]bool {
	out := map[string]bool{}
	for _, l := range strings.Split(raw, "\n") {
		for n := range lineNames(l) {
			out[n] = true
		}
		// Multi-word capitalised sequences ("Fisio Center", "Google Workspace").
		src := l
		if strings.IndexByte(l, '`') >= 0 {
			src = reBacktick.ReplaceAllString(l, " ")
		}
		words := strings.FieldsFunc(src, func(r rune) bool { return !(isWordRune(r) || r == '\'') })
		var run []string
		flush := func() {
			if len(run) >= 2 {
				out[strings.ToLower(strings.Join(run, " "))] = true
			}
			run = run[:0]
		}
		for _, w := range words {
			r := []rune(w)
			if len(r) >= 2 && unicode.IsUpper(r[0]) && !curatorStopwords[strings.ToLower(w)] {
				run = append(run, w)
				continue
			}
			flush()
		}
		flush()
		if strings.Contains(l, "](") {
			for _, m := range reMdLinkRel.FindAllStringSubmatch(l, -1) {
				out["link:"+strings.ToLower(path.Base(m[1]))] = true
			}
		}
	}
	return out
}

// slugTokens returns the content tokens of a note's file slug (no digits, no stopwords).
func slugTokens(rel string) []string {
	base := strings.TrimSuffix(path.Base(rel), path.Ext(rel))
	var out []string
	for _, t := range wordTokens(base) {
		if !hasLetter(t) || curatorStopwords[t] || len([]rune(t)) < 2 {
			continue
		}
		out = append(out, t)
	}
	return out
}

// analyseNote builds the noteDoc of a note: content lines with line numbers, stems,
// dated bullets, cues, numbers and names. Frontmatter and header lines are skipped.
func analyseNote(n vault.Note) *noteDoc {
	d := &noteDoc{
		note:       n,
		rel:        n.RelPath,
		dir:        strings.Split(n.RelPath, "/")[0],
		slug:       strings.TrimSuffix(path.Base(n.RelPath), path.Ext(n.RelPath)),
		titleStems: map[string]bool{},
		tf:         map[string]float64{},
		entities:   noteEntities(n.Raw),
		stems:      map[string]bool{},
		bigrams:    map[string]bool{},
	}
	d.slugToks = slugTokens(n.RelPath)
	for _, t := range d.slugToks {
		if s := stemOf(t); !genericTitleStems[s] {
			d.titleStems[s] = true
		}
	}
	for _, s := range contentStems(n.Title) {
		if !genericTitleStems[s] {
			d.titleStems[s] = true
		}
	}
	for s := range d.titleStems {
		d.tf[s] += 1
		d.stems[s] = true
	}
	lines := strings.Split(n.Raw, "\n")
	inFM := len(lines) > 0 && strings.TrimSpace(lines[0]) == "---"
	inFence := false
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if inFM {
			if i > 0 && t == "---" {
				inFM = false
			}
			continue
		}
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			inFence = !inFence
			continue
		}
		if t == "" || inFence || reHeaderLineV.MatchString(t) || strings.HasPrefix(t, "<!--") {
			continue
		}
		if strings.HasPrefix(t, "#") {
			for _, s := range contentStems(strings.TrimLeft(t, "# ")) {
				d.tf[s] += 0.5
				d.stems[s] = true
			}
			continue
		}
		st := contentStems(t)
		if len(st) == 0 {
			continue
		}
		tl := textLine{num: i + 1, text: t, lower: strings.ToLower(t), stems: st, set: map[string]bool{}}
		for k, s := range st {
			tl.set[s] = true
			d.stems[s] = true
			d.tf[s]++
			if k > 0 {
				d.bigrams[st[k-1]+" "+s] = true
			}
		}
		if m := reDateBullet.FindStringSubmatch(t); m != nil {
			tl.date = m[1]
		}
		tl.cues = lineCues(tl.lower)
		tl.nums = lineNumbers(t)
		for _, nv := range tl.nums {
			// Shared literal values ("14 characters", "9:30") are alignment evidence.
			key := "#" + nv.val
			tl.set[key] = true
			d.stems[key] = true
			d.tf[key]++
		}
		tl.names = lineNames(t)
		d.lines = append(d.lines, tl)
		d.length += float64(len(st))
	}
	return d
}

// hasDottedToken reports whether s contains "x.y" with no space around the dot (a possible
// hostname, domain, IP or version), the precondition for the domain/IP regexes.
func hasDottedToken(s string) bool {
	for i := 1; i+1 < len(s); i++ {
		if s[i] == '.' && isASCIIAlnum(s[i-1]) && isASCIIAlnum(s[i+1]) {
			return true
		}
	}
	return false
}

func isASCIIAlnum(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// analyseCache memoises analyseNote by content hash within one brief/candidate run.
type analyseCache map[string]*noteDoc

func (c analyseCache) get(n vault.Note) *noteDoc {
	if c == nil || n.SHA256 == "" {
		return analyseNote(n)
	}
	k := n.RelPath + "\x00" + n.SHA256
	if d, ok := c[k]; ok {
		return d
	}
	d := analyseNote(n)
	c[k] = d
	return d
}

// getAll analyses notes in parallel (pure CPU, bounded by GOMAXPROCS), reusing cached entries.
func (c analyseCache) getAll(notes []vault.Note) []*noteDoc {
	out := make([]*noteDoc, len(notes))
	var todo []int
	for i, n := range notes {
		if c != nil && n.SHA256 != "" {
			if d, ok := c[n.RelPath+"\x00"+n.SHA256]; ok {
				out[i] = d
				continue
			}
		}
		todo = append(todo, i)
	}
	workers := min(runtime.GOMAXPROCS(0), max(1, len(todo)/8))
	var wg sync.WaitGroup
	next := make(chan int)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				out[i] = analyseNote(notes[i])
			}
		}()
	}
	for _, i := range todo {
		next <- i
	}
	close(next)
	wg.Wait()
	if c != nil {
		for _, i := range todo {
			if notes[i].SHA256 != "" {
				c[notes[i].RelPath+"\x00"+notes[i].SHA256] = out[i]
			}
		}
	}
	return out
}
