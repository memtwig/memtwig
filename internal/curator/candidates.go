package curator

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	_ "modernc.org/sqlite"

	"github.com/memtwig/memtwig/internal/embed"
	"github.com/memtwig/memtwig/internal/index"
	"github.com/memtwig/memtwig/internal/vault"
	"github.com/memtwig/memtwig/internal/vecindex"
)

const (
	defaultMaxCandidatePairs = 6
	defaultMinCosine         = 0.55
	maxExcerptRunes          = 1400
	chunksPerExcerpt         = 3
)

// Pair kinds emitted by the v3 conflict engine.
const (
	PairKindConflict      = "conflict"
	PairKindNearDuplicate = "near_duplicate"
)

// CandidatePair describes a pair of related notes surfaced for contradiction/duplication review.
type CandidatePair struct {
	Vault    string  `json:"vault"`
	NoteA    string  `json:"note_a"`
	NoteB    string  `json:"note_b"`
	Score    float64 `json:"score"`
	Method   string  `json:"method"`
	ExcerptA string  `json:"excerpt_a"`
	ExcerptB string  `json:"excerpt_b"`
	HashA    string  `json:"hash_a,omitempty"`
	HashB    string  `json:"hash_b,omitempty"`
	// v3 conflict-engine evidence (all deterministic).
	Kind           string   `json:"kind,omitempty"`            // conflict | near_duplicate
	Signals        []string `json:"trigger_signals,omitempty"` // numeric_mismatch, cue:<label>, date_gap, entity_mismatch, ...
	SharedEntities []string `json:"shared_entities,omitempty"`
	LineA          int      `json:"line_a,omitempty"`
	LineB          int      `json:"line_b,omitempty"`
	Cosine         float64  `json:"cosine,omitempty"` // best chunk cosine (vector mode only)
	Newer          string   `json:"newer,omitempty"`  // the note holding the more recent dated fact, when known
}

// CandidateOptions configures candidate note pair selection and rotation.
type CandidateOptions struct {
	DBPath       string
	MaxPairs     int
	MinCosine    float64
	IgnoreJudged bool
	// DirtySince restricts candidates to pairs touching at least one note modified
	// (mtime or updated header) after this instant. Zero = full-vault mode.
	DirtySince time.Time
	// DirtyPaths explicitly marks notes as dirty (union with DirtySince).
	DirtyPaths []string

	cache analyseCache // shared note analyses (set by BuildSleepBrief)
}

func normalizeRelPath(p string) string {
	return filepath.ToSlash(strings.TrimPrefix(strings.TrimSpace(p), "/"))
}

func canonicalPair(noteA, hashA, noteB, hashB string) (key, ca, ha, cb, hb string) {
	ca, ha, cb, hb = normalizeRelPath(noteA), hashA, normalizeRelPath(noteB), hashB
	if ca > cb {
		ca, cb = cb, ca
		ha, hb = hb, ha
	}
	return ca + "|" + cb, ca, ha, cb, hb
}

func judgedPairsPath(vaultRoot string) string {
	return filepath.Join(vaultRoot, ".curator", "judged_pairs.json")
}

// JudgedEntry tracks when a note pair was reviewed and the note SHA256 hashes at that time.
type JudgedEntry struct {
	JudgedAt string `json:"judged_at"`
	HashA    string `json:"hash_a"`
	HashB    string `json:"hash_b"`
}

// LoadJudgedPairs reads <vaultRoot>/.curator/judged_pairs.json, returning an empty map if absent or invalid.
func LoadJudgedPairs(vaultRoot string) map[string]JudgedEntry {
	out := map[string]JudgedEntry{}
	raw, err := os.ReadFile(judgedPairsPath(vaultRoot))
	if err != nil {
		return out
	}
	if err := json.Unmarshal(raw, &out); err != nil || out == nil {
		return map[string]JudgedEntry{}
	}
	return out
}

// SaveJudgedPairs writes the judged-pairs state atomically under <vaultRoot>/.curator/judged_pairs.json.
func SaveJudgedPairs(vaultRoot string, m map[string]JudgedEntry) error {
	if m == nil {
		m = map[string]JudgedEntry{}
	}
	p := judgedPairsPath(vaultRoot)
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, "judged_pairs.*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, p)
}

// MarkPairsJudged records reviewed pairs in .curator/judged_pairs.json using canonical keys and current UTC timestamp.
func MarkPairsJudged(vaultRoot string, pairs []CandidatePair) error {
	if len(pairs) == 0 {
		return nil
	}
	m := LoadJudgedPairs(vaultRoot)
	now := time.Now().UTC().Format(time.RFC3339)
	for _, pair := range pairs {
		ca := normalizeRelPath(pair.NoteA)
		cb := normalizeRelPath(pair.NoteB)
		if ca == "" || cb == "" || ca == cb {
			continue
		}
		key, _, ha, _, hb := canonicalPair(ca, pair.HashA, cb, pair.HashB)
		m[key] = JudgedEntry{
			JudgedAt: now,
			HashA:    ha,
			HashB:    hb,
		}
	}
	return SaveJudgedPairs(vaultRoot, m)
}

