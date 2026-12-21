// Package search implements memtwig's 4-channel hybrid retrieval: BM25F over a
// 6-column FTS5 index (+ IT/EN Snowball stems and a metadata trigram rescue),
// Extended RaBitQ hot-plane candidates rescored with exact SQ8 cosine, CSR
// Personalized PageRank over the derived Markdown graph, and a calibrated
// query-adaptive convex combination, followed by bi-temporal / status / recency
// post-ranking and MemPursuit-style multi-hop evidence selection.
package search

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/embed"
	"github.com/memtwig/memtwig/internal/graph"
	"github.com/memtwig/memtwig/internal/index"
	"github.com/memtwig/memtwig/internal/rerank"
	"github.com/memtwig/memtwig/internal/scope"
	"github.com/memtwig/memtwig/internal/vecindex"
)

// Result is one retrieved chunk. Fields after Cosine are additive v2 metadata.
type Result struct {
	Vault       string  `json:"vault"`
	Path        string  `json:"path"`
	Title       string  `json:"title"`
	Heading     string  `json:"heading"`
	Snippet     string  `json:"snippet"`
	Score       float64 `json:"score"`
	Cosine      float64 `json:"cosine,omitempty"`
	Status      string  `json:"status,omitempty"`
	UpdatedAt   string  `json:"updated_at,omitempty"`
	HeadingPath string  `json:"heading_path,omitempty"`
	LineStart   int     `json:"line_start,omitempty"`
	LineEnd     int     `json:"line_end,omitempty"`
	DocID       int64   `json:"doc_id,omitempty"`
	Trust       string  `json:"trust,omitempty"`
	EventDate   string  `json:"event_date,omitempty"`
	IsArchived  bool    `json:"is_archived,omitempty"`
	// ChunkSHA is the chunk content hash (session dedup / telemetry key); never serialized.
	ChunkSHA string `json:"-"`
}

// Options tunes one query. Every v2 field is optional; zero values keep defaults.
type Options struct {
	TopK        int
	NoVectors   bool
	MaxChars    int
	RequireGate bool
	// QueryVector, when set, is the precomputed query embedding: the vector branch uses it
	// instead of calling the provider (cloud embeds outside the tenant lock).
	QueryVector []float32

	// AsOf (YYYY-MM-DD or YYYY-MM) time-travels: only facts valid at that date,
	// including the cold archive/ partition.
	AsOf string
	// Since / Until (YYYY-MM-DD, Until exclusive) keep chunks whose event date
	// (or note update) falls in the window.
	Since, Until string
	// PathPrefix restricts results to notes under this vault-relative prefix.
	PathPrefix string
	// IncludeArchive searches the cold archive/ partition and superseded facts too.
	IncludeArchive bool
	// TokenBudget (approx. tokens, ~4 chars each) caps the total snippet size.
	TokenBudget int
	// FusionMode: "cc" (default, calibrated convex combination) or "rrf".
	FusionMode string
	// ExcludeStatuses skips notes whose frontmatter status matches any listed
	// normalized status (e.g. "parked", "closed") when not in historical mode.
	ExcludeStatuses []string
	// ContextTerms supplies optional prior-turn entities (e.g. hook Stage B
	// coreference) without breaking strict FTS5 matching or inflating query
	// coverage denominators on the primary prompt.
	ContextTerms []string
	// Reranker overrides the cross-encoder built from cfg.Reranker (tests, callers
	// that cache a client). NoRerank disables the reranking stage entirely.
	Reranker rerank.Reranker
	NoRerank bool
}

const (
	lexLimit      = 100
	vecCandidates = vecindex.DefaultCandidates
	pursuitPool   = 60
	maxPerDoc     = 2
)

var (
	courtesyRe = regexp.MustCompile(`(?i)^(?:(?:grazie(?:\s+mille|\s+tanto)?|ciao|ok|okay|va\s+bene|vai|s[iì]|no|certo|perfetto|esatto|capito|ricevuto|buonanotte|buongiorno|buonasera|quindi|dai|bene|top|ottimo|procedi|continua|fatto|pure|allora|a\s+dopo|hey|hi|hello|yo|thanks?(?:\s+a\s+lot)?|ty|thx|yes|yep|yup|yeah|nope|nah|k|kk|sure|cool|great|nice|awesome|sweet|gotcha|all\s+good|sounds?\s+good|go\s+ahead|continue|proceed|got\s+it|done|alright|later|nvm|never\s*mind)[\s,.!?;:"'\x{2026}]*)+$`)

	correctionRe = regexp.MustCompile(`(?i)(?:^\s*no[,;:.!]|\bsmettila\b|\bti\s+(?:avevo|ho)\s+(?:detto|chiesto)\b|\bla\s+prossima\s+volta\b|\bhai\s+(?:sbagliato|dimenticato|fatto\s+male)\b|\bnon\s+va\s+bene\b|\bnon\s+(?:e|è)\s+(?:cos[iì]|vero)\b|\bstop\s+(?:doing|using|writing|adding)\b|\bnext\s+time\b|\bi\s+(?:already\s+)?told\s+you\b|\byou\s+(?:forgot|missed|got\s+that\s+wrong)\b|\bdon['’]?t\s+(?:do|use|write|add)\s+(?:that|this|it)\s+anymore\b)`)
)

// IsCourtesy returns true if the prompt is pure filler/courtesy that should not trigger memory injection.
func IsCourtesy(prompt string) bool {
	p := strings.TrimSpace(prompt)
	if p == "" {
		return true
	}
	return courtesyRe.MatchString(p)
}

