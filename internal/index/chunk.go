package index

import (
	"regexp"
	"sort"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/text"
)

// DefaultChunkChars is the target chunk size (characters) for AST chunking.
const DefaultChunkChars = 1400

// ChunkOverlapChars is the overlap carried between pieces of one oversized prose block.
const ChunkOverlapChars = 150

// Section is one structural chunk of a Markdown note.
type Section struct {
	Heading     string // nearest heading (or the note title for the intro)
	HeadingPath string // "H1 > H2 > H3" breadcrumb
	Content     string // verbatim Markdown (line breaks preserved)
	LineStart   int    // 1-based line range in the note body (ChunkNote adds the file offset)
	LineEnd     int
	EventDate   string // latest [YYYY-MM-DD · src] / dated decision in the chunk
	FirstDate   string // earliest such date
	Superseded  bool   // every block in the chunk is ~~struck~~ / SUPERATO / SUPERSEDED
	ArchivedOn  string // date of the enclosing "## Archived YYYY-MM-DD" / "## [YYYY-MM-DD · memtwig split]" block
	SourceKind  string // note | decision | invalidated | split
}

// mdSection is kept for backward compatibility with older callers/tests.
type mdSection = Section

var (
	mdParser = goldmark.New(goldmark.WithExtensions(extension.Table, extension.Strikethrough)).Parser()

	reDated        = regexp.MustCompile(`\[(\d{4}-\d{2}-\d{2})\s*·`)
	reDecisionDate = regexp.MustCompile(`(?m)^\s*[-*+]\s+(\d{4}-\d{2}-\d{2})\s`)
	reArchivedHead = regexp.MustCompile(`(?i)^(?:archived|archiviat[oa])\s+(\d{4}-\d{2}-\d{2})|^\[(\d{4}-\d{2}-\d{2})\s*·\s*memtwig split\]`)
	// Supersession markers (kept in sync with internal/split): a fully struck entry,
	// a leading SUPERATO/SUPERSEDED tag, or an explicit "superseded by" / [obsoleto].
	reStrikeLine = regexp.MustCompile(`^\s*(?:(?:[-*+]|\d+[.)])\s+)?(?:\[[ xX]\]\s+)?~~.+~~[\s.]*$`)
	reSuperUp    = regexp.MustCompile(`^\s*(?:(?:[-*+]|\d+[.)])\s+)?(?:\[[^\]]*\]\s*)?(?:\*\*)?(?:SUPERAT[OAIE]|SUPERSEDED)\b`)
	reSuperLow   = regexp.MustCompile(`(?i)\bsuperat[oaie]\s+(?:da|dal|dalla|dallo|dai|dalle|dagli|dall['’])|\bsuperseded\s+by\b|\[(?:superato|superata|superseded|obsoleto|obsoleta|old)\]|\((?:superato|superata|superseded|obsoleto|obsoleta)\)`)
)

type unitKind int

const (
	unitHeading unitKind = iota
	unitProse
	unitAtomic // code fence, table, list item, html: never split
)

type mdUnit struct {
	kind    unitKind
	level   int
	heading string
	start   int // 0-based line index
	end     int
}

// IsSupersededText reports whether a block's first line marks it as superseded.
func IsSupersededText(block string) bool {
	first := strings.TrimSpace(strings.SplitN(strings.TrimSpace(block), "\n", 2)[0])
	return reStrikeLine.MatchString(first) || reSuperUp.MatchString(first) || reSuperLow.MatchString(first)
}

