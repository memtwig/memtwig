package vault

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type Note struct {
	VaultName string
	RelPath   string // slash-separated path relative to vault root
	AbsPath   string
	Title     string
	Status    string // active | parked | closed (also maps attivo/parcheggiato/chiuso)
	ValidFrom string
	Updated   string
	Owner     string
	// Trust is the provenance of the note: human | agent | imported | quarantined.
	// Defaults to human, or imported for notes under imported/ (see NormalizeTrust).
	Trust     string
	Tags      []string
	Body      string
	Raw       string
	SHA256    string
	SizeBytes int64
}

type frontmatter struct {
	Status       string   `yaml:"status"`
	Stato        string   `yaml:"stato"`
	ValidFrom    string   `yaml:"valid_from"`
	ValidoDal    string   `yaml:"valido_dal"`
	Updated      string   `yaml:"updated"`
	Aggiornato   string   `yaml:"aggiornato"`
	Owner        string   `yaml:"owner"`
	Proprietario string   `yaml:"proprietario"`
	Trust        string   `yaml:"trust"`
	Tags         []string `yaml:"tags"`
}

var (
	reHeading   = regexp.MustCompile(`(?m)^#\s+(.+)$`)
	reStatus    = regexp.MustCompile(`(?i)^(?:status|stato)\s*:\s*(\S+)`)
	reValidFrom = regexp.MustCompile(`(?i)^(?:valid_from|valido\s+dal)\s*:\s*(\d{4}-\d{2}-\d{2})`)
	reUpdated   = regexp.MustCompile(`(?i)^(?:updated|aggiornat[oa])\s*:\s*≤?(\d{4}-\d{2}-\d{2})`)
	reOwner     = regexp.MustCompile(`(?i)^(?:owner|proprietario)\s*:\s*(\S+)`)
	reTrust     = regexp.MustCompile(`(?i)^trust\s*:\s*(\S+)`)
)

// Trust provenance levels for notes.
const (
	TrustHuman       = "human"
	TrustAgent       = "agent"
	TrustImported    = "imported"
	TrustQuarantined = "quarantined"
)

// NormalizeTrust lowercases raw and returns it when it is an allowed trust level.
// Otherwise it returns the default for relPath: imported for notes under imported/,
// human everywhere else.
func NormalizeTrust(raw, relPath string) string {
	switch t := strings.ToLower(strings.Trim(strings.TrimSpace(raw), `"'`)); t {
	case TrustHuman, TrustAgent, TrustImported, TrustQuarantined:
		return t
	}
	if IsImportedPath(relPath) {
		return TrustImported
	}
	return TrustHuman
}

// IsImportedPath reports whether relPath lives under the imported/ quarantine tree.
func IsImportedPath(relPath string) bool {
	rel := strings.ToLower(filepath.ToSlash(strings.TrimPrefix(relPath, "/")))
	return rel == "imported" || strings.HasPrefix(rel, "imported/")
}

// IsUntrustedTrust reports whether trust marks raw imported or quarantined content
// that must never be laundered into higher-trust notes (persona/profile.md).
func IsUntrustedTrust(trust string) bool {
	t := strings.ToLower(strings.TrimSpace(trust))
	return t == TrustImported || t == TrustQuarantined
}

// IsDecisionLog reports whether relPath is an append-only monthly decision log (decisions/ or decisioni/).
func IsDecisionLog(relPath string) bool {
	rel := filepath.ToSlash(strings.TrimPrefix(relPath, "/"))
	return strings.HasPrefix(rel, "decisions/") || strings.HasPrefix(rel, "decisioni/")
}

// SafeJoin resolves rel inside root and rejects any path traversal outside root.
func SafeJoin(root, rel string) (string, error) {
	cleanRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	target, err := filepath.Abs(filepath.Join(cleanRoot, filepath.FromSlash(rel)))
	if err != nil {
		return "", err
	}
	if target != cleanRoot && !strings.HasPrefix(target, cleanRoot+string(os.PathSeparator)) {
		return "", fmt.Errorf("path traversal rejected: %s", rel)
	}
	return target, nil
}

// WriteFileAtomic writes data to abs via a temporary file in the same directory
// and an atomic rename so a crash or concurrent reader never observes a truncated note.
func WriteFileAtomic(abs string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(abs)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".memtwig-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, werr := tmp.Write(data)
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(name, perm)
	}
	if werr == nil {
		werr = os.Rename(name, abs)
	}
	if werr != nil {
		_ = os.Remove(name)
	}
	return werr
}

