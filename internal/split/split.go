// Package split keeps live notes under max_note_bytes without losing text.
//
// Step 1 moves superseded entries (strike-through, SUPERATO/superseded
// markers) verbatim into <dir>/archive|archivio/<file>.md, append-only.
// Step 2, if the note is still over the cap, turns it into a short hub that
// keeps the header and links to one sub-note per H2 section (H3 groups or
// blocks when a section is still too big), in <dir>/<name>/<section>.md.
package split

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/memtwig/memtwig/internal/proposal"
	"github.com/memtwig/memtwig/internal/vault"
)

// ErrOwnerLocked is returned when the note has an owner:/proprietario: header.
// Use All (which opens a "split" proposal) or approve such a proposal.
var ErrOwnerLocked = errors.New("note is owner-locked: split it through a proposal")

// Options controls a single split.
type Options struct {
	MaxBytes    int    // cap in bytes (default 8192)
	Today       string // YYYY-MM-DD written in Aggiornato/updated (default: today)
	DryRun      bool   // plan only, write nothing
	ProposeOnly bool   // queue a "split" proposal instead of applying directly (e.g. propose vaults)
	Author      string // proposal author when ProposeOnly is true

	ownerApproved bool // set when applying an approved proposal
}

// SubNote is one file created by a split.
type SubNote struct {
	Path  string `json:"path"`
	Title string `json:"title"`
	Bytes int    `json:"bytes"`
}

// Result describes what Note did (or would do, in dry-run mode) to one note.
type Result struct {
	Path          string    `json:"path"`
	BytesBefore   int       `json:"bytes_before"`
	BytesAfter    int       `json:"bytes_after"`
	ArchivedLines int       `json:"archived_lines,omitempty"`
	ArchivePath   string    `json:"archive_path,omitempty"`
	SubNotes      []SubNote `json:"sub_notes,omitempty"`
	StillOversize []string  `json:"still_oversize,omitempty"`
	Skipped       string    `json:"skipped,omitempty"`
	ProposalID    string    `json:"proposal_id,omitempty"`
	DryRun        bool      `json:"dry_run,omitempty"`
}

func init() {
	proposal.RegisterApplier("split", func(root string, p proposal.Proposal) error {
		opts := Options{MaxBytes: p.MaxBytes, ownerApproved: true}
		res, err := Note(root, p.Path, opts)
		if err != nil {
			return err
		}
		if len(res.StillOversize) > 0 {
			return fmt.Errorf("split of %s left oversize files: %s", p.Path, strings.Join(res.StillOversize, ", "))
		}
		return nil
	})
}

func (o *Options) defaults() {
	if o.MaxBytes <= 0 {
		o.MaxBytes = 8192
	}
	if o.Today == "" {
		o.Today = time.Now().Format("2006-01-02")
	}
}

// Note archives superseded entries and, if still needed, splits relPath.
func Note(root, relPath string, opts Options) (Result, error) {
	opts.defaults()
	relPath = filepath.ToSlash(strings.TrimPrefix(relPath, "/"))
	res := Result{Path: relPath, DryRun: opts.DryRun}
	abs, err := vault.SafeJoin(root, relPath)
	if err != nil {
		return res, err
	}
	raw, err := os.ReadFile(abs)
	if err != nil {
		return res, err
	}
	res.BytesBefore = len(raw)
	res.BytesAfter = len(raw)
	if len(raw) <= opts.MaxBytes {
		res.Skipped = fmt.Sprintf("under cap (%d <= %d bytes)", len(raw), opts.MaxBytes)
		return res, nil
	}
	pl, err := makePlan(root, relPath, string(raw), opts)
	if err != nil {
		return res, err
	}
	if pl.owner != "" && !opts.ownerApproved && !opts.ProposeOnly {
		return res, fmt.Errorf("%s (owner: %s): %w", relPath, pl.owner, ErrOwnerLocked)
	}
	pl.fill(&res)
	if opts.ProposeOnly {
		if !opts.DryRun {
			author := opts.Author
			if author == "" {
				author = "memtwig split"
			}
			p, _, err := proposal.Add(root, proposal.Proposal{
				Kind:     "split",
				Path:     relPath,
				Content:  pl.describe(opts.MaxBytes, len(raw)),
				Reason:   fmt.Sprintf("live note over max_note_bytes (%d > %d): split keeps every line", len(raw), opts.MaxBytes),
				Author:   author,
				MaxBytes: opts.MaxBytes,
			})
			if err != nil {
				return res, err
			}
			res.ProposalID = p.ID
		}
		return res, nil
	}
	if opts.DryRun {
		return res, nil
	}
	return res, pl.apply(root)
}