// ChunkMarkdown splits Markdown into structural chunks with goldmark: heading
// breadcrumbs are preserved, fenced code, tables and single list items (dated
// bullets) are never split, and only oversized prose blocks are line-split with
// a small overlap.
func ChunkMarkdown(title, body string, maxChars int) []Section {
	if maxChars <= 0 {
		maxChars = DefaultChunkChars
	}
	lines := strings.Split(body, "\n")
	units := parseUnits(body, lines)

	var out []Section
	type head struct {
		level int
		text  string
	}
	var stack []head
	var buf []mdUnit
	curHeading := title
	archivedOn := ""

	pathOf := func() string {
		var parts []string
		if len(stack) == 0 || stack[0].level != 1 {
			if title != "" {
				parts = append(parts, title)
			}
		}
		for _, h := range stack {
			parts = append(parts, h.text)
		}
		return strings.Join(parts, " > ")
	}

	emit := func(start, end int, sup bool) {
		for start <= end && strings.TrimSpace(lines[start]) == "" {
			start++
		}
		for end >= start && strings.TrimSpace(lines[end]) == "" {
			end--
		}
		if start > end {
			return
		}
		content := strings.TrimSpace(strings.Join(lines[start:end+1], "\n"))
		if content == "" {
			return
		}
		s := Section{Heading: curHeading, HeadingPath: pathOf(), Content: content, LineStart: start + 1, LineEnd: end + 1, Superseded: sup, ArchivedOn: archivedOn}
		s.FirstDate, s.EventDate = dateRange(content)
		out = append(out, s)
	}

	flush := func() {
		if len(buf) == 0 {
			return
		}
		// Pack units into chunks: break on size and on live/superseded boundaries.
		var group []mdUnit
		groupLen := 0
		groupSup := false
		emitGroup := func() {
			if len(group) > 0 {
				emit(group[0].start, group[len(group)-1].end, groupSup)
			}
			group, groupLen = nil, 0
		}
		for _, u := range buf {
			txt := strings.Join(lines[u.start:u.end+1], "\n")
			sup := IsSupersededText(txt)
			l := len(strings.TrimSpace(txt))
			if len(group) > 0 && (groupLen+l+1 > maxChars || sup != groupSup) {
				emitGroup()
			}
			if l > maxChars && u.kind == unitProse {
				emitGroup()
				for _, p := range splitLines(lines, u.start, u.end, maxChars) {
					emit(p[0], p[1], sup)
				}
				continue
			}
			if len(group) == 0 {
				groupSup = sup
			}
			group = append(group, u)
			groupLen += l + 1
		}
		emitGroup()
		buf = nil
	}

	for _, u := range units {
		if u.kind == unitHeading {
			flush()
			for len(stack) > 0 && stack[len(stack)-1].level >= u.level {
				stack = stack[:len(stack)-1]
			}
			stack = append(stack, head{u.level, u.heading})
			curHeading = u.heading
			archivedOn = ""
			for _, h := range stack {
				if m := reArchivedHead.FindStringSubmatch(h.text); m != nil {
					archivedOn = m[1] + m[2]
				}
			}
			continue
		}
		buf = append(buf, u)
	}
	flush()
	return out
}

// splitLines splits an oversized prose block on line boundaries with overlap.
func splitLines(lines []string, start, end, maxChars int) [][2]int {
	overlap := ChunkOverlapChars
	if overlap > maxChars/8 {
		overlap = maxChars / 8
	}
	var out [][2]int
	i := start
	for i <= end {
		j, size := i, 0
		for j <= end && (size == 0 || size+len(lines[j])+1 <= maxChars) {
			size += len(lines[j]) + 1
			j++
		}
		out = append(out, [2]int{i, j - 1})
		if j > end {
			break
		}
		// Overlap: restart at trailing lines of this piece totalling <= overlap chars.
		k, ov := j, 0
		for k-1 > i && ov+len(lines[k-1])+1 <= overlap {
			ov += len(lines[k-1]) + 1
			k--
		}
		i = k
	}
	return out
}

func dateRange(content string) (first, last string) {
	var ds []string
	for _, m := range reDated.FindAllStringSubmatch(content, -1) {
		ds = append(ds, m[1])
	}
	for _, m := range reDecisionDate.FindAllStringSubmatch(content, -1) {
		ds = append(ds, m[1])
	}
	if len(ds) == 0 {
		return "", ""
	}
	sort.Strings(ds)
	return ds[0], ds[len(ds)-1]
}