// IsCorrection returns true if the user message looks like a correction to persist.
func IsCorrection(prompt string) bool {
	return correctionRe.MatchString(prompt)
}

type cand struct {
	id         int64
	docID      int64
	vault      string
	rel        string
	title      string
	heading    string
	hpath      string
	content    string
	stems      string
	strict     bool // matched the all-terms (AND) lexical expression
	cold       bool // archived chunk admitted by the non-historical cold fallback
	lineStart  int
	lineEnd    int
	eventDate  string
	validFrom  string
	validUntil string
	superseded bool
	archived   bool
	status     string
	updated    string
	trust      string
	folder     string
	sourceKind string
	sha        string

	bm25    float64 // -bm25() (higher is better), 0 when no lexical match
	lexical bool
	near    bool
	cos     float64
	hasCos  bool
	sLex    float64
	sDense  float64
	sGraph  float64
	graphOK bool
	score   float64
	vec     []float32
	toks    map[string]bool
}

// Query runs the hybrid search strictly scoped to activeVaults.
func Query(ctx context.Context, st *index.Store, cfg *config.Config, activeVaults []scope.ActiveVault, query string, opts Options) ([]Result, string, error) {
	if len(activeVaults) == 0 {
		return nil, "", nil
	}
	if opts.TopK <= 0 {
		opts.TopK = cfg.Retrieval.DefaultTopK
	}
	if opts.TopK <= 0 {
		opts.TopK = 5
	}
	if opts.MaxChars <= 0 {
		opts.MaxChars = cfg.Retrieval.MaxSnippetChars
	}
	if opts.MaxChars <= 0 {
		opts.MaxChars = 400
	}
	if opts.RequireGate && IsCourtesy(query) {
		return nil, "", nil
	}
	qt := analyzeQuery(query)
	if opts.RequireGate && len(qt.terms) == 0 && len(qt.phrases) == 0 {
		return nil, "", nil
	}
	now := time.Now().UTC()
	ti := ParseTemporal(query, now)
	historical := ti.Historical || opts.IncludeArchive || opts.AsOf != ""
	f := filterSpec{historical: historical, pathPrefix: strings.TrimPrefix(opts.PathPrefix, "/"), since: opts.Since, until: opts.Until}
	if !historical && len(opts.ExcludeStatuses) > 0 {
		f.excludeStatuses = make(map[string]bool, len(opts.ExcludeStatuses))
		for _, s := range opts.ExcludeStatuses {
			if ls := strings.ToLower(strings.TrimSpace(s)); ls != "" {
				f.excludeStatuses[ls] = true
			}
		}
	}
	if opts.AsOf != "" {
		f.asOfFrom, f.asOfTo = asOfRange(opts.AsOf)
	} else if ti.Historical && ti.Since != "" {
		f.asOfFrom, f.asOfTo = ti.Since, ti.Until // validity must overlap the named period
	}

	vaultMap := map[string]scope.ActiveVault{}
	var vaultNames []string
	for _, av := range activeVaults {
		vaultMap[av.Name] = av
		vaultNames = append(vaultNames, av.Name)
	}
	allowed := func(c *cand) bool {
		av, ok := vaultMap[c.vault]
		if !ok || !av.AllowsPath(c.rel) {
			return false
		}
		if f.pathPrefix != "" && !strings.HasPrefix(c.rel, f.pathPrefix) {
			return false
		}
		return f.keep(c)
	}

	cands := map[int64]*cand{}
	var warn string

	// 1. Lexical channel: BM25F (AND -> NEAR bonus -> relaxed quorum OR -> trigram rescue).
	strict, relaxed, nGroups := qt.ftsExprs()
	if strict != "" {
		ids, err := lexical(ctx, st, strict, vaultNames, f)
		if err != nil {
			return nil, "", err
		}
		if near := qt.nearExpr(); near != "" {
			if nearIDs, err := lexical(ctx, st, near, vaultNames, f); err == nil {
				for id := range nearIDs {
					if _, ok := ids[id]; ok {
						ids[id] = ids[id] * 1.15
					}
				}
			}
		}
		strictIDs := make(map[int64]bool, len(ids))
		for id := range ids {
			strictIDs[id] = true
		}
		if len(ids) < 3 && nGroups > 1 {
			if more, err := lexical(ctx, st, relaxed, vaultNames, f); err == nil {
				for id, sc := range more {
					if _, ok := ids[id]; !ok {
						ids[id] = sc * 0.8 // partial matches rank below full matches
					}
				}
			}
		}
		for id, sc := range ids {
			cands[id] = &cand{id: id, bm25: sc, lexical: true, strict: strictIDs[id]}
		}
		// Cold-partition fallback: when no live note matches every query term, archived
		// notes that do (strict AND only) compete at a heavy status penalty, so a fact that
		// only survives in archive/ is findable without the query saying "archivio", while
		// a live match keeps the default view strictly current.
		if !historical && len(strictIDs) == 0 {
			cf := f
			cf.coldOnly = true
			if cold, err := lexical(ctx, st, strict, vaultNames, cf); err == nil {
				for id, sc := range cold {
					if _, ok := cands[id]; !ok {
						cands[id] = &cand{id: id, bm25: sc, lexical: true, strict: true, cold: true}
					}
				}
			}
		}
		if len(ids) < 3 {
			for id, sc := range trigramRescue(ctx, st, qt, vaultNames, f) {
				if _, ok := cands[id]; !ok {
					cands[id] = &cand{id: id, bm25: sc, lexical: true}
				}
			}
		}
	}
	// 1b. Optional structured context terms (e.g. Stage B coreference): boost
	// or rescue anaphoric queries without poisoning strict FTS5 or coverage.
	var ctxTermsClean []string
	for _, t := range opts.ContextTerms {
		if tt := strings.TrimSpace(t); tt != "" {
			ctxTermsClean = append(ctxTermsClean, tt)
		}
	}
	if len(ctxTermsClean) > 0 {
		ctxQuery := strings.TrimSpace(query + " " + strings.Join(ctxTermsClean, " "))
		ctxQT := analyzeQuery(ctxQuery)
		ctxStrict, ctxRelaxed, ctxGroups := ctxQT.ftsExprs()
		if ctxStrict != "" {
			if ctxIDs, err := lexical(ctx, st, ctxStrict, vaultNames, f); err == nil {
				for id, sc := range ctxIDs {
					if existing, ok := cands[id]; ok {
						if sc > existing.bm25 {
							existing.bm25 = sc
						}
					} else {
						cands[id] = &cand{id: id, bm25: sc * 0.9, lexical: true, strict: true}
					}
				}
			}
			// If the user prompt itself had no strict hits (typical anaphoric follow-up),
			// allow relaxed context matching using the context-augmented query terms.
			if len(cands) < 3 && ctxGroups > 1 && ctxRelaxed != "" {
				if more, err := lexical(ctx, st, ctxRelaxed, vaultNames, f); err == nil {
					for id, sc := range more {
						if _, ok := cands[id]; !ok {
							cands[id] = &cand{id: id, bm25: sc * 0.75, lexical: true, strict: true}
						}
					}
				}
			}
		}
	}

	// 2. Dense channel: Extended RaBitQ top-100 -> exact SQ8 (or legacy float32) cosine.
	hot := st.Hot(ctx)
	var qv []float32
	useVec := !opts.NoVectors
	if useVec && len(opts.QueryVector) > 0 {
		qv = opts.QueryVector
	} else if useVec {
		prov := embed.New(cfg.Embeddings)
		if prov.Name() != "none" {
			embedText := query
			if len(ctxTermsClean) > 0 && len(qt.terms) <= 6 {
				embedText = strings.TrimSpace(query + " " + strings.Join(ctxTermsClean, " "))
			}
			v, err := embed.EmbedQuery(ctx, prov, embedText)
			if err != nil {
				warn = fmt.Sprintf("embeddings unavailable (%v), falling back to BM25", err)
			} else {
				qv = v
			}
		}
	}
	plane := hot.Plane
	if len(qv) > 0 && (plane == nil || plane.Dim != len(qv)) {
		if plane != nil {
			warn = fmt.Sprintf("query embedding has %d dims but the index holds %d: vector channel skipped (re-index after changing models)", len(qv), plane.Dim)
		}
		qv = nil
	}
	if len(qv) > 0 {
		filt := &vecindex.Filter{VaultAllowed: plane.VaultMask(vaultNames)}
		if !historical {
			filt.ExcludeFlags = vecindex.FlagSuperseded
		}
		for _, c := range plane.Rescore(qv, plane.Search(qv, vecCandidates, filt)) {
			if x, ok := cands[c.ChunkID]; ok {
				x.cos, x.hasCos = float64(c.Score), true
			} else {
				cands[c.ChunkID] = &cand{id: c.ChunkID, cos: float64(c.Score), hasCos: true}
			}
		}
		// EAHR: exact cosine for lexical candidates missing from the dense top-100.
		for _, x := range cands {
			if !x.hasCos {
				if r, ok := plane.RowOf(x.id); ok {
					x.cos, x.hasCos = float64(plane.Cosine(int(r), qv)), true
				}
			}
		}
	}

	if err := hydrate(ctx, st, cands); err != nil {
		return nil, warn, err
	}
	for id, c := range cands {
		if c.rel == "" || !allowed(c) {
			delete(cands, id)
			continue
		}
		// Abstention gate: a chunk reached only through the relaxed OR / trigram rescue
		// (never an all-terms match) must cover about a third of a multi-term query.
		// Otherwise one incidental shared word ("cost", "codes", "visita") in a 4-5 term
		// off-topic question turns into a confident-looking hit.
		if c.lexical && !c.strict && nGroups >= 2 && qt.coverage(c.title+"\n"+c.hpath+"\n"+c.content, c.stems) < minRelaxedCoverage {
			if !c.hasCos {
				delete(cands, id)
			} else {
				c.lexical, c.bm25 = false, 0 // keep only its dense evidence (gated below)
			}
		}
	}

	// Vector-only gate: empirical noise floor (or configured threshold on small vaults).
	threshold := cfg.Embeddings.CosineThreshold
	if threshold <= 0 {
		threshold = 0.45
	}
	floorOf := func(vault string) (float64, bool) {
		if nf, ok := plane.NoiseFloor(vault); ok {
			return float64(nf), true
		}
		return threshold, false
	}
	globalTop1 := 0.0
	for _, c := range cands {
		if c.hasCos && c.cos > globalTop1 {
			globalTop1 = c.cos
		}
	}
	for id, c := range cands {
		if c.lexical || !c.hasCos {
			continue
		}
		gate, empirical := floorOf(c.vault)
		if empirical {
			gate = math.Max(gate, globalTop1-0.18)
		}
		if c.cos < gate {
			delete(cands, id)
		}
	}

	// 3. Graph channel: CSR Personalized PageRank seeded by lexical, dense and entity hits.
	gw := cfg.Retrieval.GraphWeight
	if gw == 0 {
		gw = 0.15
	}
	if gw > 0 && hot.Graph != nil && hot.Graph.CSR.NumNodes() > 0 {
		graphChannel(ctx, st, hot.Graph, cands, qt, ctxTermsClean, vaultNames, historical, allowed)
	} else {
		gw = 0
	}

	// 4. Fusion.
	alpha := qt.alpha()
	if len(qv) == 0 {
		alpha = 0
	}
	maxBM := 0.0
	for _, c := range cands {
		maxBM = math.Max(maxBM, c.bm25)
	}
	for _, c := range cands {
		if c.bm25 > 0 && maxBM > 0 {
			c.sLex = math.Log1p(c.bm25) / math.Log1p(maxBM)
		}
		if c.hasCos {
			nf, empirical := floorOf(c.vault)
			if !empirical {
				nf -= 0.15
			}
			den := math.Max(globalTop1, nf+0.15) - nf
			c.sDense = clamp01((c.cos - nf) / den)
		}
	}
	mode := strings.ToLower(opts.FusionMode)
	if mode == "" {
		mode = strings.ToLower(cfg.Retrieval.Fusion)
	}
	if mode == "rrf" {
		fuseRRF(cands, cfg.Retrieval.RRFK, gw)
	} else {
		for _, c := range cands {
			cc := alpha*c.sDense + (1-alpha)*c.sLex
			c.score = (1-gw)*cc + gw*c.sGraph
		}
	}

	// 4b. Optional confidence-gated cross-encoder rerank (position-aware blending).
	if w := applyRerank(ctx, cfg, opts, query, cands, len(qv) > 0); w != "" {
		if warn != "" {
			warn += "; "
		}
		warn += w
	}

	// 5. Bi-temporal, status, intent, recency, and bounded usage telemetry post-ranking.
	var telW map[int64]float64
	if !historical && len(cands) > 0 {
		telW = telemetryWeights(ctx, st, cands)
	}
	for _, c := range cands {
		tw := 1.0
		if w, ok := telW[c.id]; ok {
			tw = w
		}
		c.score *= statusWeight(c, historical) * recencyWeight(c, now, historical) * intentWeight(c, ti) * tw
	}

	list := make([]*cand, 0, len(cands))
	for _, c := range cands {
		if c.score > 0 {
			list = append(list, c)
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].score != list[j].score {
			return list[i].score > list[j].score
		}
		if list[i].rel != list[j].rel {
			return list[i].rel < list[j].rel
		}
		return list[i].id < list[j].id
	})
	if len(list) > pursuitPool {
		list = list[:pursuitPool]
	}

	// 6. MemPursuit multi-hop selection + structure-preserving snippets.
	if len(qv) > 0 && plane != nil {
		for _, c := range list {
			if r, ok := plane.RowOf(c.id); ok {
				c.vec = plane.Vector(int(r))
			}
		}
	}
	selected := pursue(list, qv, qt, opts.TopK, opts.TokenBudget, opts.MaxChars)
	sort.SliceStable(selected, func(i, j int) bool { return selected[i].score > selected[j].score })

	out := make([]Result, 0, len(selected))
	for _, c := range selected {
		r := Result{
			Vault: c.vault, Path: c.rel, Title: c.title, Heading: c.heading,
			Snippet: makeSnippet(c.content, opts.MaxChars, qt), Score: c.score,
			Status: c.status, UpdatedAt: c.updated, HeadingPath: c.hpath, LineStart: c.lineStart, LineEnd: c.lineEnd,
			DocID: c.docID, Trust: c.trust, EventDate: c.eventDate, IsArchived: c.archived, ChunkSHA: c.sha,
		}
		if c.hasCos {
			r.Cosine = c.cos
		}
		out = append(out, r)
	}
	return out, warn, nil
}

