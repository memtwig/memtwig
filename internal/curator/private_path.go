package curator

import (
	"path"
	"strings"
)

// IsPrivatePath reports whether relPath lives under the top-level "private"
// folder (case-insensitive on the first segment). Curator scanners use it so
// private notes are never read into profile context, candidate pairs, hub
// dossiers, or proposals, and never sent to an LLM. vault.WalkNotes already
// skips the exact lowercase "private" dir; this helper additionally covers
// case variants ("Private/...") that the walker lets through.
func IsPrivatePath(relPath string) bool {
	p := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(relPath), "\\", "/"), "/")
	if p == "" {
		return false
	}
	p = path.Clean(p)
	first := p
	if i := strings.IndexByte(p, '/'); i >= 0 {
		first = p[:i]
	}
	return strings.EqualFold(first, "private")
}