// parseUnits walks the goldmark AST and returns top-level structural units with
// exact 0-based line ranges.
func parseUnits(body string, lines []string) []mdUnit {
	src := []byte(body)
	doc := mdParser.Parse(text.NewReader(src))
	lineStarts := make([]int, 0, len(lines))
	off := 0
	for _, l := range lines {
		lineStarts = append(lineStarts, off)
		off += len(l) + 1
	}
	lineOf := func(o int) int {
		return sort.Search(len(lineStarts), func(i int) bool { return lineStarts[i] > o }) - 1
	}

	var units []mdUnit
	add := func(n ast.Node, kind unitKind) {
		o := firstOffset(n)
		if o < 0 {
			return // merged into the previous unit by line-range inference
		}
		ln := lineOf(o)
		if fc, ok := n.(*ast.FencedCodeBlock); ok {
			if fc.Info != nil {
				ln = lineOf(fc.Info.Segment.Start)
			} else if ln > 0 {
				ln-- // opening fence line precedes the first content line
			}
		}
		u := mdUnit{kind: kind, start: ln}
		if h, ok := n.(*ast.Heading); ok {
			u.level = h.Level
			u.heading = headingText(lines[ln])
			if h.Lines().Len() > 0 {
				var sb strings.Builder
				for i := 0; i < h.Lines().Len(); i++ {
					seg := h.Lines().At(i)
					sb.Write(seg.Value(src))
				}
				if t := strings.TrimSpace(sb.String()); t != "" {
					u.heading = strings.TrimSpace(strings.TrimRight(t, "#"))
				}
			}
		}
		units = append(units, u)
	}
	for n := doc.FirstChild(); n != nil; n = n.NextSibling() {
		switch n.Kind() {
		case ast.KindHeading:
			add(n, unitHeading)
		case ast.KindList:
			for it := n.FirstChild(); it != nil; it = it.NextSibling() {
				add(it, unitAtomic)
			}
		case ast.KindParagraph, ast.KindTextBlock:
			add(n, unitProse)
		default:
			add(n, unitAtomic)
		}
	}
	// Fenced/indented code without content, thematic breaks etc. may yield no
	// offset; ranges are inferred from the next unit's start.
	sort.SliceStable(units, func(i, j int) bool { return units[i].start < units[j].start })
	last := len(lines) - 1
	for last >= 0 && strings.TrimSpace(lines[last]) == "" {
		last--
	}
	for i := range units {
		if i+1 < len(units) {
			units[i].end = units[i+1].start - 1
		} else {
			units[i].end = last
		}
		if units[i].kind == unitHeading {
			units[i].end = units[i].start // setext underline lines are harmless here
		}
		if units[i].end < units[i].start {
			units[i].end = units[i].start
		}
	}
	// Text before the first unit (rare: parser skipped it) becomes a prose unit.
	if len(units) > 0 && units[0].start > 0 {
		pre := strings.TrimSpace(strings.Join(lines[:units[0].start], "\n"))
		if pre != "" {
			units = append([]mdUnit{{kind: unitProse, start: 0, end: units[0].start - 1}}, units...)
		}
	} else if len(units) == 0 && last >= 0 {
		units = append(units, mdUnit{kind: unitProse, start: 0, end: last})
	}
	return units
}

func headingText(line string) string {
	return strings.TrimSpace(strings.TrimRight(strings.TrimLeft(strings.TrimSpace(line), "#"), "#"))
}

// firstOffset returns the smallest source byte offset covered by n or its descendants.
func firstOffset(n ast.Node) int {
	best := -1
	upd := func(o int) {
		if best < 0 || o < best {
			best = o
		}
	}
	_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		if c.Type() == ast.TypeBlock {
			if ls := c.Lines(); ls != nil && ls.Len() > 0 {
				upd(ls.At(0).Start)
			}
		}
		if t, ok := c.(*ast.Text); ok {
			upd(t.Segment.Start)
		}
		if fc, ok := c.(*ast.FencedCodeBlock); ok && fc.Info != nil {
			upd(fc.Info.Segment.Start)
		}
		return ast.WalkContinue, nil
	})
	return best
}