// MarkPairJudged resolves current SHA256 hashes for two notes on disk and marks the pair as judged.
func MarkPairJudged(vaultRoot, noteA, noteB string) error {
	ca := normalizeRelPath(noteA)
	cb := normalizeRelPath(noteB)
	if ca == "" || cb == "" || ca == cb {
		return errors.New("mark-pair requires two distinct note paths")
	}
	na, err := vault.ParseNote("", vaultRoot, ca)
	if err != nil {
		return fmt.Errorf("read %s: %w", ca, err)
	}
	nb, err := vault.ParseNote("", vaultRoot, cb)
	if err != nil {
		return fmt.Errorf("read %s: %w", cb, err)
	}
	return MarkPairsJudged(vaultRoot, []CandidatePair{{
		NoteA: na.RelPath,
		HashA: na.SHA256,
		NoteB: nb.RelPath,
		HashB: nb.SHA256,
	}})
}

func isPairFreshlyJudged(judged map[string]JudgedEntry, noteA, hashA, noteB, hashB string) bool {
	if len(judged) == 0 {
		return false
	}
	key, _, ha, _, hb := canonicalPair(noteA, hashA, noteB, hashB)
	e, ok := judged[key]
	if !ok {
		return false
	}
	return ha != "" && hb != "" && e.HashA == ha && e.HashB == hb
}

func isCuratorCandidateExcluded(n vault.Note) bool {
	st := strings.ToLower(strings.TrimSpace(n.Status))
	if st == "closed" || st == "chiuso" {
		return true
	}
	rel := normalizeRelPath(n.RelPath)
	if IsPrivatePath(rel) {
		return true
	}
	if vault.IsDecisionLog(rel) {
		return true
	}
	wrapped := "/" + rel
	if strings.Contains(wrapped, "/archive/") || strings.Contains(wrapped, "/archivio/") {
		return true
	}
	switch rel {
	case "index.md", "criteri-conoscenza.md", "todo/curatore.md", "todo/curator.md":
		return true
	}
	return false
}

// isIndexHubNote reports whether rel is a folder index (index.md at any depth). Such
// notes only link and summarise their siblings, so pairing them for conflicts yields pure
// hub noise; they are skipped for candidate pairs only (dossiers/hygiene unaffected).
func isIndexHubNote(rel string) bool {
	return strings.EqualFold(path.Base(normalizeRelPath(rel)), "index.md")
}

// ---------------------------------------------------------------------------
// v3 conflict engine: Stage 1 (chunk k-NN + dirty delta), Stage 2 (1-hop graph /
// entity / BM25 topology expansion), Stage 3 (deterministic conflict-prior scoring).
// ---------------------------------------------------------------------------

const (
	knnPerChunk          = 8
	maxPostingFraction   = 0.25 // stems carried by more notes than this never seed candidates
	maxPostingList       = 64
	maxAlignedLines      = 48
	nearDupVectorCosine  = 0.92
	bandLowCosine        = 0.58
	bandHighCosine       = 0.96
	minNotesForCentering = 8

	minPrefilterCosine = 0.10

	conflictMinRel   = 0.22
	conflictMinScore = 0.18
	nearDupMinScore  = 0.50
	siblingPenalty   = 0.3
)

// chunkSpace holds Stage-1 chunk vectors of the active, non-superseded corpus.
type chunkSpace struct {
	rel  []string
	line []int
	vec  [][]float32
}

type pairEvidence struct {
	vecCos float64
	vecLA  int
	vecLB  int
	linked bool
	tagged bool
}

// pairFeatures is the deterministic Stage-3 feature vector of one note pair.
type pairFeatures struct {
	cosT       float64 // TF-IDF (BM25-style idf) note cosine
	entMis     int     // sides of the best aligned line naming something foreign to the other note
	lineBest   float64 // best aligned line overlap
	subj       float64 // shared-subject strength (title overlap / cross mention / link)
	containMin float64 // min weighted containment of note stems
	vecCos     float64
	sibling    bool // distinct named subjects (two different servers, two clients)
	hasDiv     bool
	div        float64
	signals    []string
	la, lb     int
	newer      string
	shared     []string
	rel        float64
	conflict   float64
	dup        float64
}

type conflictEngine struct {
	docs   []*noteDoc
	byPath map[string]*noteDoc
	idf    map[string]float64
	maxIdf float64
	tfidf  map[string]map[string]float64
	norms  map[string]float64
	names  map[string]map[string]bool // title name tokens per note

	// Interned hot-path representation: sorted stem-ID slices and per-ID idf.
	stemID   map[string]int32
	idfID    []float64
	noteIDs  map[string][]int32
	titleIDs map[string][]int32
	lineIDs  map[*textLine][]int32
	noteW    map[string]float64
}

