package curator

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/memtwig/memtwig/internal/proposal"
	"github.com/memtwig/memtwig/internal/split"
	"github.com/memtwig/memtwig/internal/vault"
)

type CurateReport struct {
	VaultName         string   `json:"vault"`
	IndexNotes        int      `json:"index_notes"`
	ProposalsCreated  int      `json:"proposals_created"`
	ProposalsExpired  int      `json:"proposals_expired"`
	ProposalsOpen     int      `json:"proposals_open"`
	OversizeNotes     int      `json:"oversize_notes"`
	OversizePaths     []string `json:"oversize_paths,omitempty"`
	StaleNotes        int      `json:"stale_notes"`
	UnsyncedDecisions int      `json:"unsynced_decisions"`
}

// CurateOptions controls the deterministic curation pass.
type CurateOptions struct {
	MaxNoteBytes int
	StaleDays    int
	// ProposalMaxAgeDays closes open proposals older than this many days as
	// "expired" (written to history). 0 or less disables expiry.
	ProposalMaxAgeDays int
	// OversizeExempt are extra glob patterns excluded from oversize counts.
	OversizeExempt []string
	Now            time.Time
}

var reDecisionTarget = regexp.MustCompile(`^-\s+(\d{4}-\d{2}-\d{2})\s+(.+?)\s+->\s+(\S+\.md)\s*$`)

// Decide appends a dated decision at the top of decisions/YYYY-MM.md and optionally notes/proposes it on targetRel.
func Decide(vaultRoot, project, summary, targetRel string, allowDirectWrite bool) (string, error) {
	today := time.Now().Format("2006-01-02")
	month := today[:7]
	decDir := filepath.Join(vaultRoot, "decisions")
	if err := os.MkdirAll(decDir, 0o755); err != nil {
		return "", err
	}
	decFile := filepath.Join(decDir, month+".md")

	entry := fmt.Sprintf("- %s %s: %s", today, strings.TrimSpace(project), strings.TrimSpace(summary))
	if targetRel != "" {
		entry += " -> " + filepath.ToSlash(strings.TrimPrefix(targetRel, "/"))
	}

	existing, err := os.ReadFile(decFile)
	if err != nil {
		if !os.IsNotExist(err) {
			return "", err
		}
		header := fmt.Sprintf("# Decisions %s\n\nUpdated: %s\n\n%s\n", month, today, entry)
		if err := os.WriteFile(decFile, []byte(header), 0o644); err != nil {
			return "", err
		}
	} else {
		text := string(existing)
		if strings.Contains(text, entry) {
			return "duplicate decision ignored", nil
		}
		// Insert right after header / first blank line so newest stays at top
		lines := strings.Split(text, "\n")
		insertAt := len(lines)
		for i, l := range lines {
			if strings.HasPrefix(l, "- ") {
				insertAt = i
				break
			}
		}
		var out []string
		out = append(out, lines[:insertAt]...)
		out = append(out, entry)
		out = append(out, lines[insertAt:]...)
		if err := os.WriteFile(decFile, []byte(strings.Join(out, "\n")), 0o644); err != nil {
			return "", err
		}
	}

	if targetRel == "" {
		return fmt.Sprintf("decision logged in decisions/%s.md", month), nil
	}

	targetRel = filepath.ToSlash(strings.TrimPrefix(targetRel, "/"))
	noteLine := fmt.Sprintf("- [%s · decision] %s", today, strings.TrimSpace(summary))
	parsed, parseErr := vault.ParseNote("", vaultRoot, targetRel)
	if allowDirectWrite && (parseErr != nil || parsed.Owner == "") {
		abs := filepath.Join(vaultRoot, filepath.FromSlash(targetRel))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			return "", err
		}
		f, err := os.OpenFile(abs, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return "", err
		}
		_, werr := f.WriteString("\n" + noteLine + "\n")
		f.Close()
		if werr != nil {
			return "", werr
		}
		return fmt.Sprintf("decision logged in decisions/%s.md and appended to %s", month, targetRel), nil
	}

	p, _, err := proposal.Add(vaultRoot, proposal.Proposal{
		Kind:    "append",
		Path:    targetRel,
		Content: noteLine,
		Reason:  "decision recorded in decisions/" + month + ".md",
		Author:  "memtwig-decide",
	})
	var open *proposal.OpenOnPathError
	if errors.As(err, &open) {
		return fmt.Sprintf("decision logged in decisions/%s.md; not queued for %s because open proposal(s) %s exist on it: decide them, then propose the note line again", month, targetRel, strings.Join(open.IDs, ", ")), nil
	}
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("decision logged in decisions/%s.md; proposal %s queued for %s", month, p.ID, targetRel), nil
}