// ---------------------------------------------------------------- planning

type file struct {
	rel     string
	title   string
	content string
}

type plan struct {
	rel         string
	owner       string
	archiveRel  string
	archiveText string // block appended to the archive file
	archived    int
	hub         string
	subs        []file
	still       []string
}

func (pl *plan) fill(res *Result) {
	res.ArchivedLines = pl.archived
	res.ArchivePath = pl.archiveRel
	res.BytesAfter = len(pl.hub)
	for _, s := range pl.subs {
		res.SubNotes = append(res.SubNotes, SubNote{Path: s.rel, Title: s.title, Bytes: len(s.content)})
	}
	res.StillOversize = pl.still
}

// describe renders a stable, human-readable summary used as proposal content.
func (pl *plan) describe(maxBytes, before int) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Split %s (%d bytes > %d bytes cap), no text removed.\n", pl.rel, before, maxBytes)
	if pl.archived > 0 {
		fmt.Fprintf(&sb, "- move %d superseded line(s) verbatim to %s (append-only)\n", pl.archived, pl.archiveRel)
	}
	fmt.Fprintf(&sb, "- keep %s as hub (%d bytes)\n", pl.rel, len(pl.hub))
	for _, s := range pl.subs {
		fmt.Fprintf(&sb, "- create %s \"%s\" (%d bytes)\n", s.rel, s.title, len(s.content))
	}
	return sb.String()
}

func (pl *plan) apply(root string) error {
	if pl.archiveText != "" {
		abs := filepath.Join(root, filepath.FromSlash(pl.archiveRel))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			return err
		}
		f, err := os.OpenFile(abs, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		_, werr := f.WriteString(pl.archiveText)
		cerr := f.Close()
		if werr != nil {
			return werr
		}
		if cerr != nil {
			return cerr
		}
	}
	for _, s := range pl.subs {
		abs := filepath.Join(root, filepath.FromSlash(s.rel))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			return err
		}
		if err := writeFileAtomic(abs, []byte(s.content)); err != nil {
			return err
		}
	}
	// The hub is written last: if anything above fails the original is intact.
	if err := writeFileAtomic(filepath.Join(root, filepath.FromSlash(pl.rel)), []byte(pl.hub)); err != nil {
		return err
	}
	// index.md generated by memtwig (vault has memtwig.toml) is regenerated so it
	// lists the sub-notes. A hand-kept index is left alone: the hub keeps the
	// original path, so its links still resolve.
	if len(pl.subs) > 0 {
		if _, err := os.Stat(filepath.Join(root, "memtwig.toml")); err == nil {
			if _, err := vault.GenerateIndex(root); err != nil {
				return fmt.Errorf("split applied, index.md not regenerated: %w", err)
			}
		}
	}
	return nil
}