func newConflictEngine(docs []*noteDoc) *conflictEngine {
	e := &conflictEngine{docs: docs, byPath: map[string]*noteDoc{}, idf: map[string]float64{}, tfidf: map[string]map[string]float64{}, norms: map[string]float64{}, names: map[string]map[string]bool{}}
	df := map[string]int{}
	for _, d := range docs {
		e.byPath[d.rel] = d
		for s := range d.stems {
			df[s]++
		}
	}
	n := float64(len(docs))
	e.maxIdf = math.Log(1 + n)
	for s, c := range df {
		e.idf[s] = math.Log(1+n/float64(c)) / e.maxIdf
	}
	for _, d := range docs {
		v := map[string]float64{}
		var sq float64
		for s, tf := range d.tf {
			w := (1 + math.Log(tf)) * e.idf[s]
			if d.titleStems[s] {
				w *= 1.5
			}
			v[s] = w
			sq += w * w
		}
		e.tfidf[d.rel] = v
		e.norms[d.rel] = math.Sqrt(sq)
		for i := range d.lines {
			d.lines[i].weight = e.weightOf(d.lines[i].set)
		}
		e.names[d.rel] = titleNames(d.note.Title)
	}
	e.intern()
	return e
}

// intern assigns integer IDs to stems and precomputes sorted ID slices so set
// intersections on the hot path are allocation-free merges instead of map probes.
func (e *conflictEngine) intern() {
	e.stemID = make(map[string]int32, len(e.idf))
	keys := make([]string, 0, len(e.idf))
	for s := range e.idf {
		keys = append(keys, s)
	}
	sort.Strings(keys)
	e.idfID = make([]float64, len(keys))
	for i, k := range keys {
		e.stemID[k] = int32(i)
		e.idfID[i] = e.idf[k]
	}
	toIDs := func(set map[string]bool) []int32 {
		out := make([]int32, 0, len(set))
		for s := range set {
			if id, ok := e.stemID[s]; ok {
				out = append(out, id)
			}
		}
		slices.Sort(out)
		return out
	}
	e.noteIDs = map[string][]int32{}
	e.titleIDs = map[string][]int32{}
	e.lineIDs = map[*textLine][]int32{}
	e.noteW = map[string]float64{}
	for _, d := range e.docs {
		e.noteIDs[d.rel] = toIDs(d.stems)
		e.titleIDs[d.rel] = toIDs(d.titleStems)
		e.noteW[d.rel] = e.wIDs(e.noteIDs[d.rel])
		for i := range d.lines {
			e.lineIDs[&d.lines[i]] = toIDs(d.lines[i].set)
		}
	}
}

func (e *conflictEngine) wIDs(a []int32) float64 {
	var t float64
	for _, id := range a {
		t += e.idfID[id]
	}
	return t
}

// wInter is the idf weight of the intersection of two sorted ID slices.
func (e *conflictEngine) wInter(a, b []int32) float64 {
	var t float64
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] == b[j]:
			t += e.idfID[a[i]]
			i++
			j++
		case a[i] < b[j]:
			i++
		default:
			j++
		}
	}
	return t
}

// unionIDs merges two sorted ID slices into dst (reused) without duplicates.
func unionIDs(dst, a, b []int32) []int32 {
	dst = dst[:0]
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		switch {
		case j >= len(b) || (i < len(a) && a[i] < b[j]):
			dst = append(dst, a[i])
			i++
		case i >= len(a) || b[j] < a[i]:
			dst = append(dst, b[j])
			j++
		default:
			dst = append(dst, a[i])
			i++
			j++
		}
	}
	return dst
}

// titleNames returns the named-subject tokens of a title: backticked identifiers and
// capitalised words that are not the first word ("Server `orione`", "Pasticceria Gialli").
func titleNames(title string) map[string]bool {
	out := map[string]bool{}
	for _, m := range reBacktick.FindAllStringSubmatch(title, -1) {
		out[strings.ToLower(strings.TrimSpace(m[1]))] = true
	}
	clean := reBacktick.ReplaceAllString(title, " ")
	words := strings.FieldsFunc(clean, func(r rune) bool { return !isWordRune(r) })
	for i, w := range words {
		r := []rune(w)
		if i == 0 || len(r) < 3 {
			continue
		}
		if unicode.IsUpper(r[0]) && !curatorStopwords[strings.ToLower(w)] {
			out[strings.ToLower(w)] = true
		}
	}
	return out
}

func (e *conflictEngine) weightOf(set map[string]bool) float64 {
	var t float64
	for s := range set {
		t += e.idf[s]
	}
	return t
}

func (e *conflictEngine) cosine(a, b *noteDoc) float64 {
	va, vb := e.tfidf[a.rel], e.tfidf[b.rel]
	if len(va) > len(vb) {
		va, vb = vb, va
	}
	var dot float64
	for s, x := range va {
		dot += x * vb[s]
	}
	na, nb := e.norms[a.rel], e.norms[b.rel]
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (na * nb)
}

// nameMentioned reports whether a named-subject token of one note occurs in the other.
func nameMentioned(name string, other *noteDoc) bool {
	if other.entities[name] {
		return true
	}
	for _, t := range wordTokens(name) {
		if hasLetter(t) && len([]rune(t)) >= 3 && !other.stems[stemOf(t)] {
			return false
		}
	}
	return true
}

func (e *conflictEngine) isSibling(a, b *noteDoc) bool {
	na, nb := e.names[a.rel], e.names[b.rel]
	foreign := func(names map[string]bool, other *noteDoc) bool {
		for n := range names {
			if !nameMentioned(n, other) {
				return true
			}
		}
		return false
	}
	return len(na) > 0 && len(nb) > 0 && foreign(na, b) && foreign(nb, a)
}