// decisionAlreadyIn reports whether the decision text (with or without a
// leading "Project: " prefix) already appears in the note or in its split
// sub-notes (<dir>/<name>/*.md), ignoring case and whitespace.
func decisionAlreadyIn(vaultRoot, relPath, decText string) bool {
	norm := func(s string) string { return strings.Join(strings.Fields(strings.ToLower(s)), " ") }
	wants := []string{norm(decText)}
	if i := strings.Index(decText, ": "); i > 0 && !strings.ContainsAny(decText[:i], "[]()") {
		wants = append(wants, norm(decText[i+2:]))
	}
	abs := filepath.Join(vaultRoot, filepath.FromSlash(relPath))
	files := []string{abs}
	if subs, err := filepath.Glob(filepath.Join(strings.TrimSuffix(abs, ".md"), "*.md")); err == nil {
		files = append(files, subs...)
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		body := norm(string(raw))
		for _, w := range wants {
			if w != "" && strings.Contains(body, w) {
				return true
			}
		}
	}
	return false
}

func init() {
	proposal.RegisterApplier("invalidate", applyInvalidateProposal)
}

// minInvalidateNeedle is the shortest needle an invalidate proposal may use, so a
// vague snippet cannot archive half a note.
const minInvalidateNeedle = 8

// applyInvalidateProposal archives the superseded line(s) named by an approved
// invalidate proposal. proposal.Approve has already refused stale proposals (BaseHash).
func applyInvalidateProposal(vaultRoot string, p proposal.Proposal) error {
	needle := p.InvalidateNeedle()
	if strings.Contains(needle, "\n") || len(needle) < minInvalidateNeedle {
		return fmt.Errorf("invalidate proposal %s needs a single-line needle of at least %d characters", p.ID, minInvalidateNeedle)
	}
	reason := strings.Join(strings.Fields(p.Reason), " ")
	if reason == "" {
		reason = "superseded"
	}
	if len(reason) > 160 {
		reason = truncateUTF8(reason, 160)
	}
	_, _, err := Invalidate(vaultRoot, p.Path, needle, reason)
	return err
}

// CountNeedleLines returns how many lines of raw contain needle (case-insensitive),
// and whether any of them is a top-of-file header or frontmatter line.
func CountNeedleLines(raw, needle string) (int, bool) {
	lower := strings.ToLower(strings.TrimSpace(needle))
	if lower == "" {
		return 0, false
	}
	n, header := 0, false
	inFrontmatter := strings.HasPrefix(raw, "---\n") || strings.HasPrefix(raw, "---\r\n")
	for i, l := range strings.Split(raw, "\n") {
		t := strings.TrimSpace(l)
		if inFrontmatter && i > 0 && t == "---" {
			inFrontmatter = false
			continue
		}
		if !strings.Contains(strings.ToLower(l), lower) {
			continue
		}
		n++
		if (inFrontmatter && i > 0) || i == 0 || strings.HasPrefix(t, "#") || reHeaderLine.MatchString(t) {
			header = true
		}
	}
	return n, header
}

var reHeaderLine = regexp.MustCompile(`(?i)^(?:status|stato|updated|aggiornato|owner|proprietario|trust|valido dal)\s*:`)