func clamp01(x float64) float64 {
	if x < 0 {
		return 0
	}
	if x > 1 {
		return 1
	}
	return x
}

// filterSpec holds the temporal / partition filters shared by SQL and Go checks.
type filterSpec struct {
	historical       bool
	coldOnly         bool // archived (cold partition) notes only, live superseded lines still excluded
	pathPrefix       string
	since, until     string
	asOfFrom, asOfTo string // validity must overlap [asOfFrom, asOfTo)
	excludeStatuses  map[string]bool
}

func (f filterSpec) sql() (string, []any) {
	var w []string
	var args []any
	if f.coldOnly {
		w = append(w, "d.is_archived = 1")
	} else if !f.historical {
		w = append(w, "d.is_archived = 0", "c.is_superseded = 0")
	}
	if !f.historical && len(f.excludeStatuses) > 0 {
		sts := make([]string, 0, len(f.excludeStatuses))
		for s := range f.excludeStatuses {
			sts = append(sts, s)
		}
		sort.Strings(sts)
		ph := make([]string, len(sts))
		for i, s := range sts {
			ph[i] = "?"
			args = append(args, s)
		}
		w = append(w, "LOWER(d.status) NOT IN ("+strings.Join(ph, ",")+")")
	}
	if f.asOfFrom != "" {
		w = append(w, "c.valid_from < ?", "(c.valid_until > ? OR (c.valid_until = c.valid_from AND c.valid_from >= ?))")
		args = append(args, f.asOfTo, f.asOfFrom, f.asOfFrom)
	}
	if f.since != "" {
		w = append(w, "COALESCE(NULLIF(c.event_date, ''), NULLIF(d.updated_at, ''), c.valid_from) >= ?")
		args = append(args, f.since)
	}
	if f.until != "" {
		w = append(w, "COALESCE(NULLIF(c.event_date, ''), NULLIF(d.updated_at, ''), c.valid_from) < ?")
		args = append(args, f.until)
	}
	if f.pathPrefix != "" {
		w = append(w, "c.rel_path LIKE ? ESCAPE '\\'")
		args = append(args, likeEscape(f.pathPrefix)+"%")
	}
	if len(w) == 0 {
		return "", nil
	}
	return " AND " + strings.Join(w, " AND "), args
}

