package hook

import (
	"context"
	"database/sql"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/memtwig/memtwig/internal/index"
)

// Zero-LLM adaptive gate helpers (Stage A fast skip, Stage B coreference expansion).

const (
	// codePasteMinChars / codePasteRatio: Stage A skips long pastes that are mostly code,
	// diffs or stack traces (unless they mention a vault note).
	codePasteMinChars = 1500
	codePasteRatio    = 0.60
	// shortPromptTokens: follow-ups below this many content tokens get expanded.
	shortPromptTokens = 10
	// maxExpansionTerms caps Stage B expansion.
	maxExpansionTerms = 3
	// maxEntitiesPerTurn caps entities remembered per turn.
	maxEntitiesPerTurn = 6
	// maxVaultNames caps the vault title/filename dictionary scanned per turn.
	maxVaultNames = 20000
)

var (
	reWord         = regexp.MustCompile(`[\p{L}\p{N}][\p{L}\p{N}'’]*`)
	reIdentifier   = regexp.MustCompile(`[\p{L}\p{N}]+(?:[_-][\p{L}\p{N}]+)+`)
	reCapital      = regexp.MustCompile(`\p{Lu}[\p{L}\p{N}]{2,}`)
	reDateStem     = regexp.MustCompile(`^\d{4}(?:-\d{2}(?:-\d{2})?)?$`)
	reContainsDate = regexp.MustCompile(`\b\d{4}-\d{2}(?:-\d{2})?\b`)
	reCodeLine   = regexp.MustCompile(`^(?:[+\-@]{1,3}\s|diff --git|index [0-9a-f]+|---|\+\+\+|@@|at [\w$.<>]+\(|File "|Traceback|goroutine \d+|panic:|#include|import |package |func |def |class |return |const |let |var |if \(|for \(|\}|\{|//|/\*|\*\s)`)
	reCodeChars  = regexp.MustCompile(`[{};]\s*$|:=|=>|==|!=|&&|\|\||\(\)|\w\(\S*\)|^\s{4,}\S|^\t`)
)

// anaphora are IT/EN deictic words that point back to earlier turns.
var anaphora = map[string]bool{
	"questo": true, "questa": true, "questi": true, "queste": true,
	"quello": true, "quella": true, "quelli": true, "quelle": true, "quel": true,
	"lì": true, "là": true, "prima": true, "sopra": true, "stesso": true, "stessa": true,
	"it": true, "that": true, "same": true, "there": true, "above": true, "those": true, "earlier": true, "previous": true,
}

// lowSalience are capitalized words that are never entities on their own.
var lowSalience = map[string]bool{
	"what": true, "why": true, "how": true, "when": true, "where": true, "who": true, "which": true,
	"can": true, "could": true, "should": true, "would": true, "please": true, "the": true, "and": true,
	"cosa": true, "come": true, "quando": true, "dove": true, "perché": true, "perche": true, "chi": true,
	"quale": true, "quali": true, "puoi": true, "fammi": true, "dimmi": true, "allora": true, "ora": true,
}

// isCodePaste reports whether prompt is a long raw code/diff/stacktrace paste.
func isCodePaste(prompt string) bool {
	if len(prompt) <= codePasteMinChars {
		return false
	}
	var total, code int
	for _, line := range strings.Split(prompt, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		total++
		t := strings.TrimSpace(line)
		if reCodeLine.MatchString(t) || reCodeChars.MatchString(line) {
			code++
		}
	}
	return total > 0 && float64(code)/float64(total) > codePasteRatio
}

// contentTokens counts non-stopword words in prompt.
func contentTokens(prompt string) int {
	n := 0
	for _, w := range reWord.FindAllString(strings.ToLower(prompt), -1) {
		if utf8.RuneCountInString(w) < 2 || index.Stopwords[w] || anaphora[w] {
			continue
		}
		n++
	}
	return n
}

// hasAnaphora reports whether prompt contains an IT/EN back-reference.
func hasAnaphora(prompt string) bool {
	for _, w := range reWord.FindAllString(strings.ToLower(prompt), -1) {
		if anaphora[w] {
			return true
		}
		// Elided Italian forms: quell'articolo, quest'ultimo.
		if strings.HasPrefix(w, "quell'") || strings.HasPrefix(w, "quest'") || strings.HasPrefix(w, "quell’") || strings.HasPrefix(w, "quest’") {
			return true
		}
	}
	return false
}