// ValidateDeletableNotePath checks that relPath targets a regular live Markdown note
// rather than a protected directory, generated index, archive, or append-only decision log.
func ValidateDeletableNotePath(relPath string) error {
	rel := filepath.ToSlash(strings.TrimPrefix(strings.TrimSpace(relPath), "/"))
	clean := filepath.ToSlash(filepath.Clean(rel))
	if rel == "" || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return fmt.Errorf("invalid note path: %q", relPath)
	}
	if !strings.HasSuffix(strings.ToLower(clean), ".md") {
		return fmt.Errorf("only Markdown (.md) notes can be deleted: %s", relPath)
	}
	if strings.EqualFold(clean, "index.md") || strings.EqualFold(clean, "README.md") {
		return fmt.Errorf("protected file cannot be deleted: %s", clean)
	}
	if IsDecisionLog(clean) {
		return fmt.Errorf("append-only decision log cannot be deleted: %s", clean)
	}
	for _, seg := range strings.Split(clean, "/") {
		if strings.HasPrefix(seg, ".") {
			return fmt.Errorf("protected hidden path cannot be deleted: %s", clean)
		}
		switch strings.ToLower(seg) {
		case "private", "archive", "archivio", "bin", "node_modules":
			return fmt.Errorf("protected path cannot be deleted: %s", clean)
		}
	}
	return nil
}

// InitOptions customizes vault scaffolding.
type InitOptions struct {
	NoScaffold bool
	GitInit    bool
}

// Init scaffolds a new memtwig vault directory with default options.
func Init(root string) error {
	return InitWithOptions(root, InitOptions{})
}

// InitWithOptions scaffolds a new memtwig vault directory.
func InitWithOptions(root string, opts InitOptions) error {
	dirs := []string{
		"projects",
		"decisions",
		"persona",
		"infra",
		".curator",
	}
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			return err
		}
	}
	today := time.Now().Format("2006-01-02")

	vaultToml := filepath.Join(root, "memtwig.toml")
	if _, err := os.Stat(vaultToml); os.IsNotExist(err) {
		content := "version = 1\nmax_note_bytes = 8192\n"
		if err := os.WriteFile(vaultToml, []byte(content), 0o644); err != nil {
			return err
		}
	}

	gitignore := filepath.Join(root, ".gitignore")
	if _, err := os.Stat(gitignore); os.IsNotExist(err) {
		content := "private/\n*.db\n*.db-wal\n*.db-shm\n.episodes/.lock\n"
		if err := os.WriteFile(gitignore, []byte(content), 0o644); err != nil {
			return err
		}
	}

	if !opts.NoScaffold {
		welcome := filepath.Join(root, "projects", "getting-started.md")
		if _, err := os.Stat(welcome); os.IsNotExist(err) {
			content := fmt.Sprintf(`---
status: active
valid_from: %s
updated: %s
---

# Getting Started

- [%s · memtwig] Vault initialized. Keep facts in projects/ and infra/, decisions in decisions/, and user preferences in persona/.
`, today, today, today)
			if err := os.WriteFile(welcome, []byte(content), 0o644); err != nil {
				return err
			}
		}
	}

	if opts.GitInit {
		if _, err := os.Stat(filepath.Join(root, ".git")); os.IsNotExist(err) {
			if gitBin, err := exec.LookPath("git"); err == nil {
				_ = exec.Command(gitBin, "-C", root, "init", "-q").Run()
			}
		}
	}

	_, err := GenerateIndex(root)
	return err
}

