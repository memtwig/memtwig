package cloud

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/memtwig/memtwig/internal/vault"
)

// handleNoteMove serves POST /api/v1/note/move {"from":"a/b.md","to":"a/c.md"}.
//
// It renames or re-parents a note together with its sub-notes: a note `a/b.md`
// owns the folder `a/b/`, so that folder moves to `a/c/`. Markdown links and
// wikilinks that pointed at a moved note are rewritten, as are relative links
// inside the moved notes whose folder changed. Everything lands in one git commit.
func (s *CloudServer) handleNoteMove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	t, readOnly, isCookieAuth, err := s.authenticateTenant(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if isCookieAuth && s.sessions != nil && !s.sessions.CheckOrigin(r) {
		writeJSONError(w, http.StatusForbidden, "origin_not_allowed")
		return
	}
	if readOnly {
		writeJSONError(w, http.StatusForbidden, "write_permission_required")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	var req struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_json")
		return
	}

	var res noteMoveResult
	var apiErr string
	var apiCode int
	var usedBytes int64
	err = s.tenants.WithTenant(r.Context(), t.ID, TenantOptions{ReadOnly: false}, func(tc *TenantContext) error {
		var mErr error
		res, mErr = moveNote(tc.VaultDir, req.From, req.To)
		var me *moveError
		if errors.As(mErr, &me) {
			apiErr, apiCode = me.code, me.status
			return nil
		}
		if mErr != nil {
			return mErr
		}
		if _, err := tc.Store.EnsureFresh(r.Context(), tc.Cfg); err != nil {
			log.Printf("[cloud-panel] EnsureFresh after move tenant=%s: %v", t.ID, err)
		}
		if _, err := gitCommitAll(r.Context(), tc.GitDir, tc.VaultDir, "user: panel move "+res.From+" -> "+res.Path); err != nil {
			log.Printf("[cloud-panel] git commit after move tenant=%s: %v", t.ID, err)
		}
		if sz, bErr := TenantStorageBytes(tc.RootDir); bErr == nil {
			usedBytes = sz
		}
		return nil
	})
	if err != nil {
		log.Printf("[cloud-panel] note move tenant=%s: %v", t.ID, err)
		writeJSONError(w, http.StatusInternalServerError, "store_error")
		return
	}
	if apiErr != "" {
		writeJSONError(w, apiCode, apiErr)
		return
	}
	if usedBytes > 0 {
		_ = s.store.UpdateTenantStorageBytes(r.Context(), t.ID, usedBytes, s.now().UTC())
	}
	if s.workers != nil {
		s.workers.OnTenantMutated(r.Context(), t.ID)
	}
	writeJSON(w, http.StatusOK, res)
}

type noteMoveResult struct {
	From         string            `json:"from"`
	Path         string            `json:"path"`
	Moved        map[string]string `json:"moved"`
	LinksUpdated int               `json:"links_updated"`
}

type moveError struct {
	status int
	code   string
}

func (e *moveError) Error() string { return e.code }