// Invalidate moves lines matching needle from a live note into <dir>/archive/<file> (append-only)
// and leaves a dated pointer in the live note.
func Invalidate(vaultRoot, relPath, needle, reason string) (int, string, error) {
	relPath = filepath.ToSlash(strings.TrimPrefix(strings.TrimSpace(relPath), "/"))
	for _, seg := range strings.Split(relPath, "/") {
		if seg == "" || strings.HasPrefix(seg, ".") {
			return 0, "", fmt.Errorf("invalid note path %q", relPath)
		}
	}
	abs, err := vault.SafeJoin(vaultRoot, relPath)
	if err != nil {
		return 0, "", err
	}
	raw, err := os.ReadFile(abs)
	if err != nil {
		return 0, "", err
	}
	lines := strings.Split(string(raw), "\n")
	var kept, moved []string
	lowerNeedle := strings.ToLower(strings.TrimSpace(needle))
	inFM := false
	inPrivate := false
	inAuto := false
	for i, l := range lines {
		trim := strings.TrimSpace(l)
		if i == 0 && trim == "---" {
			inFM = true
			kept = append(kept, l)
			continue
		}
		if inFM {
			kept = append(kept, l)
			if trim == "---" {
				inFM = false
			}
			continue
		}
		low := strings.ToLower(l)
		if strings.Contains(low, "memtwig:auto:start") {
			inAuto = true
		}
		if strings.Contains(low, "<private") {
			inPrivate = true
		}
		protected := inAuto || inPrivate || strings.HasPrefix(trim, "#") || (i < 15 && reHeaderLine.MatchString(trim))
		if !protected && lowerNeedle != "" && strings.Contains(low, lowerNeedle) {
			moved = append(moved, l)
		} else {
			kept = append(kept, l)
		}
		if strings.Contains(low, "</private>") {
			inPrivate = false
		}
		if strings.Contains(low, "memtwig:auto:end") {
			inAuto = false
		}
	}
	if len(moved) == 0 {
		return 0, "", fmt.Errorf("no lines matched %q in %s", needle, relPath)
	}

	today := time.Now().Format("2006-01-02")
	dir := filepath.Dir(relPath)
	base := filepath.Base(relPath)
	archiveRel := filepath.ToSlash(filepath.Join(dir, "archive", base))
	if dir == "." {
		archiveRel = "archive/" + base
	}
	archiveAbs := filepath.Join(vaultRoot, filepath.FromSlash(archiveRel))
	if err := os.MkdirAll(filepath.Dir(archiveAbs), 0o755); err != nil {
		return 0, "", err
	}

	var archBlock strings.Builder
	archBlock.WriteString(fmt.Sprintf("\n## Archived %s (%s)\n", today, reason))
	for _, m := range moved {
		archBlock.WriteString(m + "\n")
	}
	f, err := os.OpenFile(archiveAbs, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return 0, "", err
	}
	_, werr := f.WriteString(archBlock.String())
	f.Close()
	if werr != nil {
		return 0, "", werr
	}

	pointer := fmt.Sprintf("- [%s · invalidated] %d line(s) moved to `%s` (%s).", today, len(moved), archiveRel, reason)
	body := strings.TrimRight(strings.Join(kept, "\n"), "\n")
	if body != "" {
		body += "\n"
	}
	body += pointer + "\n"
	if err := vault.WriteFileAtomic(abs, []byte(body), 0o644); err != nil {
		return 0, "", err
	}
	return len(moved), archiveRel, nil
}

// Curate runs a deterministic hygiene pass over a vault with default options
// and no proposal expiry. See CurateWithOptions.
func Curate(vaultName, vaultRoot string, maxNoteBytes int, staleDays int) (CurateReport, error) {
	return CurateWithOptions(vaultName, vaultRoot, CurateOptions{MaxNoteBytes: maxNoteBytes, StaleDays: staleDays})
}