func (e *conflictEngine) subject(a, b *noteDoc) float64 {
	cross := func(x, y *noteDoc) float64 {
		tx := e.titleIDs[x.rel]
		tw := e.wIDs(tx)
		if tw == 0 {
			return 0
		}
		return e.wInter(tx, e.noteIDs[y.rel]) / tw
	}
	return math.Max(cross(a, b), cross(b, a))
}

type alignedPair struct {
	la, lb  *textLine
	overlap float64
}

// alignLines pairs the content lines of two notes by idf-weighted overlap. Each line is
// augmented with its note's subject (title) stems, so the implicit subject of a short bullet
// ("Tariffa oraria 40 euro") aligns across notes; title-only overlap never counts on its own.
func (e *conflictEngine) alignLines(a, b *noteDoc) []alignedPair {
	shared := intersectIDs(e.noteIDs[a.rel], e.noteIDs[b.rel])
	if len(shared) == 0 {
		return nil
	}
	pick := func(d *noteDoc) []*textLine {
		type sc struct {
			l *textLine
			w float64
		}
		var c []sc
		for i := range d.lines {
			l := &d.lines[i]
			w := e.wInter(e.lineIDs[l], shared)
			if w > 0 || len(d.lines) <= 3 {
				c = append(c, sc{l, w})
			}
		}
		sort.SliceStable(c, func(i, j int) bool { return c[i].w > c[j].w })
		if len(c) > maxAlignedLines {
			c = c[:maxAlignedLines]
		}
		out := make([]*textLine, len(c))
		for i := range c {
			out[i] = c[i].l
		}
		return out
	}
	la, lb := pick(a), pick(b)
	ta, tb := e.titleIDs[a.rel], e.titleIDs[b.rel]
	ctxB := make([][]int32, len(lb))
	wB := make([]float64, len(lb))
	for j, l := range lb {
		ctxB[j] = unionIDs(nil, e.lineIDs[l], tb)
		wB[j] = e.wIDs(ctxB[j])
	}
	var cx []int32
	var out []alignedPair
	for _, x := range la {
		xi := e.lineIDs[x]
		cx = unionIDs(cx, xi, ta)
		wx := e.wIDs(cx)
		xTitleB := e.wInter(xi, tb) > 0
		for j, y := range lb {
			if wx == 0 || wB[j] == 0 {
				continue
			}
			inter := e.wInter(cx, ctxB[j])
			if inter == 0 {
				continue
			}
			yi := e.lineIDs[y]
			if !xTitleB && e.wInter(xi, yi) == 0 && e.wInter(yi, ta) == 0 {
				continue
			}
			dice := 2 * inter / (wx + wB[j])
			contain := inter / math.Min(wx, wB[j])
			out = append(out, alignedPair{la: x, lb: y, overlap: (dice + contain) / 2})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].overlap > out[j].overlap })
	if len(out) > 4 {
		out = out[:4]
	}
	return out
}

func intersectIDs(a, b []int32) []int32 {
	var out []int32
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] == b[j]:
			out = append(out, a[i])
			i++
			j++
		case a[i] < b[j]:
			i++
		default:
			j++
		}
	}
	return out
}

func numSlotMatch(x, y numVal) bool {
	if x.unit != "" && y.unit != "" {
		return x.unit == y.unit
	}
	return x.prev != "" && x.prev == y.prev
}

func numericMismatch(la, lb *textLine) bool {
	vals := func(l *textLine) map[string]bool {
		m := map[string]bool{}
		for _, n := range l.nums {
			m[n.val] = true
		}
		return m
	}
	va, vb := vals(la), vals(lb)
	for _, x := range la.nums {
		for _, y := range lb.nums {
			if x.val != y.val && numSlotMatch(x, y) && !vb[x.val] && !va[y.val] {
				return true
			}
		}
	}
	return false
}

// numericAgreement reports whether two lines state the same value in the same slot.
func numericAgreement(la, lb *textLine) bool {
	for _, x := range la.nums {
		for _, y := range lb.nums {
			if x.val == y.val && x.unit != "" && x.unit == y.unit {
				return true
			}
		}
	}
	return false
}

// entityMismatch counts sides (0..2) whose aligned line names something the other note never mentions.
func entityMismatch(la, lb *textLine, a, b *noteDoc) int {
	side := func(l *textLine, other *noteDoc) int {
		for n := range l.names {
			if !other.entities[n] && !nameMentioned(n, other) {
				return 1
			}
		}
		return 0
	}
	return side(la, b) + side(lb, a)
}

func noteDate(d *noteDoc) string {
	best := ""
	for _, l := range d.lines {
		if l.date > best {
			best = l.date
		}
	}
	if u := noteUpdatedDate(d.note); u > best {
		best = u
	}
	return best
}