// vaultName is a note title / filename stem usable for entity matching.
type vaultName struct {
	Rel   string
	Stem  string // lower-case basename without .md (kebab)
	Bare  string // stem with -/_ as spaces
	Title string // lower-case title
}

// loadVaultNames reads live note titles/filenames for the active vaults.
func loadVaultNames(ctx context.Context, db *sql.DB, vaults []string) []vaultName {
	if db == nil || len(vaults) == 0 {
		return nil
	}
	ph := make([]string, len(vaults))
	args := make([]any, len(vaults))
	for i, v := range vaults {
		ph[i], args[i] = "?", v
	}
	rows, err := db.QueryContext(ctx, `SELECT rel_path, title FROM documents WHERE is_archived = 0 AND vault_id IN (`+strings.Join(ph, ",")+`) ORDER BY vault_id, rel_path LIMIT `+strconv.Itoa(maxVaultNames), args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []vaultName
	for rows.Next() {
		var rel, title string
		if rows.Scan(&rel, &title) != nil {
			continue
		}
		stem := strings.ToLower(strings.TrimSuffix(path.Base(rel), ".md"))
		out = append(out, vaultName{
			Rel:   rel,
			Stem:  stem,
			Bare:  strings.NewReplacer("-", " ", "_", " ").Replace(stem),
			Title: strings.ToLower(strings.TrimSpace(title)),
		})
	}
	return out
}

// genericStems are filenames too common to count as an explicit entity mention.
var genericStems = map[string]bool{
	"index": true, "readme": true, "note": true, "notes": true, "todo": true, "log": true, "profile": true,
	"altri": true, "parte": true, "sezioni": true, "stato": true, "regole": true, "cartelle": true,
	"overview": true, "summary": true, "misc": true, "other": true, "archive": true, "archivio": true,
}

// genericFolders are top-level vault categories that do not name a specific entity.
var genericFolders = map[string]bool{
	".": true, "/": true, "": true,
	"infra": true, "progetti": true, "projects": true, "clienti": true, "clients": true,
	"persona": true, "personale": true, "persone": true, "people": true,
	"decisions": true, "todo": true, "archive": true, "archivio": true, "notes": true,
}

func isNonEntityStem(stem string) bool {
	s := strings.ToLower(strings.TrimSpace(stem))
	if utf8.RuneCountInString(s) < 3 || genericStems[s] || strings.HasPrefix(s, "index-") {
		return true
	}
	return reDateStem.MatchString(s)
}

// antecedentEntity derives a clean topic entity from a recalled note path for
// Stage B coreference expansion, skipping chronological logs (decisions/YYYY-MM.md),
// pure dates, and generic structural stems; for split sub-notes (e.g.
// infra/watchtower/regole.md or clienti/acme/stato-2026-10-05.md) it climbs to
// the nearest non-generic parent folder.
func antecedentEntity(relPath string) string {
	clean := path.Clean(strings.TrimPrefix(relPath, "/"))
	parts := strings.Split(clean, "/")
	for _, seg := range parts[:len(parts)-1] {
		low := strings.ToLower(seg)
		if low == "decisions" || low == "archive" || low == "archivio" {
			return ""
		}
	}
	stem := strings.TrimSuffix(parts[len(parts)-1], ".md")
	lowStem := strings.ToLower(stem)
	if !isNonEntityStem(lowStem) && !reContainsDate.MatchString(lowStem) {
		return stem
	}
	for i := len(parts) - 2; i >= 0; i-- {
		dir := strings.ToLower(parts[i])
		if !genericFolders[dir] && !isNonEntityStem(dir) && !reContainsDate.MatchString(dir) {
			return parts[i]
		}
	}
	return ""
}

// matchVaultNames returns the stems of notes whose filename or title appears in prompt.
func matchVaultNames(prompt string, names []vaultName) []string {
	lp := " " + strings.ToLower(prompt) + " "
	seen := map[string]bool{}
	var out []string
	for _, n := range names {
		if seen[n.Stem] || isNonEntityStem(n.Stem) {
			continue
		}
		hit := false
		if utf8.RuneCountInString(n.Stem) >= 4 && (containsWord(lp, n.Stem) || (n.Bare != n.Stem && containsWord(lp, n.Bare))) {
			hit = true
		}
		if !hit && utf8.RuneCountInString(n.Title) >= 6 && containsWord(lp, n.Title) {
			hit = true
		}
		if hit {
			seen[n.Stem] = true
			out = append(out, n.Stem)
		}
	}
	sort.Strings(out)
	return out
}

// containsWord reports whether needle occurs in hay delimited by non-letters.
func containsWord(hay, needle string) bool {
	for off := 0; ; {
		i := strings.Index(hay[off:], needle)
		if i < 0 {
			return false
		}
		i += off
		before, _ := utf8.DecodeLastRuneInString(hay[:i])
		after, _ := utf8.DecodeRuneInString(hay[i+len(needle):])
		if !isWordRune(before) && !isWordRune(after) {
			return true
		}
		off = i + 1
	}
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// extractEntities returns salient terms of prompt: snake/kebab identifiers, capitalized
// names (not sentence-initial) and matched vault filenames/titles.
func extractEntities(prompt string, names []vaultName) (ents []string, explicit bool) {
	seen := map[string]bool{}
	add := func(t string) {
		t = strings.Trim(t, "-_'’")
		k := strings.ToLower(t)
		if utf8.RuneCountInString(k) < 3 || seen[k] || index.Stopwords[k] || anaphora[k] || lowSalience[k] {
			return
		}
		seen[k] = true
		ents = append(ents, t)
	}
	vault := matchVaultNames(prompt, names)
	for _, v := range vault {
		add(v)
	}
	for _, id := range reIdentifier.FindAllString(prompt, -1) {
		add(id)
	}
	for _, loc := range reCapital.FindAllStringIndex(prompt, -1) {
		if sentenceInitial(prompt, loc[0]) {
			continue
		}
		add(prompt[loc[0]:loc[1]])
	}
	if len(ents) > maxEntitiesPerTurn {
		ents = ents[:maxEntitiesPerTurn]
	}
	return ents, len(ents) > 0
}

// sentenceInitial reports whether the word at byte offset i starts a sentence.
func sentenceInitial(s string, i int) bool {
	j := strings.TrimRightFunc(s[:i], unicode.IsSpace)
	if j == "" {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(j)
	return r == '.' || r == '!' || r == '?' || r == ':' || r == '\n' || r == '"' || r == '(' || r == '-' || r == '*'
}

// expansionTerms picks up to maxExpansionTerms decayed entities from turns t-1..t-2
// that are not already in the prompt.
func expansionTerms(prompt string, turn int, ents []recentEntity) []string {
	lp := " " + strings.ToLower(prompt) + " "
	type scored struct {
		term  string
		score float64
		turn  int
	}
	var cands []scored
	seen := map[string]bool{}
	for _, e := range ents {
		age := turn - e.Turn
		if age < 1 || age > 2 {
			continue
		}
		k := strings.ToLower(e.Term)
		if seen[k] || isNonEntityStem(k) || containsWord(lp, k) {
			continue
		}
		seen[k] = true
		decay := 1.0
		if age == 2 {
			decay = 0.5
		}
		w := e.Weight
		if w <= 0 {
			w = 1
		}
		cands = append(cands, scored{term: e.Term, score: w * decay, turn: e.Turn})
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].score != cands[j].score {
			return cands[i].score > cands[j].score
		}
		return cands[i].turn > cands[j].turn
	})
	var out []string
	for _, c := range cands {
		if len(out) == maxExpansionTerms {
			break
		}
		out = append(out, c.term)
	}
	return out
}

// needsExpansion: Stage B fires on short follow-ups or anaphora without explicit entities.
func needsExpansion(prompt string, explicit bool) bool {
	if explicit {
		return false
	}
	return contentTokens(prompt) < shortPromptTokens || hasAnaphora(prompt)
}