// WalkNotes reads all live Markdown notes in a vault, skipping dot-directories (.git, .curator, .episodes, ...), private, archive/archivio, and index.md.
func WalkNotes(vaultName, root string) ([]Note, error) {
	var notes []Note
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if p != root && (name == ".git" || name == ".curator" || strings.HasPrefix(name, ".") || strings.EqualFold(name, "private") || name == "archive" || name == "archivio" || name == "bin" || name == "node_modules") {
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
		if rel == "index.md" || rel == "README.md" {
			return nil
		}
		note, err := ParseNote(vaultName, root, rel)
		if err != nil {
			return nil
		}
		notes = append(notes, note)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(notes, func(i, j int) bool { return notes[i].RelPath < notes[j].RelPath })
	return notes, nil
}

// ParseNote parses a single Markdown note supporting both YAML frontmatter and lightweight top-of-file headers.
func ParseNote(vaultName, root, relPath string) (Note, error) {
	abs := filepath.Join(root, filepath.FromSlash(relPath))
	rawBytes, err := os.ReadFile(abs)
	if err != nil {
		return Note{}, err
	}
	return ParseNoteBytes(vaultName, abs, relPath, rawBytes), nil
}

// ParseNoteBytes parses note metadata from raw bytes already in memory (or from just the
// head of a file: frontmatter and lightweight headers live in the first lines).
func ParseNoteBytes(vaultName, abs, relPath string, rawBytes []byte) Note {
	sum := sha256.Sum256(rawBytes)
	raw := string(rawBytes)

	n := Note{
		VaultName: vaultName,
		RelPath:   filepath.ToSlash(relPath),
		AbsPath:   abs,
		Raw:       raw,
		Body:      raw,
		SHA256:    hex.EncodeToString(sum[:]),
		SizeBytes: int64(len(rawBytes)),
	}

	// 1. YAML frontmatter if present
	var fmRaw string
	if strings.HasPrefix(raw, "---\n") || strings.HasPrefix(raw, "---\r\n") {
		rest := raw[4:]
		if idx := strings.Index(rest, "\n---"); idx >= 0 {
			fmRaw = rest[:idx]
			var fm frontmatter
			if err := yaml.Unmarshal([]byte(fmRaw), &fm); err == nil {
				n.Status = normalizeStatus(firstNonEmpty(fm.Status, fm.Stato))
				n.ValidFrom = firstNonEmpty(fm.ValidFrom, fm.ValidoDal)
				n.Updated = firstNonEmpty(fm.Updated, fm.Aggiornato)
				n.Owner = firstNonEmpty(fm.Owner, fm.Proprietario)
				n.Trust = fm.Trust
				n.Tags = fm.Tags
			}
			after := rest[idx+4:]
			n.Body = strings.TrimLeft(after, "\r\n")
		}
	}

	// 2. Fallback lightweight headers: scan frontmatter lines first (recovers owner/status
	// even if YAML has a syntax quirk), then the first 12 body lines (compatible with ~/notes).
	var headerLines []string
	if fmRaw != "" {
		headerLines = append(headerLines, strings.Split(fmRaw, "\n")...)
	}
	bodyLines := strings.Split(n.Body, "\n")
	limit := 12
	if len(bodyLines) < limit {
		limit = len(bodyLines)
	}
	headerLines = append(headerLines, bodyLines[:limit]...)
	for _, line := range headerLines {
		trimmed := strings.TrimSpace(line)
		if n.Status == "" {
			if m := reStatus.FindStringSubmatch(trimmed); len(m) == 2 {
				n.Status = normalizeStatus(m[1])
			}
		}
		if n.ValidFrom == "" {
			if m := reValidFrom.FindStringSubmatch(trimmed); len(m) == 2 {
				n.ValidFrom = m[1]
			}
		}
		if n.Updated == "" {
			if m := reUpdated.FindStringSubmatch(trimmed); len(m) == 2 {
				n.Updated = m[1]
			}
		}
		if n.Owner == "" {
			if m := reOwner.FindStringSubmatch(trimmed); len(m) == 2 {
				n.Owner = m[1]
			}
		}
		if n.Trust == "" {
			if m := reTrust.FindStringSubmatch(trimmed); len(m) == 2 {
				n.Trust = m[1]
			}
		}
	}
	n.Trust = NormalizeTrust(n.Trust, n.RelPath)

	if m := reHeading.FindStringSubmatch(n.Body); len(m) == 2 {
		n.Title = strings.TrimSpace(m[1])
	} else {
		n.Title = strings.TrimSuffix(filepath.Base(relPath), filepath.Ext(relPath))
	}
	return n
}

// GenerateIndex writes an autogenerated index.md listing all live notes grouped by top-level directory.
func GenerateIndex(root string) (int, error) {
	notes, err := WalkNotes("", root)
	if err != nil {
		return 0, err
	}
	groups := map[string][]Note{}
	for _, n := range notes {
		dir := filepath.Dir(n.RelPath)
		if dir == "." {
			dir = "root"
		} else {
			dir = strings.Split(dir, "/")[0]
		}
		groups[dir] = append(groups[dir], n)
	}
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var sb strings.Builder
	sb.WriteString("# Vault Index\n\n")
	sb.WriteString(fmt.Sprintf("Updated: %s\n\n", time.Now().Format("2006-01-02")))
	sb.WriteString("<!-- Generated by memtwig. Do not edit manually. -->\n\n")

	for _, k := range keys {
		sb.WriteString("## " + k + "\n")
		for _, n := range groups[k] {
			meta := ""
			if n.Status != "" {
				meta = " (" + n.Status + ")"
			}
			sb.WriteString(fmt.Sprintf("- [%s](%s)%s\n", n.Title, n.RelPath, meta))
		}
		sb.WriteString("\n")
	}

	return len(notes), os.WriteFile(filepath.Join(root, "index.md"), []byte(sb.String()), 0o644)
}

func normalizeStatus(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "active", "attivo":
		return "active"
	case "parked", "parcheggiato":
		return "parked"
	case "closed", "chiuso":
		return "closed"
	default:
		return strings.ToLower(strings.TrimSpace(s))
	}
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}