func (e *conflictEngine) divergence(ap alignedPair, a, b *noteDoc) (float64, bool, []string) {
	var sig []string
	var div float64
	strong := false
	if numericMismatch(ap.la, ap.lb) {
		div += 0.45
		strong = true
		sig = append(sig, "numeric_mismatch")
	}
	if ap.la.date != "" && ap.lb.date != "" && ap.la.date != ap.lb.date {
		div += 0.25
		strong = true
		sig = append(sig, "date_gap")
	}
	cues := map[string]bool{}
	for _, c := range ap.la.cues {
		cues[c] = true
	}
	for _, c := range ap.lb.cues {
		cues[c] = true
	}
	if len(cues) > 0 {
		div += 0.35 + 0.05*math.Min(float64(len(cues)-1), 2)
		strong = true
		labels := make([]string, 0, len(cues))
		for c := range cues {
			labels = append(labels, "cue:"+c)
		}
		sort.Strings(labels)
		sig = append(sig, labels...)
	}
	if em := entityMismatch(ap.la, ap.lb, a, b); em > 0 {
		div += 0.10 * float64(em)
		sig = append(sig, "entity_mismatch")
	}
	return math.Min(div, 1), strong, sig
}

func sharedEntityList(a, b *noteDoc) []string {
	var out []string
	for n := range a.entities {
		if strings.HasPrefix(n, "link:") {
			continue
		}
		if b.entities[n] {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	if len(out) > 8 {
		out = out[:8]
	}
	return out
}

func (e *conflictEngine) features(a, b *noteDoc, ev pairEvidence, useVec bool) pairFeatures {
	f := pairFeatures{cosT: e.cosine(a, b), subj: e.subject(a, b), vecCos: ev.vecCos, sibling: e.isSibling(a, b)}
	if ev.linked {
		f.subj = math.Max(f.subj, 0.7)
	}
	if ev.tagged {
		f.subj = math.Min(1, f.subj+0.1)
	}
	inter := e.wInter(e.noteIDs[a.rel], e.noteIDs[b.rel])
	wa, wb := e.noteW[a.rel], e.noteW[b.rel]
	if wa > 0 && wb > 0 {
		f.containMin = math.Min(inter/wa, inter/wb)
	}
	aligned := e.alignLines(a, b)
	if len(aligned) > 0 {
		f.lineBest = aligned[0].overlap
		f.la, f.lb = aligned[0].la.num, aligned[0].lb.num
		f.entMis = entityMismatch(aligned[0].la, aligned[0].lb, a, b)
		for n := range aligned[0].la.names {
			if aligned[0].lb.names[n] {
				// The aligned claims name the same thing (Jenkins, Postgres): same subject.
				f.subj = math.Max(f.subj, 0.5)
				break
			}
		}
	}
	bestDiv := -1.0
	for _, ap := range aligned {
		if ap.overlap < 0.2 {
			continue
		}
		div, strong, sig := e.divergence(ap, a, b)
		eff := div * (0.5 + ap.overlap/2)
		if strong && eff > bestDiv {
			bestDiv = eff
			f.div, f.hasDiv, f.signals = div, true, sig
			f.la, f.lb = ap.la.num, ap.lb.num
		}
	}
	f.rel = 0.50*f.lineBest + 0.25*f.cosT + 0.25*f.subj
	if useVec && f.vecCos > 0 {
		v := clamp01((f.vecCos - 0.30) / 0.60)
		f.rel = 0.8*f.rel + 0.2*v
		if f.vecCos >= bandLowCosine && f.vecCos <= bandHighCosine {
			f.signals = append(f.signals, "cos_band")
		}
	}
	if f.hasDiv {
		f.conflict = f.rel * (0.55 + 0.45*f.div)
	}
	f.dup = 0.5*f.cosT + 0.3*f.containMin + 0.2*f.lineBest
	if !f.hasDiv && len(aligned) > 0 && numericAgreement(aligned[0].la, aligned[0].lb) {
		// Same literal value in the same slot ("14 characters") on the best-aligned claims:
		// a paraphrased duplicate rather than two sibling facts.
		f.dup += 0.12
	}
	if useVec && f.vecCos >= nearDupVectorCosine {
		f.dup = math.Max(f.dup, f.vecCos)
	}
	if f.entMis == 2 {
		// Both sides name different things (staging on `vega` vs production on `orione`):
		// complementary, not duplicated.
		f.dup *= 0.6
	}
	if f.sibling {
		f.conflict *= siblingPenalty
		f.dup *= siblingPenalty
	}
	f.shared = sharedEntityList(a, b)
	da, db := noteDate(a), noteDate(b)
	if f.la > 0 && f.lb > 0 {
		if x, y := lineDate(a, f.la), lineDate(b, f.lb); x != "" && y != "" {
			da, db = x, y
		}
	}
	switch {
	case da > db:
		f.newer = a.rel
	case db > da:
		f.newer = b.rel
	}
	return f
}

func lineDate(d *noteDoc, num int) string {
	for _, l := range d.lines {
		if l.num == num {
			return l.date
		}
	}
	return ""
}

func clamp01(x float64) float64 { return math.Max(0, math.Min(1, x)) }

// candidateSeeds runs Stage 2: inverted BM25 stem/entity postings and in-note links.
func (e *conflictEngine) candidateSeeds(ev map[string]*pairEvidence, dirty map[string]bool) {
	n := len(e.docs)
	maxDF := int(math.Max(2, math.Ceil(maxPostingFraction*float64(n))))
	postings := map[string][]int{}
	for i, d := range e.docs {
		seen := map[string]bool{}
		for s := range d.stems {
			seen["s:"+s] = true
		}
		for en := range d.entities {
			if !strings.HasPrefix(en, "link:") {
				seen["e:"+en] = true
			}
		}
		for k := range seen {
			postings[k] = append(postings[k], i)
		}
	}
	for _, list := range postings {
		if len(list) < 2 || len(list) > maxDF || len(list) > maxPostingList {
			continue
		}
		for x := 0; x < len(list); x++ {
			dx := dirty == nil || dirty[e.docs[list[x]].rel]
			for y := x + 1; y < len(list); y++ {
				if !dx && !dirty[e.docs[list[y]].rel] {
					continue // watermarked mode: only pairs touching a dirty note
				}
				k, _, _, _, _ := canonicalPair(e.docs[list[x]].rel, "", e.docs[list[y]].rel, "")
				if ev[k] == nil {
					ev[k] = &pairEvidence{}
				}
			}
		}
	}
	// In-note relative links (works without the SQLite graph).
	byBase := map[string][]*noteDoc{}
	for _, d := range e.docs {
		byBase["link:"+strings.ToLower(filepath.Base(d.rel))] = append(byBase["link:"+strings.ToLower(filepath.Base(d.rel))], d)
	}
	for _, d := range e.docs {
		for en := range d.entities {
			for _, t := range byBase[en] {
				if t.rel == d.rel {
					continue
				}
				k, _, _, _, _ := canonicalPair(d.rel, "", t.rel, "")
				if ev[k] == nil {
					ev[k] = &pairEvidence{}
				}
				ev[k].linked = true
			}
		}
	}
}

// loadChunkSpace runs Stage 1 input: active chunk vectors (float32 or SQ8) per eligible note.
func loadChunkSpace(db *sql.DB, vaultName string, eligible map[string]*noteDoc) (*chunkSpace, error) {
	rows, err := db.Query(`SELECT c.rel_path, c.line_start, c.emb_sq8, c.emb_sq8_scale, c.embedding
		FROM chunks c LEFT JOIN documents d ON d.id = c.doc_id
		WHERE c.vault_id = ? AND COALESCE(c.is_superseded, 0) = 0 AND COALESCE(d.is_archived, 0) = 0
		  AND (c.emb_sq8 IS NOT NULL OR c.embedding IS NOT NULL)
		ORDER BY c.id`, vaultName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cs := &chunkSpace{}
	dim := 0
	for rows.Next() {
		var rel string
		var line int
		var sq, f32 []byte
		var scale float64
		if rows.Scan(&rel, &line, &sq, &scale, &f32) != nil {
			continue
		}
		rel = normalizeRelPath(rel)
		if eligible[rel] == nil {
			continue
		}
		var v []float32
		if len(f32) >= 4 {
			v = index.DecodeFloat32s(f32)
		} else if len(sq) > 0 && scale > 0 {
			v = vecindex.DecodeSQ8(vecindex.BytesToCodes(sq), float32(scale))
		}
		if len(v) == 0 {
			continue
		}
		if dim == 0 {
			dim = len(v)
		} else if len(v) != dim {
			continue
		}
		cs.rel = append(cs.rel, rel)
		cs.line = append(cs.line, line)
		cs.vec = append(cs.vec, embed.Normalize(v))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	notes := map[string]bool{}
	for _, r := range cs.rel {
		notes[r] = true
	}
	if len(notes) < 2 {
		return nil, nil
	}
	if len(notes) >= minNotesForCentering {
		centerChunkVectors(cs.vec, dim)
	}
	return cs, nil
}

// centerChunkVectors removes the vault-mean direction (structural chunk headers lift every
// pair alike) and re-normalizes, so cosine is about content.
func centerChunkVectors(vecs [][]float32, dim int) {
	mean := make([]float64, dim)
	for _, v := range vecs {
		for k, x := range v {
			mean[k] += float64(x)
		}
	}
	for k := range mean {
		mean[k] /= float64(len(vecs))
	}
	for i, v := range vecs {
		out := make([]float32, dim)
		for k, x := range v {
			out[k] = x - float32(mean[k])
		}
		vecs[i] = embed.Normalize(out)
	}
}

func dot32(a, b []float32) float64 {
	var s float32
	for i := range a {
		s += a[i] * b[i]
	}
	return float64(s)
}

// chunkKNN computes chunk-level k-NN across distinct notes; query chunks are restricted to
// dirty notes when dirty is non-nil (watermarked nightly mode).
func chunkKNN(cs *chunkSpace, dirty map[string]bool, ev map[string]*pairEvidence) {
	type hit struct {
		j   int
		cos float64
	}
	for i := range cs.vec {
		if dirty != nil && !dirty[cs.rel[i]] {
			continue
		}
		var top []hit
		for j := range cs.vec {
			if cs.rel[j] == cs.rel[i] {
				continue
			}
			c := dot32(cs.vec[i], cs.vec[j])
			if len(top) < knnPerChunk {
				top = append(top, hit{j, c})
				sort.Slice(top, func(x, y int) bool { return top[x].cos > top[y].cos })
				continue
			}
			if c > top[len(top)-1].cos {
				top[len(top)-1] = hit{j, c}
				sort.Slice(top, func(x, y int) bool { return top[x].cos > top[y].cos })
			}
		}
		for _, h := range top {
			k, ca, _, _, _ := canonicalPair(cs.rel[i], "", cs.rel[h.j], "")
			p := ev[k]
			if p == nil {
				p = &pairEvidence{}
				ev[k] = p
			}
			if h.cos > p.vecCos {
				p.vecCos = h.cos
				if ca == cs.rel[i] {
					p.vecLA, p.vecLB = cs.line[i], cs.line[h.j]
				} else {
					p.vecLA, p.vecLB = cs.line[h.j], cs.line[i]
				}
			}
		}
	}
}

// loadGraphNeighbors adds 1-hop doc<->doc edges (links, part_of, decisions) and shared
// low-degree tag nodes from the SQLite graph (CUPMem Type II topology propagation).
func loadGraphNeighbors(db *sql.DB, vaultName string, eligible map[string]*noteDoc, ev map[string]*pairEvidence) {
	add := func(a, b string, linked bool) {
		a, b = normalizeRelPath(a), normalizeRelPath(b)
		if a == b || eligible[a] == nil || eligible[b] == nil {
			return
		}
		k, _, _, _, _ := canonicalPair(a, "", b, "")
		p := ev[k]
		if p == nil {
			p = &pairEvidence{}
			ev[k] = p
		}
		if linked {
			p.linked = true
		} else {
			p.tagged = true
		}
	}
	if rows, err := db.Query(`SELECT da.rel_path, dbb.rel_path FROM graph_edges e
		JOIN graph_nodes ns ON ns.id = e.src_id JOIN graph_nodes nd ON nd.id = e.dst_id
		JOIN documents da ON da.id = ns.doc_id JOIN documents dbb ON dbb.id = nd.doc_id
		WHERE e.vault_id = ? AND e.kind IN ('md_link','wikilink','part_of','decides')`, vaultName); err == nil {
		for rows.Next() {
			var a, b string
			if rows.Scan(&a, &b) == nil {
				add(a, b, true)
			}
		}
		rows.Close()
	}
	if rows, err := db.Query(`SELECT da.rel_path, dbb.rel_path FROM graph_edges e1
		JOIN graph_edges e2 ON e2.dst_id = e1.dst_id AND e2.src_id > e1.src_id AND e2.kind = 'has_tag'
		JOIN graph_nodes t ON t.id = e1.dst_id
		JOIN graph_nodes s1 ON s1.id = e1.src_id JOIN graph_nodes s2 ON s2.id = e2.src_id
		JOIN documents da ON da.id = s1.doc_id JOIN documents dbb ON dbb.id = s2.doc_id
		WHERE e1.vault_id = ? AND e1.kind = 'has_tag' AND t.degree BETWEEN 2 AND 8`, vaultName); err == nil {
		for rows.Next() {
			var a, b string
			if rows.Scan(&a, &b) == nil {
				add(a, b, false)
			}
		}
		rows.Close()
	}
}

func isDirtyNote(n vault.Note, opts CandidateOptions, explicit map[string]bool) bool {
	if explicit[n.RelPath] {
		return true
	}
	if opts.DirtySince.IsZero() {
		return false
	}
	if st, err := os.Stat(n.AbsPath); err == nil && st.ModTime().After(opts.DirtySince) {
		return true
	}
	if d := noteUpdatedDate(n); d != "" && d > opts.DirtySince.UTC().Format("2006-01-02") {
		return true
	}
	return false
}

// FindCandidatePairs surfaces pairs of distinct active notes likely holding conflicting or
// duplicated facts, using the v3 three-stage deterministic engine:
//
//  1. chunk k-NN over SQLite chunk vectors (emb_sq8 or float32, vault-centered), restricted to
//     dirty notes when DirtySince/DirtyPaths is set;
//  2. 1-hop topology expansion: SQLite graph links/tags, in-note links, and BM25-weighted
//     stem/entity postings across folders (works with embeddings stubbed or off);
//  3. conflict-prior scoring: similarity band + shared subject + divergence signals
//     (numeric/version/port mismatch, dated-bullet gaps, switch/negation cues, entity swaps),
//     penalising benign sibling notes about different named subjects.
//
// Method is "vector" when chunk vectors contributed, "keyword" otherwise.
func FindCandidatePairs(vaultName, vaultRoot string, opts CandidateOptions) ([]CandidatePair, error) {
	if opts.MaxPairs <= 0 {
		opts.MaxPairs = defaultMaxCandidatePairs
	}
	if opts.MinCosine <= 0 {
		opts.MinCosine = defaultMinCosine
	}
	notes, err := vault.WalkNotes(vaultName, vaultRoot)
	if err != nil {
		return nil, err
	}
	explicit := map[string]bool{}
	for _, p := range opts.DirtyPaths {
		explicit[normalizeRelPath(p)] = true
	}
	dirtyMode := !opts.DirtySince.IsZero() || len(explicit) > 0
	var docs []*noteDoc
	eligible := map[string]*noteDoc{}
	var active []vault.Note
	for _, n := range notes {
		if !isCuratorCandidateExcluded(n) && !isIndexHubNote(n.RelPath) {
			active = append(active, n)
		}
	}
	for i, d := range opts.cache.getAll(active) {
		d.dirty = dirtyMode && isDirtyNote(active[i], opts, explicit)
		docs = append(docs, d)
		eligible[d.rel] = d
	}
	if len(docs) < 2 {
		return nil, nil
	}
	var dirty map[string]bool
	if dirtyMode {
		dirty = map[string]bool{}
		for _, d := range docs {
			if d.dirty {
				dirty[d.rel] = true
			}
		}
		if len(dirty) == 0 {
			return nil, nil
		}
	}

	eng := newConflictEngine(docs)
	ev := map[string]*pairEvidence{}
	useVec := false
	if opts.DBPath != "" {
		if _, err := os.Stat(opts.DBPath); err == nil {
			if db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(opts.DBPath)+"?mode=ro&_pragma=busy_timeout(3000)"); err == nil {
				if cs, err := loadChunkSpace(db, vaultName, eligible); err == nil && cs != nil {
					chunkKNN(cs, dirty, ev)
					useVec = true
				}
				loadGraphNeighbors(db, vaultName, eligible, ev)
				db.Close()
			}
		}
	}
	eng.candidateSeeds(ev, dirty)

	var judged map[string]JudgedEntry
	if !opts.IgnoreJudged {
		judged = LoadJudgedPairs(vaultRoot)
	}
	method := "keyword"
	if useVec {
		method = "vector"
	}
	var out []CandidatePair
	for k, p := range ev {
		i := strings.Index(k, "|")
		a, b := eligible[k[:i]], eligible[k[i+1:]]
		if a == nil || b == nil {
			continue
		}
		if dirty != nil && !dirty[a.rel] && !dirty[b.rel] {
			continue
		}
		if !p.linked && p.vecCos < bandLowCosine && eng.cosine(a, b) < minPrefilterCosine {
			continue // cheap sparse-cosine gate before line alignment
		}
		f := eng.features(a, b, *p, useVec)
		kind, score := "", 0.0
		switch {
		case f.hasDiv && f.rel >= conflictMinRel && f.conflict >= conflictMinScore:
			kind, score = PairKindConflict, f.conflict
		case f.dup >= nearDupMinScore && !f.sibling:
			kind, score = PairKindNearDuplicate, f.dup
		default:
			continue
		}
		if !opts.IgnoreJudged && isPairFreshlyJudged(judged, a.rel, a.note.SHA256, b.rel, b.note.SHA256) {
			continue
		}
		sig := append([]string(nil), f.signals...)
		if kind == PairKindNearDuplicate {
			sig = append(sig, "near_duplicate")
		} else if useVec && f.vecCos > nearDupVectorCosine {
			sig = append(sig, "near_duplicate")
		}
		cp := CandidatePair{
			Vault: vaultName, NoteA: a.rel, NoteB: b.rel,
			Score:  math.Round(score*10000) / 10000,
			Method: method, Kind: kind, Signals: sig, SharedEntities: f.shared,
			LineA: f.la, LineB: f.lb, Newer: f.newer,
			ExcerptA: lineWindowExcerpt(a, f.la), ExcerptB: lineWindowExcerpt(b, f.lb),
			HashA: a.note.SHA256, HashB: b.note.SHA256,
		}
		if useVec {
			cp.Cosine = math.Round(p.vecCos*10000) / 10000
		}
		out = append(out, cp)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		if out[i].NoteA != out[j].NoteA {
			return out[i].NoteA < out[j].NoteA
		}
		return out[i].NoteB < out[j].NoteB
	})
	if len(out) > opts.MaxPairs {
		out = out[:opts.MaxPairs]
	}
	return out, nil
}

// lineWindowExcerpt returns the note body when short, else a window around line num.
func lineWindowExcerpt(d *noteDoc, num int) string {
	body := strings.TrimSpace(d.note.Body)
	if utf8.RuneCountInString(body) <= maxExcerptRunes || num <= 0 {
		return trimRunes(body, maxExcerptRunes)
	}
	lines := strings.Split(d.note.Raw, "\n")
	lo, hi := max(0, num-1-chunksPerExcerpt*2), min(len(lines), num+chunksPerExcerpt*4)
	return trimRunes(strings.Join(lines[lo:hi], "\n"), maxExcerptRunes)
}

func trimRunes(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	n := 0
	for i := range s {
		if n == maxRunes {
			return strings.TrimSpace(s[:i])
		}
		n++
	}
	return s
}

var reUpdatedHeader = regexp.MustCompile(`(?i)^\s*(?:updated|aggiornat[oa])\s*:\s*\S*?(\d{4}-\d{2}-\d{2})`)

// noteUpdatedDate returns the note's updated/Aggiornato date (YAML frontmatter or the
// lightweight header in the first lines), or "".
func noteUpdatedDate(n vault.Note) string {
	if d := reISODate.FindString(n.Updated); d != "" {
		return d
	}
	lines := strings.SplitN(n.Raw, "\n", 20)
	for _, l := range lines {
		if m := reUpdatedHeader.FindStringSubmatch(l); m != nil {
			return m[1]
		}
	}
	return ""
}
