package index

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/memtwig/memtwig/internal/graph"
	"github.com/memtwig/memtwig/internal/lint"
	"github.com/memtwig/memtwig/internal/vault"
)

// docRecord is a parsed note ready to be written to the index.
type docRecord struct {
	note       vault.Note
	summary    string
	folder     string
	hub        string
	trust      string
	tags       []string
	validFrom  string
	validUntil string
	archived   bool
	refs       []graph.Ref
	chunks     []chunkRecord
}

type chunkRecord struct {
	sec        Section
	embedText  string
	sha        string
	stems      string
	sourceKind string
	validFrom  string
	validUntil string
	superseded bool
	supAt      string
	vec        []float32 // resolved vector (nil when unavailable)
	sq8        []int8
	sq8Scale   float32
}

var (
	reHeadKV     = regexp.MustCompile(`(?im)^\s*(trust|description|descrizione|summary|valid_until|valido fino al|tags)\s*:\s*(.+?)\s*$`)
	reYAMLList   = regexp.MustCompile(`[\p{L}\p{N}_/-]+`)
	reDateAny    = regexp.MustCompile(`\d{4}-\d{2}-\d{2}`)
	reHeaderLine = regexp.MustCompile(`(?i)^\s*(?:status|stato|valid_from|valido dal|updated|aggiornat[oa]|owner|proprietario|trust|description|descrizione|summary|valid_until|valido fino al|tags)\s*:`)
)

// IsArchivePath reports whether relPath lies in a cold archive/ or archivio/ partition.
func IsArchivePath(relPath string) bool {
	for _, seg := range strings.Split(filepath.ToSlash(relPath), "/") {
		if seg == "archive" || seg == "archivio" {
			return true
		}
	}
	return false
}

// WalkArchives returns notes under archive/ and archivio/ directories (skipped by
// vault.WalkNotes) so history stays searchable as a cold partition.
func WalkArchives(vaultName, root string) ([]vault.Note, error) {
	var notes []vault.Note
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if p != root && (name == ".git" || name == ".curator" || strings.HasPrefix(name, ".") || strings.EqualFold(name, "private") || name == "bin" || name == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(name), ".md") {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if !IsArchivePath(rel) {
			return nil
		}
		n, err := vault.ParseNote(vaultName, root, rel)
		if err == nil {
			notes = append(notes, n)
		}
		return nil
	})
	sort.Slice(notes, func(i, j int) bool { return notes[i].RelPath < notes[j].RelPath })
	return notes, err
}

// headerBlock returns the frontmatter + first 12 body lines used for metadata.
func headerBlock(n vault.Note) string {
	head := n.Raw
	if len(n.Body) <= len(n.Raw) && strings.HasSuffix(n.Raw, n.Body) {
		head = n.Raw[:len(n.Raw)-len(n.Body)]
	}
	lines := strings.SplitN(n.Body, "\n", 13)
	if len(lines) > 12 {
		lines = lines[:12]
	}
	return head + strings.Join(lines, "\n")
}

// bodyLineOffset is the number of raw-file lines preceding the note body (frontmatter).
func bodyLineOffset(n vault.Note) int {
	if len(n.Body) <= len(n.Raw) && strings.HasSuffix(n.Raw, n.Body) {
		return strings.Count(n.Raw[:len(n.Raw)-len(n.Body)], "\n")
	}
	return 0
}

// ChunkFormat versions what text enters chunks, FTS5 and embeddings. Bump it whenever
// buildDocRecord changes the indexed text so RebuildOrUpdate re-chunks unchanged files.
// "2.1": <private> blocks stripped at index time; `updated` dropped from ContextHeader.
const ChunkFormat = "2.1"

// ContextHeader builds the zero-LLM structural contextualization prefix.
//
// The note's `updated` date is deliberately NOT part of the header: it is hashed into
// chunk_sha256, so including it would invalidate every chunk's embedding_cache entry each
// time one bullet is edited on a new day. Recency already lives in documents.updated_at
// and feeds the recency scorer directly.
func ContextHeader(vaultName, relPath, title, headingPath string, tags []string, status string) string {
	st := status
	if st == "" {
		st = "unspecified"
	}
	tg := strings.Join(tags, ", ")
	return "[vault: " + vaultName + " | path: " + relPath + " | title: " + title + " | section: " + headingPath + " | tags: " + tg + " | status: " + st + "]"
}

// ChunkSHA hashes the canonical contextualized embed text.
func ChunkSHA(embedText string) string {
	h := sha256.Sum256([]byte(embedText))
	return hex.EncodeToString(h[:])
}