// moveNote performs the filesystem move and link rewrite inside vaultDir.
func moveNote(vaultDir, rawFrom, rawTo string) (noteMoveResult, error) {
	from, fromAbs, err := validateCloudNotePath(vaultDir, rawFrom)
	if err != nil {
		return noteMoveResult{}, &moveError{http.StatusBadRequest, "invalid_path"}
	}
	to, toAbs, err := validateCloudNotePath(vaultDir, rawTo)
	if err != nil {
		return noteMoveResult{}, &moveError{http.StatusBadRequest, "invalid_path"}
	}
	if from == to {
		return noteMoveResult{From: from, Path: to, Moved: map[string]string{}}, nil
	}
	if _, err := os.Stat(fromAbs); errors.Is(err, os.ErrNotExist) {
		return noteMoveResult{}, &moveError{http.StatusNotFound, "not_found"}
	} else if err != nil {
		return noteMoveResult{}, err
	}
	// Only a case change on a case-insensitive filesystem may hit the same file.
	if _, err := os.Stat(toAbs); err == nil && !strings.EqualFold(from, to) {
		return noteMoveResult{}, &moveError{http.StatusConflict, "already_exists"}
	}

	fromDir := strings.TrimSuffix(from, path.Ext(from))
	toDir := strings.TrimSuffix(to, path.Ext(to))
	if strings.HasPrefix(toDir+"/", fromDir+"/") {
		// Moving a note inside its own sub-notes folder.
		return noteMoveResult{}, &moveError{http.StatusBadRequest, "invalid_target"}
	}
	fromDirAbs := filepath.Join(vaultDir, filepath.FromSlash(fromDir))
	toDirAbs := filepath.Join(vaultDir, filepath.FromSlash(toDir))
	hasSubtree := false
	if st, err := os.Stat(fromDirAbs); err == nil && st.IsDir() {
		hasSubtree = true
		if _, err := os.Stat(toDirAbs); err == nil {
			return noteMoveResult{}, &moveError{http.StatusConflict, "already_exists"}
		}
	}

	// Old path -> new path for every note that moves.
	moved := map[string]string{from: to}
	if hasSubtree {
		err := filepath.WalkDir(fromDirAbs, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(strings.ToLower(d.Name()), ".md") {
				return nil
			}
			rel, rErr := filepath.Rel(vaultDir, p)
			if rErr != nil {
				return nil
			}
			rel = filepath.ToSlash(rel)
			moved[rel] = toDir + strings.TrimPrefix(rel, fromDir)
			return nil
		})
		if err != nil {
			return noteMoveResult{}, err
		}
	}

	if err := os.MkdirAll(filepath.Dir(toAbs), 0o755); err != nil {
		return noteMoveResult{}, err
	}
	if err := os.Rename(fromAbs, toAbs); err != nil {
		return noteMoveResult{}, err
	}
	if hasSubtree {
		if err := os.Rename(fromDirAbs, toDirAbs); err != nil {
			// Put the note back so the vault never ends up half moved.
			_ = os.Rename(toAbs, fromAbs)
			return noteMoveResult{}, err
		}
	}
	pruneEmptyDirs(vaultDir, filepath.Dir(fromAbs))

	updated, err := rewriteLinksAfterMove(vaultDir, moved)
	if err != nil {
		return noteMoveResult{}, fmt.Errorf("rewrite links: %w", err)
	}
	return noteMoveResult{From: from, Path: to, Moved: moved, LinksUpdated: updated}, nil
}

// pruneEmptyDirs removes now-empty folders from dir up to (not including) the vault root.
func pruneEmptyDirs(vaultDir, dir string) {
	root := filepath.Clean(vaultDir)
	for d := filepath.Clean(dir); d != root && strings.HasPrefix(d, root+string(filepath.Separator)); d = filepath.Dir(d) {
		if err := os.Remove(d); err != nil {
			return
		}
	}
}

// rewriteLinksAfterMove updates links across the vault after `moved` (old -> new path)
// has been applied on disk. It returns how many notes were rewritten.
func rewriteLinksAfterMove(vaultDir string, moved map[string]string) (int, error) {
	newToOld := make(map[string]string, len(moved))
	for o, n := range moved {
		newToOld[n] = o
	}
	notes, err := vault.WalkNotes(DefaultVaultName, vaultDir)
	if err != nil {
		return 0, err
	}
	// Wikilinks resolve by file stem: rename [[old]] only when no other note keeps that stem.
	stems := map[string]int{}
	for _, n := range notes {
		stems[noteStem(n.RelPath)]++
	}
	stemMap := map[string]string{}
	for o, n := range moved {
		oldStem, newStem := noteStem(o), noteStem(n)
		if oldStem != newStem && stems[oldStem] == 0 {
			stemMap[oldStem] = newStem
		}
	}

	count := 0
	for _, n := range notes {
		abs := filepath.Join(vaultDir, filepath.FromSlash(n.RelPath))
		raw, err := os.ReadFile(abs)
		if err != nil {
			continue
		}
		oldPath := n.RelPath
		if o, ok := newToOld[n.RelPath]; ok {
			oldPath = o
		}
		out := rewriteNoteLinks(string(raw), oldPath, n.RelPath, moved, stemMap)
		if out == string(raw) {
			continue
		}
		if err := os.WriteFile(abs, []byte(out), 0o600); err != nil {
			return count, err
		}
		count++
	}
	return count, nil
}

func noteStem(rel string) string {
	return strings.ToLower(strings.TrimSuffix(path.Base(rel), path.Ext(rel)))
}

var (
	moveReFence  = regexp.MustCompile("^\\s{0,3}(```|~~~)")
	moveReCode   = regexp.MustCompile("`[^`\\n]*`")
	moveReMdLink = regexp.MustCompile(`(\[[^\]]*\]\()([^)\s]+)((?:\s+"[^"]*")?\))`)
	moveReWiki   = regexp.MustCompile(`\[\[([^\]\n]+)\]\]`)
)

