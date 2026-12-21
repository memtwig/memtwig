// Package graph derives a deterministic, rebuildable link graph from Markdown notes
// (hubs, decisions, links, wikilinks, archive pointers, tags) and runs a pure-Go
// CSR Personalized PageRank over it (HippoRAG 2 style, damping 0.5).
package graph

import (
	"math"
	"path"
	"regexp"
	"strings"
)

// Edge kinds and their forward / reverse (backlink) weights.
const (
	KindPartOf     = "part_of"
	KindDecides    = "decides"
	KindMdLink     = "md_link"
	KindWikilink   = "wikilink"
	KindArchivedTo = "archived_to"
	KindHasTag     = "has_tag"
)

// Weights returns (forward, backward) weights for an edge kind in live mode.
// archived_to is 0.10 live and 0.95 in historical mode (see HistoricalWeight).
func Weights(kind string) (float32, float32) {
	switch kind {
	case KindPartOf:
		return 1.0, 1.0
	case KindDecides:
		return 0.90, 0.90
	case KindMdLink, KindWikilink:
		return 0.80, 0.65
	case KindArchivedTo:
		return 0.10, 0.10
	case KindHasTag:
		return 0.35, 0.35
	}
	return 0.5, 0.5
}

// HistoricalWeight overrides the live weight of kind for as-of / archive queries.
func HistoricalWeight(kind string, live float32) float32 {
	if kind == KindArchivedTo {
		return 0.95
	}
	return live
}

// TagWeight is the IDF-style has_tag weight 0.35 / ln(2 + deg) so generic tags
// (#work on 400 notes) cannot flood the walk.
func TagWeight(degree int) float32 {
	return float32(0.35 / math.Log(2+float64(degree)))
}

// Ref is one outgoing reference extracted from a note. Target is a node key:
// "doc:<rel/path.md>", "wiki:<lower name>" (resolved later against the vault's
// note stems), or "tag:<lower tag>".
type Ref struct {
	Kind       string
	Target     string
	EventDate  string
	ValidUntil string
}

var (
	reFence      = regexp.MustCompile("^\\s{0,3}(```|~~~)")
	rePartOf     = regexp.MustCompile(`(?i)^\s*(?:>\s*)?(?:\*\*)?(?:part of|parte di)(?:\*\*)?\s*:\s*(.+)$`)
	reDecision   = regexp.MustCompile(`^\s*[-*+]\s+(\d{4}-\d{2}-\d{2})\s+.+?\s+->\s+(\S+\.md)\s*$`)
	reMdLink     = regexp.MustCompile(`\[[^\]]*\]\(([^)\s]+)(?:\s+"[^"]*")?\)`)
	reWiki       = regexp.MustCompile(`\[\[([^\]\n]+)\]\]`)
	reArchivePtr = regexp.MustCompile("\\[(\\d{4}-\\d{2}-\\d{2})\\s*·\\s*(?:invalidated|memtwig split)\\][^`\\n]*`([^`]+\\.md)`")
	reInlineCode = regexp.MustCompile("`[^`\\n]*`")
	reBareMd     = regexp.MustCompile("`?([\\w./-]+\\.md)`?")
	reInlineTag  = regexp.MustCompile(`(?:^|\s)#([\p{L}][\p{L}\p{N}_/-]{1,40})(?:$|[^\p{L}\p{N}_/-])`)
)

// Extract parses a note body and returns its outgoing references. Fenced code
// blocks are skipped entirely. relPath is the note's slash path in its vault.
func Extract(relPath, body string, tags []string) []Ref {
	var out []Ref
	seen := map[string]int{}
	add := func(r Ref) {
		if r.Target == "" || r.Target == "doc:"+relPath {
			return
		}
		// One edge per target: the most specific kind wins (part_of > decides >
		// archived_to > links > tags), so "Parte di: [x](x.md)" is not also an md_link.
		if i, ok := seen[r.Target]; ok {
			if kindRank(r.Kind) > kindRank(out[i].Kind) {
				out[i] = r
			}
			return
		}
		seen[r.Target] = len(out)
		out = append(out, r)
	}
	dir := path.Dir(relPath)
	inFence := false
	fenceMarker := ""
	for _, line := range strings.Split(body, "\n") {
		if m := reFence.FindStringSubmatch(line); m != nil {
			if !inFence {
				inFence, fenceMarker = true, m[1]
			} else if m[1] == fenceMarker {
				inFence = false
			}
			continue
		}
		if inFence {
			continue
		}
		// Archive pointers carry backticked vault-root paths.
		if m := reArchivePtr.FindStringSubmatch(line); m != nil {
			if t := resolvePath(dir, m[2], true); t != "" {
				add(Ref{Kind: KindArchivedTo, Target: "doc:" + t, ValidUntil: m[1], EventDate: m[1]})
			}
		}
		if m := rePartOf.FindStringSubmatch(line); m != nil {
			if t := partOfTarget(dir, m[1]); t != "" {
				add(Ref{Kind: KindPartOf, Target: t})
			}
		}
		if m := reDecision.FindStringSubmatch(line); m != nil {
			if t := resolvePath(dir, m[2], true); t != "" {
				add(Ref{Kind: KindDecides, Target: "doc:" + t, EventDate: m[1]})
			}
		}
		scan := reInlineCode.ReplaceAllString(line, "")
		for _, m := range reMdLink.FindAllStringSubmatch(scan, -1) {
			if t := resolvePath(dir, m[1], false); t != "" {
				add(Ref{Kind: KindMdLink, Target: "doc:" + t})
			}
		}
		for _, m := range reWiki.FindAllStringSubmatch(scan, -1) {
			if t := wikiTarget(m[1]); t != "" {
				add(Ref{Kind: KindWikilink, Target: t})
			}
		}
		for _, m := range reInlineTag.FindAllStringSubmatch(scan, -1) {
			if t := NormalizeTag(m[1]); t != "" && !isHeadingLike(line) {
				add(Ref{Kind: KindHasTag, Target: "tag:" + t})
			}
		}
	}
	for _, t := range tags {
		if n := NormalizeTag(t); n != "" {
			add(Ref{Kind: KindHasTag, Target: "tag:" + n})
		}
	}
	return out
}