var (
	reMeta    = regexp.MustCompile(`(?i)^(?:status|stato|valid_from|valido\s+dal|updated|aggiornat[oa]|owner|proprietario|trust|tags|source|description|descrizione)\s*:`)
	reUpdated = regexp.MustCompile(`(?i)^(updated|aggiornat[oa])(\s*:\s*)≤?\d{4}-\d{2}-\d{2}(.*)$`)
	reDesc    = regexp.MustCompile(`(?i)^(?:description|descrizione)\s*:`)
	reOwner   = regexp.MustCompile(`(?i)^(?:owner|proprietario)\s*:\s*(\S+)`)
	reItalian = regexp.MustCompile(`(?i)^(?:stato|valido\s+dal|aggiornat[oa]|proprietario)\s*:`)
	reTitle   = regexp.MustCompile(`^#\s+(.+?)\s*$`)
	reH2      = regexp.MustCompile(`^##\s+(.+?)\s*#*\s*$`)
	reH3      = regexp.MustCompile(`^###\s+`)
	reHeading = regexp.MustCompile(`^#{1,6}\s`)
	reFence   = regexp.MustCompile("^\\s*(```|~~~)")
	reBullet  = regexp.MustCompile(`^\s{0,3}(?:[-*+]|\d+[.)])\s|^\[\d{4}-\d{2}-\d{2}`)
	reTable   = regexp.MustCompile(`^\s*\|`)
	reMdLink  = regexp.MustCompile(`\]\(([^)\s]+)((?:\s+"[^"]*")?)\)`)
	reStrike  = regexp.MustCompile(`^\s*(?:(?:[-*+]|\d+[.)])\s+)?~~.+~~[\s.]*$`)
	// SUPERATO/SUPERSEDED in capitals count only as the entry's leading tag
	// (after the bullet and an optional [date · source]): mid-sentence they
	// usually mean "exceeded" ("limite SUPERATO").
	reSuperUp  = regexp.MustCompile(`^\s*(?:(?:[-*+]|\d+[.)])\s+)?(?:\[[^\]]*\]\s*)?(?:\*\*)?(?:SUPERAT[OAIE]|SUPERSEDED)\b`)
	reSuperLow = regexp.MustCompile(`(?i)\bsuperat[oaie]\s+(?:da|dal|dalla|dallo|dai|dalle|dagli|dall['’])|\bsuperseded\s+by\b|\[(?:superato|superata|superseded|obsoleto|obsoleta|old)\]|\((?:superato|superata|superseded|obsoleto|obsoleta)\)`)
)

type labels struct {
	sections, partOf, context, part, pointer, description, partOfLower string
}

var (
	labelsIT = labels{"Sezioni", "Parte di", "Contesto", "Parte", "riga/e superate spostate in", "descrizione", "parte di"}
	labelsEN = labels{"Sections", "Part of", "Context", "Part", "superseded line(s) moved to", "description", "part of"}
)

type parsed struct {
	front  []string // YAML frontmatter lines including the --- fences (may be empty)
	header []string // title + metadata block after the frontmatter
	body   []string
	title  string
	owner  string
	lab    labels
}

func parse(rel, text string) parsed {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	var p parsed
	i := 0
	if len(lines) > 0 && strings.TrimSpace(lines[0]) == "---" {
		for j := 1; j < len(lines); j++ {
			if strings.TrimSpace(lines[j]) == "---" {
				p.front = lines[:j+1]
				i = j + 1
				break
			}
		}
	}
	start := i
	for i < len(lines) {
		l := lines[i]
		if strings.TrimSpace(l) == "" || reMeta.MatchString(l) || (p.title == "" && reTitle.MatchString(l)) {
			if m := reTitle.FindStringSubmatch(l); m != nil && p.title == "" {
				p.title = m[1]
			}
			i++
			continue
		}
		break
	}
	p.header = trimBlankEdges(lines[start:i])
	p.body = lines[i:]
	italian := false
	for _, l := range append(append([]string{}, p.front...), p.header...) {
		l = strings.TrimSpace(l)
		if m := reOwner.FindStringSubmatch(l); m != nil {
			p.owner = m[1]
		}
		if reItalian.MatchString(l) {
			italian = true
		}
	}
	if p.title == "" {
		base := strings.TrimSuffix(path.Base(rel), ".md")
		p.title = strings.ReplaceAll(base, "-", " ")
	}
	p.lab = labelsEN
	if italian {
		p.lab = labelsIT
	}
	return p
}