// rewriteNoteLinks rewrites the links of one note that lived at oldPath and now lives at newPath.
func rewriteNoteLinks(raw, oldPath, newPath string, moved, stemMap map[string]string) string {
	oldDir, newDir := path.Dir(oldPath), path.Dir(newPath)
	lines := strings.Split(raw, "\n")
	inFence, marker := false, ""
	for i, line := range lines {
		if m := moveReFence.FindStringSubmatch(line); m != nil {
			if !inFence {
				inFence, marker = true, m[1]
			} else if m[1] == marker {
				inFence = false
			}
			continue
		}
		if inFence {
			continue
		}
		lines[i] = outsideCode(line, func(seg string) string {
			seg = moveReMdLink.ReplaceAllStringFunc(seg, func(m string) string {
				p := moveReMdLink.FindStringSubmatch(m)
				if t, ok := remapMdTarget(p[2], oldDir, newDir, moved); ok {
					return p[1] + t + p[3]
				}
				return m
			})
			return moveReWiki.ReplaceAllStringFunc(seg, func(m string) string {
				inner := m[2 : len(m)-2]
				if t, ok := remapWikiTarget(inner, moved, stemMap); ok {
					return "[[" + t + "]]"
				}
				return m
			})
		})
	}
	return strings.Join(lines, "\n")
}

// outsideCode applies fn to the parts of line that are not inline code spans.
func outsideCode(line string, fn func(string) string) string {
	locs := moveReCode.FindAllStringIndex(line, -1)
	if len(locs) == 0 {
		return fn(line)
	}
	var b strings.Builder
	last := 0
	for _, l := range locs {
		b.WriteString(fn(line[last:l[0]]))
		b.WriteString(line[l[0]:l[1]])
		last = l[1]
	}
	b.WriteString(fn(line[last:]))
	return b.String()
}

// remapMdTarget returns the new link target for a Markdown link, or false when it is unchanged.
func remapMdTarget(target, oldDir, newDir string, moved map[string]string) (string, bool) {
	if target == "" || strings.HasPrefix(target, "#") || strings.Contains(target, "://") || strings.HasPrefix(target, "mailto:") {
		return "", false
	}
	base, suffix := target, ""
	if i := strings.IndexAny(base, "#?"); i >= 0 {
		base, suffix = base[:i], base[i:]
	}
	decoded := strings.ReplaceAll(base, "%20", " ")
	if !strings.HasSuffix(strings.ToLower(decoded), ".md") {
		return "", false
	}
	rooted := strings.HasPrefix(decoded, "/")
	var resolved string
	if rooted {
		resolved = path.Clean(strings.TrimPrefix(decoded, "/"))
	} else {
		resolved = path.Clean(path.Join(oldDir, decoded))
	}
	if resolved == "." || resolved == ".." || strings.HasPrefix(resolved, "../") {
		return "", false
	}
	dest := resolved
	if n, ok := moved[resolved]; ok {
		dest = n
	}
	if dest == resolved && (rooted || oldDir == newDir) {
		return "", false
	}
	var out string
	if rooted {
		out = "/" + dest
	} else {
		out = relativePath(newDir, dest)
	}
	if strings.Contains(base, "%20") {
		out = strings.ReplaceAll(out, " ", "%20")
	}
	out += suffix
	return out, out != target
}

// remapWikiTarget handles [[path/note]] (vault-root) and [[stem]] links, keeping heading and alias.
func remapWikiTarget(inner string, moved, stemMap map[string]string) (string, bool) {
	name, rest := inner, ""
	if i := strings.IndexAny(name, "|#"); i >= 0 {
		name, rest = name[:i], name[i:]
	}
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "", false
	}
	if strings.Contains(trimmed, "/") {
		p := strings.TrimPrefix(path.Clean(trimmed), "/")
		hasExt := strings.HasSuffix(strings.ToLower(p), ".md")
		if !hasExt {
			p += ".md"
		}
		n, ok := moved[p]
		if !ok {
			return "", false
		}
		if !hasExt {
			n = strings.TrimSuffix(n, path.Ext(n))
		}
		return n + rest, true
	}
	key := strings.ToLower(strings.TrimSuffix(trimmed, ".md"))
	n, ok := stemMap[key]
	if !ok {
		return "", false
	}
	return n + rest, true
}

// relativePath returns target relative to dir, both vault-relative slash paths.
func relativePath(dir, target string) string {
	if dir == "." {
		return target
	}
	from := strings.Split(dir, "/")
	to := strings.Split(target, "/")
	i := 0
	for i < len(from) && i < len(to)-1 && from[i] == to[i] {
		i++
	}
	return strings.Repeat("../", len(from)-i) + strings.Join(to[i:], "/")
}