// CurateWithOptions runs a deterministic hygiene pass over a vault: expires
// open proposals older than ProposalMaxAgeDays, counts oversize notes (split
// them with memtwig split --all-oversize), queues review proposals for stale
// active notes and unsynced decisions, and regenerates index.md.
func CurateWithOptions(vaultName, vaultRoot string, opts CurateOptions) (CurateReport, error) {
	maxNoteBytes, staleDays := opts.MaxNoteBytes, opts.StaleDays
	if maxNoteBytes <= 0 {
		maxNoteBytes = 8192
	}
	if staleDays <= 0 {
		staleDays = 90
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	rep := CurateReport{VaultName: vaultName}

	expired, err := proposal.Expire(vaultRoot, opts.ProposalMaxAgeDays, now)
	if err != nil {
		return rep, err
	}
	rep.ProposalsExpired = len(expired)

	notes, err := vault.WalkNotes(vaultName, vaultRoot)
	if err != nil {
		return rep, err
	}
	noteByPath := map[string]vault.Note{}
	cutoff := now.AddDate(0, 0, -staleDays).Format("2006-01-02")

	for _, n := range notes {
		if IsPrivatePath(n.RelPath) {
			continue // private notes never enter curator proposals or the index count
		}
		noteByPath[n.RelPath] = n
		if int(n.SizeBytes) > maxNoteBytes && !split.IsExempt(n.RelPath, opts.OversizeExempt) {
			// No proposal: memtwig split --all-oversize fixes these without losing text.
			rep.OversizeNotes++
			rep.OversizePaths = append(rep.OversizePaths, n.RelPath)
		}
		if n.Status == "active" && n.Updated != "" && n.Updated < cutoff {
			rep.StaleNotes++
			_, created, _ := proposal.Add(vaultRoot, proposal.Proposal{
				Kind:    "review",
				Path:    n.RelPath,
				Content: fmt.Sprintf("Review active note %s (last updated %s, >%d days ago): update or park.", n.RelPath, n.Updated, staleDays),
				Reason:  "stale active note",
				Author:  "memtwig-curator",
			})
			if created {
				rep.ProposalsCreated++
			}
		}
	}

	// Check decisions/YYYY-MM.md for targets whose updated date is older than the decision date
	for _, decFolder := range []string{"decisions", "decisioni"} {
		entries, err := os.ReadDir(filepath.Join(vaultRoot, decFolder))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(vaultRoot, decFolder, e.Name()))
			if err != nil {
				continue
			}
			for _, line := range strings.Split(string(raw), "\n") {
				m := reDecisionTarget.FindStringSubmatch(strings.TrimSpace(line))
				if len(m) != 4 {
					continue
				}
				decDate, decText, target := m[1], m[2], m[3]
				if targetNote, ok := noteByPath[target]; ok {
					if targetNote.Updated != "" && targetNote.Updated < decDate && !decisionAlreadyIn(vaultRoot, target, decText) {
						rep.UnsyncedDecisions++
						_, created, _ := proposal.Add(vaultRoot, proposal.Proposal{
							Kind:    "append",
							Path:    target,
							Content: fmt.Sprintf("- [%s · decision] %s", decDate, decText),
							Reason:  fmt.Sprintf("decision from %s/%s newer than note updated date (%s)", decFolder, e.Name(), targetNote.Updated),
							Author:  "memtwig-curator",
						})
						if created {
							rep.ProposalsCreated++
						}
					}
				}
			}
		}
	}

	if _, err := os.Stat(filepath.Join(vaultRoot, "memtwig.toml")); err == nil {
		n, err := vault.GenerateIndex(vaultRoot)
		if err == nil {
			rep.IndexNotes = n
		}
	} else {
		rep.IndexNotes = len(noteByPath)
	}

	if open, err := proposal.List(vaultRoot, false); err == nil {
		rep.ProposalsOpen = len(open)
	}
	return rep, nil
}