func trimBlankEdges(ls []string) []string {
	for len(ls) > 0 && strings.TrimSpace(ls[len(ls)-1]) == "" {
		ls = ls[:len(ls)-1]
	}
	return ls
}

// withDate returns frontmatter and header with the updated/Aggiornato date set
// to today, adding a date line when the note has none.
func withDate(p parsed, today string) (front, header []string) {
	front = append([]string{}, p.front...)
	header = append([]string{}, p.header...)
	set := func(ls []string) bool {
		for k, l := range ls {
			if m := reUpdated.FindStringSubmatch(strings.TrimSpace(l)); m != nil {
				ls[k] = m[1] + m[2] + today + m[3]
				return true
			}
		}
		return false
	}
	if set(front) || set(header) {
		return front, header
	}
	if len(front) >= 2 {
		front = append(front[:len(front)-1:len(front)-1], "updated: "+today, "---")
		return front, header
	}
	key := "Updated: "
	if p.lab == labelsIT {
		key = "Aggiornato: "
	}
	if len(header) > 0 && reTitle.MatchString(header[0]) {
		return front, append([]string{header[0], key + today}, header[1:]...)
	}
	return front, append([]string{key + today}, header...)
}

// units groups lines into blocks that are never cut: a bullet with its
// indented continuation lines, a paragraph, a table, a fenced code block.
// Headings stick to the block that follows; blank lines stick to the block
// before.
func units(lines []string) [][]string {
	var out [][]string
	var cur []string
	kind := ""
	flush := func() {
		if len(cur) > 0 {
			out = append(out, cur)
		}
		cur, kind = nil, ""
	}
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		switch {
		case reFence.MatchString(l):
			marker := reFence.FindStringSubmatch(l)[1]
			flush()
			cur = []string{l}
			for i+1 < len(lines) {
				i++
				cur = append(cur, lines[i])
				if strings.HasPrefix(strings.TrimSpace(lines[i]), marker) {
					break
				}
			}
			kind = "fence"
			flush()
		case strings.TrimSpace(l) == "":
			if len(out) > 0 && len(cur) == 0 {
				out[len(out)-1] = append(out[len(out)-1], l)
			} else {
				cur = append(cur, l)
				if kind != "heading" {
					kind = "blank"
				}
			}
		case reHeading.MatchString(l):
			flush()
			cur = []string{l}
			kind = "heading"
		case reBullet.MatchString(l):
			if kind != "heading" {
				flush()
			}
			cur = append(cur, l)
			kind = "bullet"
		case reTable.MatchString(l):
			if kind != "table" && kind != "heading" {
				flush()
			}
			cur = append(cur, l)
			if kind != "heading" {
				kind = "table"
			}
		case (l[0] == ' ' || l[0] == '\t') && kind == "bullet":
			cur = append(cur, l)
		default:
			if kind != "para" && kind != "heading" {
				flush()
			}
			cur = append(cur, l)
			if kind != "heading" {
				kind = "para"
			}
		}
		if kind == "blank" {
			flush()
		}
	}
	flush()
	// A heading-only unit (heading followed by a fence) joins the next unit.
	var merged [][]string
	for k := 0; k < len(out); k++ {
		u := out[k]
		if k+1 < len(out) && isHeadingOnly(u) {
			out[k+1] = append(append([]string{}, u...), out[k+1]...)
			continue
		}
		merged = append(merged, u)
	}
	return merged
}

func isHeadingOnly(u []string) bool {
	for _, l := range u {
		if strings.TrimSpace(l) != "" && !reHeading.MatchString(l) {
			return false
		}
	}
	return true
}

func superseded(u []string) bool {
	first := ""
	for _, l := range u {
		if strings.TrimSpace(l) != "" {
			first = l
			break
		}
	}
	if first == "" || reHeading.MatchString(first) || reFence.MatchString(first) {
		return false
	}
	return reStrike.MatchString(first) || reSuperUp.MatchString(first) || reSuperLow.MatchString(first)
}