// buildDocRecord parses a note into its document and chunk records.
func buildDocRecord(vaultName string, n vault.Note, archived bool, chunkChars int, today string) docRecord {
	// <private>...</private> spans never reach chunks, FTS5, stems, graph edges or
	// embeddings (newlines are kept so chunk line ranges still match the file).
	n.Raw = lint.BlankPrivateBlocks(n.Raw)
	n.Body = lint.BlankPrivateBlocks(n.Body)
	d := docRecord{note: n, archived: archived, trust: vault.NormalizeTrust(n.Trust, n.RelPath)}
	rel := n.RelPath
	if i := strings.Index(rel, "/"); i >= 0 {
		d.folder = rel[:i]
	}
	head := headerBlock(n)
	validUntil := ""
	tagSet := map[string]bool{}
	for _, t := range n.Tags {
		if nt := graph.NormalizeTag(t); nt != "" && !tagSet[nt] {
			tagSet[nt] = true
			d.tags = append(d.tags, nt)
		}
	}
	for _, m := range reHeadKV.FindAllStringSubmatch(head, -1) {
		key, val := strings.ToLower(m[1]), strings.Trim(strings.TrimSpace(m[2]), `"'`)
		switch key {
		case "trust":
			if val != "" && (d.trust == "human" || strings.EqualFold(val, vault.TrustQuarantined)) {
				d.trust = vault.NormalizeTrust(val, rel)
			}
		case "description", "descrizione", "summary":
			if d.summary == "" {
				d.summary = val
			}
		case "valid_until", "valido fino al":
			if dt := reDateAny.FindString(val); dt != "" {
				validUntil = dt
			}
		case "tags":
			if len(n.Tags) == 0 {
				for _, t := range reYAMLList.FindAllString(val, -1) {
					if nt := graph.NormalizeTag(t); nt != "" && !tagSet[nt] {
						tagSet[nt] = true
						d.tags = append(d.tags, nt)
					}
				}
			}
		}
	}
	d.refs = graph.Extract(rel, n.Body, d.tags)
	for _, r := range d.refs {
		if r.Kind == graph.KindHasTag {
			t := strings.TrimPrefix(r.Target, "tag:")
			if !tagSet[t] {
				tagSet[t] = true
				d.tags = append(d.tags, t)
			}
		}
		if r.Kind == graph.KindPartOf && d.hub == "" && strings.HasPrefix(r.Target, "doc:") {
			d.hub = strings.TrimPrefix(r.Target, "doc:")
		}
	}
	if d.summary == "" {
		d.summary = firstProse(n.Body, 200)
	}

	secs := ChunkMarkdown(n.Title, n.Body, chunkChars)
	off := bodyLineOffset(n)
	earliest := ""
	latestArchived := ""
	for _, sec := range secs {
		if sec.FirstDate != "" && (earliest == "" || sec.FirstDate < earliest) {
			earliest = sec.FirstDate
		}
		if sec.ArchivedOn > latestArchived {
			latestArchived = sec.ArchivedOn
		}
	}
	d.validFrom = firstNonEmpty(n.ValidFrom, earliest, n.Updated, "0000-01-01")
	switch {
	case validUntil != "":
		d.validUntil = validUntil
	case archived:
		d.validUntil = firstNonEmpty(latestArchived, n.Updated, today)
	case n.Status == "closed":
		d.validUntil = firstNonEmpty(n.Updated, "9999-12-31")
	default:
		d.validUntil = "9999-12-31"
	}
	sourceKind := "note"
	if vault.IsDecisionLog(rel) {
		sourceKind = "decision"
	}
	if archived {
		sourceKind = "archive"
	}
	for _, sec := range secs {
		sec.LineStart += off
		sec.LineEnd += off
		if isHeaderOnly(sec.Content) {
			continue
		}
		embedText := ContextHeader(vaultName, rel, n.Title, sec.HeadingPath, d.tags, n.Status) + "\n" + sec.Content
		c := chunkRecord{
			sec:        sec,
			embedText:  embedText,
			sha:        ChunkSHA(embedText),
			stems:      StemText(sec.HeadingPath + "\n" + sec.Content),
			sourceKind: sourceKind,
			validFrom:  firstNonEmpty(sec.FirstDate, d.validFrom),
			validUntil: d.validUntil,
			superseded: sec.Superseded || archived,
		}
		if archived && sec.ArchivedOn != "" {
			c.validUntil = sec.ArchivedOn
		}
		if c.validFrom > c.validUntil {
			c.validFrom = c.validUntil
		}
		if c.superseded {
			c.supAt = firstNonEmpty(sec.ArchivedOn, n.Updated, today)
			if !archived {
				c.validUntil = firstNonEmpty(n.Updated, today)
				if c.validUntil < c.validFrom {
					c.validUntil = c.validFrom
				}
			}
		}
		d.chunks = append(d.chunks, c)
	}
	return d
}

// isHeaderOnly reports chunks made only of lightweight metadata headers.
func isHeaderOnly(content string) bool {
	for _, l := range strings.Split(content, "\n") {
		t := strings.TrimSpace(l)
		if t == "" || reHeaderLine.MatchString(t) {
			continue
		}
		return false
	}
	return true
}

func firstProse(body string, max int) string {
	inFence := false
	for _, l := range strings.Split(body, "\n") {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence || t == "" || strings.HasPrefix(t, "#") || reHeaderLine.MatchString(t) || strings.HasPrefix(t, "|") || IsSupersededText(t) || strings.Contains(t, "· invalidated]") {
			continue
		}
		r := []rune(t)
		if len(r) > max {
			r = r[:max]
		}
		return string(r)
	}
	return ""
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// docNodeKey / tagNodeKey build vault-local graph node keys.
func docNodeKey(rel string) string { return "doc:" + rel }

// cleanRel normalizes a relative path.
func cleanRel(p string) string { return strings.TrimPrefix(path.Clean("/"+p), "/") }
