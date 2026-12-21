package cloud

import (
	"net/url"
	"path"
	"regexp"
	"strings"
)

// isPrivatePath reports whether a vault-relative path lives under the top-level
// "private" folder (case-insensitive on the first segment, e.g. "private/foo.md",
// "Private/sub/bar.md"). A root file named "private.md" is not private. The bare
// folder name "private" itself counts, so MCP topic/id arguments that name the
// folder are treated as private too. Cloud-only: the local CLI keeps its own
// (lowercase, any-depth) vault walker semantics.
func isPrivatePath(relPath string) bool {
	p := normalizePrivateCheckPath(relPath)
	if p == "" {
		return false
	}
	if strings.HasPrefix(strings.ToLower(p), ".episodes/private") {
		return true
	}
	first := p
	if i := strings.IndexByte(p, '/'); i >= 0 {
		first = p[:i]
	}
	return strings.EqualFold(first, "private")
}

// normalizePrivateCheckPath canonicalizes a user/tool-supplied note reference for
// private checks: portal URLs (/n/private/x.md), legacy "vault:private/x.md" ids,
// query/fragment suffixes, backslashes and dot segments are folded so no spelling
// of the private folder slips through.
func normalizePrivateCheckPath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if i := strings.Index(s, "/n/"); i >= 0 {
		s = s[i+3:]
	}
	if u, err := url.PathUnescape(s); err == nil {
		s = u
	}
	s = strings.ReplaceAll(s, "\\", "/")
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		s = s[:i]
	}
	if i := strings.Index(s, ":"); i > 0 && !strings.Contains(s[:i], "/") {
		s = s[i+1:]
	}
	s = strings.TrimPrefix(strings.TrimSpace(s), "/")
	if s == "" {
		return ""
	}
	clean := path.Clean(s)
	if clean == "." {
		return ""
	}
	// Drop leading ../ segments so "x/../../private/y.md" still resolves private.
	for strings.HasPrefix(clean, "../") {
		clean = strings.TrimPrefix(clean, "../")
	}
	return clean
}

// rePrivatePathRef matches a textual reference to a top-level "private/" path
// ("private/x.md", "\"private/x.md\"", "(private/x.md)") without matching
// nested segments ("projects/private/x.md") or slash prose ("public/private/hybrid").
var rePrivatePathRef = regexp.MustCompile("(?i)(^|[\\s\"'(\\[`,:=])(?:private[\\\\/]|\\.episodes[\\\\/]private)")

// containsPrivatePathRef reports whether free text (an MCP text payload, a working
// snapshot, a profile snippet) references a path under a private folder.
func containsPrivatePathRef(s string) bool {
	return rePrivatePathRef.MatchString(s)
}

// sanitizePrivateLines drops every line that references a private-folder path.
// Used as a defense-in-depth net over snapshots/snippets built from the vault:
// the builders already skip private dirs, this guarantees the invariant even if
// a public note merely links to a private one.
func sanitizePrivateLines(s string) string {
	if !containsPrivatePathRef(s) {
		return s
	}
	lines := strings.Split(s, "\n")
	kept := lines[:0]
	for _, line := range lines {
		if containsPrivatePathRef(line) {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}