// archiveRel picks <dir>/archive/<file> or <dir>/archivio/<file>: an existing
// sibling folder wins, then the convention used elsewhere in the vault.
func archiveRel(root, rel string) string {
	dir := path.Dir(rel)
	base := path.Base(rel)
	join := func(d string) string {
		if dir == "." {
			return d + "/" + base
		}
		return dir + "/" + d + "/" + base
	}
	for _, d := range []string{"archivio", "archive"} {
		if st, err := os.Stat(filepath.Join(root, filepath.FromSlash(dir), d)); err == nil && st.IsDir() {
			return join(d)
		}
	}
	name := "archive"
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		switch d.Name() {
		case ".git", "node_modules", ".curator":
			return filepath.SkipDir
		case "archivio":
			name = "archivio"
			return filepath.SkipAll
		case "archive":
			return filepath.SkipAll
		}
		return nil
	})
	return join(name)
}

func makePlan(root, rel, text string, opts Options) (*plan, error) {
	p := parse(rel, text)
	pl := &plan{rel: rel, owner: p.owner}
	front, header := withDate(p, opts.Today)

	// Step 1: superseded entries go to the archive, verbatim.
	body := p.body
	var kept, moved []string
	for _, u := range units(body) {
		if superseded(u) {
			moved = append(moved, trimBlankEdges(u)...)
			continue
		}
		kept = append(kept, u...)
	}
	if len(moved) > 0 {
		pl.archived = len(moved)
		pl.archiveRel = archiveRel(root, rel)
		var ab strings.Builder
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(pl.archiveRel))); err != nil {
			fmt.Fprintf(&ab, "# %s (archive)\n", p.title)
		}
		fmt.Fprintf(&ab, "\n## [%s · memtwig split] superseded entries from %s\n", opts.Today, rel)
		ab.WriteString(strings.Join(moved, "\n") + "\n")
		pl.archiveText = ab.String()
		kept = append(trimBlankEdges(kept), "", fmt.Sprintf("- [%s · memtwig split] %d %s `%s`.", opts.Today, len(moved), p.lab.pointer, pl.archiveRel))
		body = kept
	}

	whole := render(front, header, body)
	if len(whole) <= opts.MaxBytes {
		pl.hub = whole
		return pl, nil
	}

	// Step 2: hub + sub-notes.
	intro, sections := splitH2(body)
	base := strings.TrimSuffix(path.Base(rel), ".md")
	subDir := path.Join(path.Dir(rel), base)
	taken := map[string]bool{}
	var subs []file
	newSub := func(title string, content []string) {
		slug := uniqueSlug(root, subDir, slugify(title), taken)
		subRel := path.Join(subDir, slug+".md")
		subs = append(subs, file{rel: subRel, title: title, content: renderSub(p, front, header, title, base, rewriteLinks(content))})
	}
	subFits := func(title string, content []string) bool {
		return len(renderSub(p, front, header, title, base, rewriteLinks(content))) <= opts.MaxBytes
	}
	pack := func(title string, blocks [][]string) {
		n := 1
		name := func() string {
			if n == 1 {
				return title
			}
			return fmt.Sprintf("%s (%d)", title, n)
		}
		var cur []string
		for _, b := range blocks {
			if len(cur) > 0 && !subFits(name(), append(append([]string{}, cur...), b...)) {
				newSub(name(), cur)
				n++
				cur = nil
			}
			cur = append(cur, b...)
		}
		if len(trimBlankEdges(cur)) > 0 {
			newSub(name(), cur)
		}
	}
	explode := func(lines []string) [][]string {
		var blocks [][]string
		for _, g := range splitH3(lines) {
			if subFits("x", g) {
				blocks = append(blocks, g)
			} else {
				blocks = append(blocks, units(g)...)
			}
		}
		return blocks
	}

	introLines := trimBlankEdges(intro)
	keepIntro := len(introLines) > 0
	if keepIntro {
		// Keep the intro in the hub only if the hub would still fit with every link.
		estimate := render(front, header, append(append([]string{}, introLines...), "", "## "+p.lab.sections, ""))
		estimate += strings.Repeat(strings.Repeat("x", 80)+"\n", len(sections)+2)
		if len(estimate) > opts.MaxBytes {
			keepIntro = false
			title := p.lab.context
			if len(sections) == 0 {
				title = p.lab.part
			}
			if subFits(title, introLines) {
				newSub(title, introLines)
			} else {
				pack(title, explode(introLines))
			}
		}
	}
	for _, s := range sections {
		if subFits(s.title, s.lines) {
			newSub(s.title, s.lines)
			continue
		}
		pack(s.title, explode(s.lines))
	}

	var hubBody []string
	if keepIntro {
		hubBody = append(hubBody, introLines...)
		hubBody = append(hubBody, "")
	}
	hubBody = append(hubBody, "## "+p.lab.sections, "")
	for _, s := range subs {
		hubBody = append(hubBody, fmt.Sprintf("- [%s](%s)", s.title, strings.TrimPrefix(s.rel, path.Dir(rel)+"/")))
	}
	pl.hub = render(front, header, hubBody)
	pl.subs = subs
	if len(pl.hub) > opts.MaxBytes {
		pl.still = append(pl.still, rel)
	}
	for _, s := range subs {
		if len(s.content) > opts.MaxBytes {
			pl.still = append(pl.still, s.rel)
		}
	}
	return pl, nil
}