func kindRank(k string) int {
	switch k {
	case KindPartOf:
		return 5
	case KindDecides:
		return 4
	case KindArchivedTo:
		return 3
	case KindMdLink, KindWikilink:
		return 2
	}
	return 1
}

func isHeadingLike(line string) bool {
	return strings.HasPrefix(strings.TrimSpace(line), "#")
}

// NormalizeTag lowercases a tag and strips a leading '#'.
func NormalizeTag(t string) string {
	t = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(t), "#")))
	if len(t) < 2 || strings.ContainsAny(t, " \t") {
		return ""
	}
	return t
}

func partOfTarget(dir, rest string) string {
	if m := reMdLink.FindStringSubmatch(rest); m != nil {
		if t := resolvePath(dir, m[1], false); t != "" {
			return "doc:" + t
		}
	}
	if m := reWiki.FindStringSubmatch(rest); m != nil {
		return wikiTarget(m[1])
	}
	if m := reBareMd.FindStringSubmatch(rest); m != nil {
		if t := resolvePath(dir, m[1], false); t != "" {
			return "doc:" + t
		}
	}
	name := strings.TrimSpace(strings.Trim(rest, "*_`\"' "))
	if name != "" && len(name) <= 80 {
		return "wiki:" + strings.ToLower(name)
	}
	return ""
}

// wikiTarget parses [[Note|Alias#H]] / [[Note#H|Alias]] into a wiki:/doc: key.
func wikiTarget(inner string) string {
	t := inner
	if i := strings.Index(t, "|"); i >= 0 {
		t = t[:i]
	}
	if i := strings.Index(t, "#"); i >= 0 {
		t = t[:i]
	}
	t = strings.TrimSpace(t)
	if t == "" {
		return ""
	}
	if strings.Contains(t, "/") {
		p := strings.TrimPrefix(path.Clean(t), "/")
		if !strings.HasSuffix(strings.ToLower(p), ".md") {
			p += ".md"
		}
		if strings.HasPrefix(p, "..") {
			return ""
		}
		return "doc:" + p
	}
	return "wiki:" + strings.TrimSuffix(strings.ToLower(t), ".md")
}

// resolvePath resolves a Markdown link target to a vault-relative .md path.
// External URLs, anchors-only and paths escaping the vault return "".
// rootFirst treats the target as vault-root relative (decision/archive lines).
func resolvePath(dir, target string, rootFirst bool) string {
	t := strings.TrimSpace(target)
	if t == "" || strings.HasPrefix(t, "#") || strings.Contains(t, "://") || strings.HasPrefix(t, "mailto:") {
		return ""
	}
	if i := strings.IndexAny(t, "#?"); i >= 0 {
		t = t[:i]
	}
	t = strings.ReplaceAll(t, "%20", " ")
	if !strings.HasSuffix(strings.ToLower(t), ".md") {
		return ""
	}
	var p string
	switch {
	case strings.HasPrefix(t, "/"):
		p = path.Clean(strings.TrimPrefix(t, "/"))
	case rootFirst:
		p = path.Clean(t)
	default:
		p = path.Clean(path.Join(dir, t))
	}
	if p == "." || strings.HasPrefix(p, "../") || p == ".." {
		return ""
	}
	return p
}

// Stem returns the lowercased file stem used to resolve wikilinks.
func Stem(relPath string) string {
	return strings.ToLower(strings.TrimSuffix(path.Base(relPath), path.Ext(relPath)))
}