func (f filterSpec) keep(c *cand) bool {
	// Outside historical mode the cold partition is reachable only through the lexical
	// cold fallback (c.cold), which never admits superseded lines of live notes.
	if !f.historical && !c.cold && (c.superseded || c.archived) {
		return false
	}
	if !f.historical && len(f.excludeStatuses) > 0 && f.excludeStatuses[strings.ToLower(strings.TrimSpace(c.status))] {
		return false
	}
	if f.asOfFrom != "" && !(c.validFrom < f.asOfTo && (c.validUntil > f.asOfFrom || (c.validUntil == c.validFrom && c.validFrom >= f.asOfFrom))) {
		return false
	}
	ev := firstNonEmpty(c.eventDate, c.updated, c.validFrom)
	if f.since != "" && ev < f.since {
		return false
	}
	if f.until != "" && ev >= f.until {
		return false
	}
	return true
}

func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

var reYearMonth = regexp.MustCompile(`^\d{4}-\d{2}$`)

// asOfRange converts AsOf into a validity window: a day is a point [d, d+1), a
// month covers the whole month.
func asOfRange(asOf string) (string, string) {
	asOf = strings.TrimSpace(asOf)
	if reYearMonth.MatchString(asOf) {
		if t, err := time.Parse("2006-01", asOf); err == nil {
			return day(t), day(t.AddDate(0, 1, 0))
		}
	}
	if t, err := time.Parse("2006-01-02", asOf); err == nil {
		return day(t), day(t.AddDate(0, 0, 1))
	}
	if t, err := time.Parse(time.RFC3339, asOf); err == nil {
		t = t.UTC()
		return day(t), day(t.AddDate(0, 0, 1))
	}
	return asOf, asOf + "\xff"
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func vaultIn(names []string) (string, []any) {
	ph := make([]string, len(names))
	args := make([]any, len(names))
	for i, n := range names {
		ph[i], args[i] = "?", n
	}
	return strings.Join(ph, ","), args
}

// lexical runs one BM25F FTS5 query and returns chunk id -> -bm25 (higher better).
func lexical(ctx context.Context, st *index.Store, expr string, vaults []string, f filterSpec) (map[int64]float64, error) {
	in, args := vaultIn(vaults)
	extra, extraArgs := f.sql()
	q := `SELECT c.id, bm25(chunks_fts, 4.0, 6.0, 4.0, 5.0, 1.0, 0.5) AS s
		FROM chunks_fts JOIN chunks c ON c.id = chunks_fts.rowid JOIN documents d ON d.id = c.doc_id
		WHERE chunks_fts MATCH ? AND c.vault_id IN (` + in + `)` + extra + `
		ORDER BY s LIMIT ` + fmt.Sprint(lexLimit)
	all := append([]any{expr}, args...)
	all = append(all, extraArgs...)
	rows, err := st.DB.QueryContext(ctx, q, all...)
	if err != nil {
		if strings.Contains(err.Error(), "fts5") || strings.Contains(err.Error(), "syntax") {
			return map[int64]float64{}, nil // malformed user query: degrade, never fail
		}
		return nil, err
	}
	defer rows.Close()
	out := map[int64]float64{}
	for rows.Next() {
		var id int64
		var s float64
		if rows.Scan(&id, &s) == nil {
			out[id] = math.Max(-s, 1e-6)
		}
	}
	return out, rows.Err()
}

// trigramRescue matches query substrings against note metadata (path, title,
// tags, summary) and returns each matching note's first live chunk.
func trigramRescue(ctx context.Context, st *index.Store, qt queryTerms, vaults []string, f filterSpec) map[int64]float64 {
	var parts []string
	for _, t := range append(append([]string{}, qt.phrases...), qt.terms...) {
		c := strings.TrimSpace(ftsUnsafe.Replace(t))
		if len([]rune(c)) >= 3 {
			parts = append(parts, `"`+c+`"`)
		}
	}
	if len(parts) == 0 {
		return nil
	}
	in, args := vaultIn(vaults)
	extra, extraArgs := f.sql()
	q := `SELECT MIN(c.id), COUNT(*) FROM docs_trigram t JOIN documents d ON d.id = t.rowid JOIN chunks c ON c.doc_id = d.id
		WHERE docs_trigram MATCH ? AND d.vault_id IN (` + in + `)` + extra + ` GROUP BY d.id LIMIT 20`
	all := append([]any{strings.Join(parts, " OR ")}, args...)
	all = append(all, extraArgs...)
	rows, err := st.DB.QueryContext(ctx, q, all...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := map[int64]float64{}
	for rows.Next() {
		var id int64
		var n int
		if rows.Scan(&id, &n) == nil {
			out[id] = 0.5
		}
	}
	return out
}

// hydrate loads chunk + document metadata for every candidate.
func hydrate(ctx context.Context, st *index.Store, cands map[int64]*cand) error {
	ids := make([]int64, 0, len(cands))
	for id := range cands {
		ids = append(ids, id)
	}
	for start := 0; start < len(ids); start += 400 {
		end := min(start+400, len(ids))
		ph := make([]string, end-start)
		args := make([]any, end-start)
		for i, id := range ids[start:end] {
			ph[i], args[i] = "?", id
		}
		rows, err := st.DB.QueryContext(ctx, `SELECT c.id, c.doc_id, c.vault_id, c.rel_path, c.title, c.heading, c.heading_path, c.content, c.stems,
			c.line_start, c.line_end, c.event_date, c.valid_from, c.valid_until, c.is_superseded, d.is_archived, d.status, d.updated_at, d.trust, d.folder, c.source_kind, c.chunk_sha256
			FROM chunks c JOIN documents d ON d.id = c.doc_id WHERE c.id IN (`+strings.Join(ph, ",")+`)`, args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id int64
			var sup, arch int
			var tmp cand
			if err := rows.Scan(&id, &tmp.docID, &tmp.vault, &tmp.rel, &tmp.title, &tmp.heading, &tmp.hpath, &tmp.content, &tmp.stems,
				&tmp.lineStart, &tmp.lineEnd, &tmp.eventDate, &tmp.validFrom, &tmp.validUntil, &sup, &arch, &tmp.status, &tmp.updated, &tmp.trust, &tmp.folder, &tmp.sourceKind, &tmp.sha); err != nil {
				continue
			}
			c := cands[id]
			tmp.id, tmp.bm25, tmp.lexical, tmp.cos, tmp.hasCos = c.id, c.bm25, c.lexical, c.cos, c.hasCos
			tmp.strict, tmp.cold = c.strict, c.cold
			tmp.superseded, tmp.archived = sup != 0, arch != 0
			*c = tmp
		}
		rows.Close()
	}
	return nil
}

// graphChannel seeds PPR from the strongest lexical / dense candidates and exact
// entity / tag matches, then scores candidate notes (and adds graph-only notes
// reached through links: zero-LLM multi-hop).
func graphChannel(ctx context.Context, st *index.Store, gi *index.GraphIndex, cands map[int64]*cand, qt queryTerms, ctxTerms []string, vaults []string, historical bool, allowed func(*cand) bool) {
	type docSeed struct {
		doc int64
		w   float64
	}
	var lex, dense []docSeed
	bestLex, bestDense := map[int64]float64{}, map[int64]float64{}
	for _, c := range cands {
		if c.bm25 > bestLex[c.docID] {
			bestLex[c.docID] = c.bm25
		}
		if c.hasCos && c.cos > bestDense[c.docID] {
			bestDense[c.docID] = c.cos
		}
	}
	for d, w := range bestLex {
		lex = append(lex, docSeed{d, w})
	}
	for d, w := range bestDense {
		dense = append(dense, docSeed{d, w})
	}
	byW := func(s []docSeed) {
		sort.Slice(s, func(i, j int) bool {
			if s[i].w != s[j].w {
				return s[i].w > s[j].w
			}
			return s[i].doc < s[j].doc
		})
	}
	byW(lex)
	byW(dense)
	var seeds []graph.Seed
	add := func(list []docSeed, scale float64) {
		if len(list) == 0 {
			return
		}
		top := list[0].w
		for i := 0; i < len(list) && i < 5; i++ {
			if n, ok := gi.DocNode[list[i].doc]; ok && top > 0 {
				seeds = append(seeds, graph.Seed{Node: n, Weight: float32(scale * list[i].w / top)})
			}
		}
	}
	add(lex, 1.0)
	add(dense, 0.5)
	for _, v := range vaults {
		for _, t := range append(append([]string{}, qt.terms...), qt.phrases...) {
			if n, ok := gi.TagNode(v, t); ok {
				seeds = append(seeds, graph.Seed{Node: n, Weight: 1})
			}
			if len([]rune(t)) >= 4 {
				for _, n := range gi.EntityNodes(v, t) {
					seeds = append(seeds, graph.Seed{Node: n, Weight: 1})
				}
			}
		}
		for _, t := range ctxTerms {
			lt := strings.ToLower(strings.TrimSpace(t))
			if lt == "" {
				continue
			}
			if n, ok := gi.TagNode(v, lt); ok {
				seeds = append(seeds, graph.Seed{Node: n, Weight: 0.7})
			}
			if len([]rune(lt)) >= 4 {
				for _, n := range gi.EntityNodes(v, lt) {
					seeds = append(seeds, graph.Seed{Node: n, Weight: 0.7})
				}
			}
		}
	}
	if len(seeds) == 0 {
		return
	}
	ws := gi.CSR.AcquireWorkspace()
	defer gi.CSR.ReleaseWorkspace(ws)
	ppr := gi.CSR.PPR(seeds, historical, graph.DefaultDamping, graph.DefaultIterations, ws)
	if ppr == nil {
		return
	}
	// Normalize over document nodes of the candidate set + top graph-only notes.
	type scored struct {
		doc int64
		p   float32
	}
	var extra []scored
	have := map[int64]bool{}
	for _, c := range cands {
		have[c.docID] = true
	}
	for n, p := range ppr {
		if p <= 0 {
			continue
		}
		d := gi.NodeDoc[n]
		if d != 0 && !have[d] {
			extra = append(extra, scored{d, p})
		}
	}
	sort.Slice(extra, func(i, j int) bool {
		if extra[i].p != extra[j].p {
			return extra[i].p > extra[j].p
		}
		return extra[i].doc < extra[j].doc
	})
	if len(extra) > 10 {
		extra = extra[:10]
	}
	if len(extra) > 0 {
		added := map[int64]*cand{}
		for _, e := range extra {
			if id := firstChunkOf(ctx, st, e.doc, historical); id != 0 {
				if _, ok := cands[id]; !ok {
					added[id] = &cand{id: id}
				}
			}
		}
		if hydrate(ctx, st, added) == nil {
			for id, c := range added {
				if c.rel != "" && allowed(c) {
					cands[id] = c
				}
			}
		}
	}
	var maxP float32
	for _, c := range cands {
		if n, ok := gi.DocNode[c.docID]; ok && ppr[n] > maxP {
			maxP = ppr[n]
		}
	}
	if maxP <= 0 {
		return
	}
	for _, c := range cands {
		if n, ok := gi.DocNode[c.docID]; ok {
			c.sGraph = float64(ppr[n] / maxP)
			c.graphOK = true
		}
	}
}

func firstChunkOf(ctx context.Context, st *index.Store, docID int64, historical bool) int64 {
	q := `SELECT id FROM chunks WHERE doc_id = ? AND is_superseded = 0 ORDER BY line_start, id LIMIT 1`
	if historical {
		q = `SELECT id FROM chunks WHERE doc_id = ? ORDER BY line_start, id LIMIT 1`
	}
	var id int64
	_ = st.DB.QueryRowContext(ctx, q, docID).Scan(&id)
	return id
}

// fuseRRF is the legacy reciprocal-rank fusion (kept for A/B via FusionMode "rrf").
func fuseRRF(cands map[int64]*cand, k int, gw float64) {
	if k <= 0 {
		k = 60
	}
	rank := func(key func(*cand) float64) map[int64]int {
		var l []*cand
		for _, c := range cands {
			if key(c) > 0 {
				l = append(l, c)
			}
		}
		sort.Slice(l, func(i, j int) bool {
			if key(l[i]) != key(l[j]) {
				return key(l[i]) > key(l[j])
			}
			return l[i].id < l[j].id
		})
		m := map[int64]int{}
		for i, c := range l {
			m[c.id] = i + 1
		}
		return m
	}
	lr := rank(func(c *cand) float64 { return c.bm25 })
	dr := rank(func(c *cand) float64 { return c.sDense })
	gr := rank(func(c *cand) float64 { return c.sGraph })
	for _, c := range cands {
		var s float64
		if r, ok := lr[c.id]; ok {
			s += 1 / float64(k+r)
		}
		if r, ok := dr[c.id]; ok {
			s += 1 / float64(k+r)
		}
		if r, ok := gr[c.id]; ok && gw > 0 {
			s += gw / float64(k+r)
		}
		c.score = s * float64(k)
	}
}

// coldWeight is the non-historical weight of an archived (cold partition) chunk reached
// through the lexical cold fallback: it only outranks live notes on a much stronger match.
var coldWeight = 0.35

// minRelaxedCoverage is the query-term coverage a relaxed-only lexical hit needs.
var minRelaxedCoverage = 0.3

// telemetryWeights loads bounded usage priors ([0.75, 1.15]) from memory_telemetry
// so repeatedly corrected or noisy exposure-only chunks gently sink while cited/useful
// chunks rise. Missing tables or errors degrade silently to neutral (1.0).
func telemetryWeights(ctx context.Context, st *index.Store, cands map[int64]*cand) map[int64]float64 {
	if st == nil || st.DB == nil || len(cands) == 0 {
		return nil
	}
	type telRow struct {
		cited       int
		reads       int
		edits       int
		exposures   int
		injected    int
		corrections int
		qUtility    float64
		qEvidence   int
	}
	byKey := map[string]telRow{}
	keys := make([]string, 0, len(cands)*2)
	seenKey := map[string]bool{}
	vaultSet := map[string]bool{}
	for _, c := range cands {
		vaultSet[c.vault] = true
		if c.sha != "" && !seenKey[c.sha] {
			seenKey[c.sha] = true
			keys = append(keys, c.sha)
		}
		nk := "note:" + c.rel
		if c.rel != "" && !seenKey[nk] {
			seenKey[nk] = true
			keys = append(keys, nk)
		}
	}
	if len(keys) == 0 || len(vaultSet) == 0 {
		return nil
	}
	vaults := make([]string, 0, len(vaultSet))
	for v := range vaultSet {
		vaults = append(vaults, v)
	}
	vIn, vArgs := vaultIn(vaults)
	for start := 0; start < len(keys); start += 200 {
		end := min(start+200, len(keys))
		ph := make([]string, end-start)
		args := make([]any, 0, len(vArgs)+end-start)
		args = append(args, vArgs...)
		for i, k := range keys[start:end] {
			ph[i] = "?"
			args = append(args, k)
		}
		rows, err := st.DB.QueryContext(ctx,
			`SELECT vault_id, chunk_sha256, cited_count, reads, edits, exposures, injected_count,
			        correction_count + corrections_after, q_utility, q_evidence
			 FROM memory_telemetry
			 WHERE vault_id IN (`+vIn+`) AND chunk_sha256 IN (`+strings.Join(ph, ",")+`)`, args...)
		if err != nil {
			return nil
		}
		for rows.Next() {
			var v, k string
			var r telRow
			if rows.Scan(&v, &k, &r.cited, &r.reads, &r.edits, &r.exposures, &r.injected, &r.corrections, &r.qUtility, &r.qEvidence) == nil {
				byKey[v+"\x00"+k] = r
			}
		}
		rows.Close()
	}
	if len(byKey) == 0 {
		return nil
	}
	out := make(map[int64]float64, len(cands))
	for id, c := range cands {
		var agg telRow
		if r, ok := byKey[c.vault+"\x00"+c.sha]; ok {
			agg = r
		}
		if r, ok := byKey[c.vault+"\x00note:"+c.rel]; ok {
			agg.cited += r.cited
			agg.reads += r.reads
			agg.edits += r.edits
			agg.exposures += r.exposures
			agg.injected += r.injected
			agg.corrections += r.corrections
			if r.qEvidence > agg.qEvidence {
				agg.qUtility = r.qUtility
				agg.qEvidence = r.qEvidence
			}
		}
		w := 1.0
		if agg.corrections > 0 {
			pen := math.Min(0.25, 0.08*float64(agg.corrections))
			w -= pen
		}
		positiveUses := agg.cited + agg.reads + agg.edits
		if positiveUses >= 2 {
			w += math.Min(0.10, 0.03*math.Log1p(float64(positiveUses)))
		}
		if agg.qEvidence >= 2 {
			// qUtility typically lives in [-1, 1]; apply bounded adjustment.
			w += math.Max(-0.08, math.Min(0.08, agg.qUtility*0.08))
		}
		totalExp := agg.exposures + agg.injected
		if totalExp >= 8 && positiveUses == 0 {
			w -= 0.08
		}
		if w < 0.75 {
			w = 0.75
		} else if w > 1.15 {
			w = 1.15
		}
		if w != 1.0 {
			out[id] = w
		}
	}
	return out
}

// statusWeight: active=1.0, unspecified=0.95, parked=0.72, closed=0.40 (flattened
// in historical mode, where closed / superseded facts are the point).
func statusWeight(c *cand, historical bool) float64 {
	if historical {
		if c.archived || c.superseded {
			return 0.9
		}
		return 1.0
	}
	if c.archived {
		return coldWeight
	}
	w := 0.95
	switch c.status {
	case "active":
		w = 1.0
	case "parked":
		w = 0.72
	case "closed":
		w = 0.40
	}
	switch c.trust {
	case "imported":
		w *= 0.85
	case "quarantined":
		w *= 0.60
	}
	return w
}

// halfLifeDays returns the folder-aware recency half-life (0 = timeless).
func halfLifeDays(rel string) float64 {
	low := strings.ToLower(rel)
	first := low
	if i := strings.Index(low, "/"); i >= 0 {
		first = low[:i]
	}
	switch {
	case first == "persona" || strings.HasSuffix(low, "soul.md"):
		return 0
	case first == "imported":
		return 60
	case first == "decisions" || first == "decisioni":
		return 180
	case first == "infra" || first == "projects" || first == "progetti" || first == "clients" || first == "clienti":
		return 365
	}
	return 270
}

// recencyWeight gently decays stale notes: 0.75 + 0.25 * 2^(-age/halfLife).
func recencyWeight(c *cand, now time.Time, historical bool) float64 {
	hl := halfLifeDays(c.rel)
	if hl == 0 || historical {
		return 1
	}
	d := firstNonEmpty(c.eventDate, c.updated)
	if len(d) < 10 {
		return 0.95
	}
	t, err := time.Parse("2006-01-02", d[:10])
	if err != nil {
		return 0.95
	}
	age := now.Sub(t).Hours() / 24
	if age < 0 {
		age = 0
	}
	return 0.75 + 0.25*math.Exp2(-age/hl)
}

// intentWeight boosts folders the query explicitly asks about and chunks whose
// event date falls in a parsed time window.
func intentWeight(c *cand, ti TimeIntent) float64 {
	w := 1.0
	for _, p := range ti.BoostFolders {
		if strings.HasPrefix(c.rel, p) || (p == "SOUL.md" && strings.HasSuffix(c.rel, "SOUL.md")) {
			w *= 1.25
			break
		}
	}
	if ti.Since != "" {
		ev := firstNonEmpty(c.eventDate, c.updated)
		if ev >= ti.Since && ev < ti.Until {
			w *= 1.25
		}
	}
	return w
}

// makeSnippet keeps Markdown line breaks (dated bullets stay readable), trims to
// maxChars on a line boundary and starts at the first matching line when the
// match would otherwise be cut off.
func makeSnippet(s string, maxChars int, qt queryTerms) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
	lines := strings.Split(s, "\n")
	var kept []string
	blank := 0
	for _, l := range lines {
		l = strings.TrimRight(l, " \t")
		if l == "" {
			blank++
			if blank > 1 {
				continue
			}
		} else {
			blank = 0
		}
		kept = append(kept, l)
	}
	s = strings.Join(kept, "\n")
	runes := []rune(s)
	if len(runes) <= maxChars {
		return s
	}
	start := 0
	low := strings.ToLower(s)
	for _, t := range append(append([]string{}, qt.phrases...), qt.terms...) {
		if i := strings.Index(low, t); i >= 0 {
			// Count runes in low[:i] rather than slicing s[:i]: Unicode case-folding
			// (e.g. 'İ' 2B -> "i\u0307" 3B) can make byte offsets in low exceed len(s).
			ri := utf8.RuneCountInString(low[:i])
			if ri > len(runes) {
				ri = len(runes)
			}
			if ri > maxChars*2/3 {
				foundNL := false
				for k := ri - 1; k >= 0; k-- {
					if runes[k] == '\n' {
						start = k + 1
						foundNL = true
						break
					}
				}
				if !foundNL {
					start = max(0, ri-maxChars/3)
				}
			}
			break
		}
	}
	end := start + maxChars
	if end > len(runes) {
		end = len(runes)
	}
	cut := string(runes[start:end])
	if nl := strings.LastIndex(cut, "\n"); nl > len(cut)/2 {
		cut = cut[:nl]
	}
	prefix := ""
	if start > 0 {
		prefix = "…\n"
	}
	return prefix + strings.TrimRight(cut, " \n") + "…"
}

func day(t time.Time) string { return t.Format("2006-01-02") }