func render(front, header, body []string) string {
	var parts []string
	parts = append(parts, front...)
	parts = append(parts, header...)
	b := trimBlankEdges(body)
	for len(b) > 0 && strings.TrimSpace(b[0]) == "" {
		b = b[1:]
	}
	if len(b) > 0 {
		if len(parts) > 0 {
			parts = append(parts, "")
		}
		parts = append(parts, b...)
	}
	return strings.Join(parts, "\n") + "\n"
}

func renderSub(p parsed, front, header []string, title, base string, content []string) string {
	var h []string
	h = append(h, "# "+p.title+" · "+title)
	for _, l := range header {
		t := strings.TrimSpace(l)
		if reMeta.MatchString(t) && !reDesc.MatchString(t) {
			h = append(h, l)
		}
	}
	// A description line keeps index generators that use the first body
	// sentence from picking up the relative back-link below.
	h = append(h, fmt.Sprintf("%s: %s (%s %s)", p.lab.description, title, p.lab.partOfLower, p.title))
	h = append(h, fmt.Sprintf("%s: [%s](../%s.md)", p.lab.partOf, p.title, base))
	return render(front, h, content)
}

type section struct {
	title string
	lines []string
}

func splitH2(body []string) (intro []string, secs []section) {
	inFence := false
	for _, l := range body {
		if reFence.MatchString(l) {
			inFence = !inFence
		}
		if !inFence {
			if m := reH2.FindStringSubmatch(l); m != nil {
				secs = append(secs, section{title: cleanTitle(m[1]), lines: []string{l}})
				continue
			}
		}
		if len(secs) == 0 {
			intro = append(intro, l)
		} else {
			secs[len(secs)-1].lines = append(secs[len(secs)-1].lines, l)
		}
	}
	return intro, secs
}

func splitH3(lines []string) [][]string {
	var groups [][]string
	cur := []string{}
	inFence := false
	for _, l := range lines {
		if reFence.MatchString(l) {
			inFence = !inFence
		}
		if !inFence && reH3.MatchString(l) && len(trimBlankEdges(cur)) > 0 {
			groups = append(groups, cur)
			cur = nil
		}
		cur = append(cur, l)
	}
	if len(cur) > 0 {
		groups = append(groups, cur)
	}
	return groups
}

var reMdDecor = regexp.MustCompile("[*_`]+")

func cleanTitle(s string) string {
	s = reMdDecor.ReplaceAllString(s, "")
	s = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`).ReplaceAllString(s, "$1")
	s = strings.NewReplacer("[", "", "]", "").Replace(s)
	return strings.TrimSpace(s)
}

var slugFold = strings.NewReplacer(
	"à", "a", "á", "a", "â", "a", "ä", "a", "è", "e", "é", "e", "ê", "e", "ë", "e",
	"ì", "i", "í", "i", "î", "i", "ï", "i", "ò", "o", "ó", "o", "ô", "o", "ö", "o",
	"ù", "u", "ú", "u", "û", "u", "ü", "u", "ç", "c", "ñ", "n", "ß", "ss",
)

var reNonSlug = regexp.MustCompile(`[^a-z0-9]+`)

func slugify(title string) string {
	s := slugFold.Replace(strings.ToLower(title))
	s = strings.Trim(reNonSlug.ReplaceAllString(s, "-"), "-")
	if len(s) > 50 {
		s = strings.TrimRight(s[:50], "-")
	}
	if s == "" {
		s = "parte"
	}
	return s
}

func uniqueSlug(root, dir, slug string, taken map[string]bool) string {
	cand := slug
	for n := 2; n < 10000; n++ {
		_, err := os.Stat(filepath.Join(root, filepath.FromSlash(path.Join(dir, cand+".md"))))
		if !taken[cand] && (errors.Is(err, os.ErrNotExist) || (err != nil && !os.IsExist(err))) {
			taken[cand] = true
			return cand
		}
		cand = fmt.Sprintf("%s-%d", slug, n)
	}
	taken[cand] = true
	return cand
}

// rewriteLinks prefixes relative Markdown links with ../ because the text moves
// one folder down. Absolute URLs, anchors and root paths stay as they are.
func rewriteLinks(lines []string) []string {
	out := make([]string, len(lines))
	inFence := false
	for i, l := range lines {
		if reFence.MatchString(l) {
			inFence = !inFence
		}
		if inFence {
			out[i] = l
			continue
		}
		out[i] = reMdLink.ReplaceAllStringFunc(l, func(m string) string {
			sub := reMdLink.FindStringSubmatch(m)
			target := sub[1]
			if target == "" || strings.HasPrefix(target, "#") || strings.HasPrefix(target, "/") ||
				strings.Contains(target, "://") || strings.HasPrefix(target, "mailto:") || strings.HasPrefix(target, "tel:") {
				return m
			}
			return "](../" + target + sub[2] + ")"
		})
	}
	return out
}

// ---------------------------------------------------------------- vault pass

// DefaultExempt are never split: append-only logs, archives, private data.
var DefaultExempt = []string{"decisions/**", "decisioni/**", "**/archive/**", "**/archivio/**", "private/**", "index.md", "README.md"}

// IsExempt reports whether rel is excluded from splitting, by the defaults or
// by one of the extra glob patterns (path.Match syntax, plus "dir/**").
func IsExempt(rel string, extra []string) bool {
	rel = filepath.ToSlash(strings.TrimPrefix(rel, "/"))
	if vault.IsDecisionLog(rel) {
		return true
	}
	for _, seg := range strings.Split(path.Dir(rel), "/") {
		switch seg {
		case "archive", "archivio", "private", ".curator", ".git":
			return true
		}
	}
	if rel == "index.md" || rel == "README.md" {
		return true
	}
	for _, g := range extra {
		if matchGlob(strings.TrimPrefix(strings.TrimSpace(g), "/"), rel) {
			return true
		}
	}
	return false
}

func matchGlob(pattern, rel string) bool {
	if pattern == "" {
		return false
	}
	if strings.HasSuffix(pattern, "/**") {
		prefix := strings.TrimSuffix(pattern, "**")
		return strings.HasPrefix(rel, prefix)
	}
	if strings.HasSuffix(pattern, "/") {
		return strings.HasPrefix(rel, pattern)
	}
	ok, _ := path.Match(pattern, rel)
	return ok
}

// Oversize lists live, non-exempt notes larger than maxBytes.
func Oversize(root string, maxBytes int, exempt []string) ([]string, error) {
	notes, err := vault.WalkNotes("", root)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, n := range notes {
		if int(n.SizeBytes) > maxBytes && !IsExempt(n.RelPath, exempt) {
			out = append(out, n.RelPath)
		}
	}
	sort.Strings(out)
	return out, nil
}

// AllOptions controls a vault-wide pass.
type AllOptions struct {
	Options
	Exempt []string
	// DirectWrite is true when the vault allows direct writes. When false,
	// every split becomes a proposal, like owner-locked notes always do.
	DirectWrite bool
	Author      string
}

// Report is the result of All.
type Report struct {
	MaxBytes      int      `json:"max_bytes"`
	DryRun        bool     `json:"dry_run"`
	Split         []Result `json:"split"`
	Proposed      []Result `json:"proposed"`
	Skipped       []Result `json:"skipped"`
	StillOversize []string `json:"still_oversize"`
}

// All splits every oversize live note in the vault. Owner-locked notes, and
// all notes when DirectWrite is false, get a "split" proposal instead (one per
// note: an open proposal is reused, never duplicated).
func All(root string, opts AllOptions) (Report, error) {
	opts.defaults()
	rep := Report{MaxBytes: opts.MaxBytes, DryRun: opts.DryRun, Split: []Result{}, Proposed: []Result{}, Skipped: []Result{}, StillOversize: []string{}}
	targets, err := Oversize(root, opts.MaxBytes, opts.Exempt)
	if err != nil {
		return rep, err
	}
	author := opts.Author
	if author == "" {
		author = "memtwig split"
	}
	for _, rel := range targets {
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			rep.Skipped = append(rep.Skipped, Result{Path: rel, Skipped: err.Error()})
			continue
		}
		pl, err := makePlan(root, rel, string(raw), opts.Options)
		if err != nil {
			rep.Skipped = append(rep.Skipped, Result{Path: rel, Skipped: err.Error()})
			continue
		}
		res := Result{Path: rel, BytesBefore: len(raw), DryRun: opts.DryRun}
		pl.fill(&res)
		if pl.owner != "" || !opts.DirectWrite {
			if !opts.DryRun {
				p, _, err := proposal.Add(root, proposal.Proposal{
					Kind:     "split",
					Path:     rel,
					Content:  pl.describe(opts.MaxBytes, len(raw)),
					Reason:   fmt.Sprintf("live note over max_note_bytes (%d > %d): split keeps every line", len(raw), opts.MaxBytes),
					Author:   author,
					MaxBytes: opts.MaxBytes,
				})
				var open *proposal.OpenOnPathError
				if errors.As(err, &open) {
					res.Skipped = "open proposal(s) on this note: " + strings.Join(open.IDs, ", ") + " (decide them first)"
					rep.Skipped = append(rep.Skipped, res)
					continue
				}
				if err != nil {
					res.Skipped = err.Error()
					rep.Skipped = append(rep.Skipped, res)
					continue
				}
				res.ProposalID = p.ID
			}
			rep.Proposed = append(rep.Proposed, res)
			continue
		}
		if !opts.DryRun {
			if err := pl.apply(root); err != nil {
				res.Skipped = err.Error()
				rep.Skipped = append(rep.Skipped, res)
				continue
			}
		}
		rep.Split = append(rep.Split, res)
		rep.StillOversize = append(rep.StillOversize, res.StillOversize...)
	}
	return rep, nil
}

// writeFileAtomic writes data to a temp file in the same directory and renames
// it over path, so a crash never leaves a truncated live note.
func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, werr := tmp.Write(data)
	if werr == nil {
		werr = tmp.Sync()
	}
	cerr := tmp.Close()
	if werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(name, 0o644)
	}
	if werr == nil {
		werr = os.Rename(name, path)
	}
	if werr != nil {
		_ = os.Remove(name)
	}
	return werr
}
