package proposal

import (
	"bufio"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/memtwig/memtwig/internal/vault"
)

var rePrivateBlock = regexp.MustCompile(`(?is)<\s*private\s*>.*?</\s*private\s*>`)

func extractPrivateBlocks(s string) []string {
	return rePrivateBlock.FindAllString(s, -1)
}

func maskPrivateBlocks(s string) string {
	return rePrivateBlock.ReplaceAllLiteralString(s, privatePlaceholder)
}

type Proposal struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`    // update | create | append | delete | split | invalidate (legacy: archive | review)
	Path      string `json:"path"`    // relative path inside vault
	Content   string `json:"content"` // proposed content or section
	Reason    string `json:"reason"`  // why the agent proposed this
	Author    string `json:"author"`  // agent / harness / user
	Status    string `json:"status"`  // open | approved | rejected | expired
	CreatedAt string `json:"created_at"`
	ClosedAt  string `json:"closed_at,omitempty"`
	Outcome   string `json:"outcome,omitempty"`
	// BaseHash is the hash of the target note when the proposal was created
	// ("sha256:<hex>" or BaseAbsent). Approve refuses update/create/delete/split
	// when the note changed since then. Empty on proposals made before v1.7.0.
	BaseHash string `json:"base_hash,omitempty"`
	// Supersedes lists open proposals on the same path that this one replaces.
	Supersedes []string `json:"supersedes,omitempty"`
	// DecisionReason records why an agent or the curator approved or rejected it.
	DecisionReason string `json:"decision_reason,omitempty"`
	// MaxBytes is the size cap a split proposal was planned for.
	MaxBytes int `json:"max_bytes,omitempty"`
	// Needle is the verbatim superseded snippet an invalidate proposal archives.
	// When empty, InvalidateNeedle falls back to Content.
	Needle string `json:"needle,omitempty"`
	// Surgical edit fields (kind="edit"): allow auto-rebase when unrelated
	// sections of the note change while the proposal is open.
	EditOp      string `json:"edit_op,omitempty"`      // str_replace | append_bullet | replace_section
	Section     string `json:"section,omitempty"`      // heading text or "Parent > Child"
	OldStr      string `json:"old_str,omitempty"`      // str_replace needle
	SectionHash string `json:"section_hash,omitempty"` // sha256:<hex> of targeted section at creation time
}

// InvalidateNeedle returns the snippet an invalidate proposal moves to archive/:
// Needle when set, otherwise the trimmed Content.
func (p Proposal) InvalidateNeedle() string {
	if n := strings.TrimSpace(p.Needle); n != "" {
		return n
	}
	return strings.TrimSpace(p.Content)
}

const (
	StatusOpen     = "open"
	StatusApproved = "approved"
	StatusRejected = "rejected"
	StatusExpired  = "expired"

	// BaseAbsent marks a proposal created while the target file did not exist.
	BaseAbsent = "absent"
)

// ErrStale is returned by Approve when the target note changed after the
// proposal was created. The caller should reject the proposal and, if the
// change is still wanted, propose it again against the current note.
var ErrStale = errors.New("stale proposal: the note changed after this proposal was created; reject it and re-propose against the current note")

// OpenOnPathError is returned by Add when other proposals are already open on
// the same path. Decide them, or pass their IDs in Proposal.Supersedes.
type OpenOnPathError struct {
	Path string
	IDs  []string
}

func (e *OpenOnPathError) Error() string {
	return fmt.Sprintf("open proposal(s) already exist on %s: %s; decide them first or supersede them", e.Path, strings.Join(e.IDs, ", "))
}

// Applier applies a proposal kind that the proposal package cannot apply by
// itself (for example "split"). It is called after the stale check.
type Applier func(vaultRoot string, p Proposal) error

var appliers = map[string]Applier{}

// RegisterApplier installs the function that applies proposals of kind.
func RegisterApplier(kind string, fn Applier) {
	appliers[kind] = fn
}

// FileHash returns the BaseHash value for the file at abs.
func FileHash(abs string) string {
	b, err := os.ReadFile(abs)
	if err != nil {
		return BaseAbsent
	}
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func storePath(vaultRoot string) string {
	return filepath.Join(vaultRoot, ".curator", "proposals.json")
}

func historyPath(vaultRoot string) string {
	return filepath.Join(vaultRoot, ".curator", "history.jsonl")
}

// DeterministicID computes a stable short SHA1 id so rejected proposals are never reopened.
func DeterministicID(kind, relPath, content string) string {
	norm := strings.Join(strings.Fields(strings.ToLower(content)), " ")
	h := sha1.Sum([]byte(kind + "|" + filepath.ToSlash(relPath) + "|" + norm))
	return hex.EncodeToString(h[:])[:12]
}

func LoadAll(vaultRoot string) (map[string]Proposal, error) {
	p := storePath(vaultRoot)
	data, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]Proposal{}, nil
		}
		return nil, err
	}
	out := map[string]Proposal{}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("parse %s: %w", p, err)
	}
	return out, nil
}

func saveAll(vaultRoot string, m map[string]Proposal) error {
	p := storePath(vaultRoot)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	// Temp file + rename: a crash mid-write must not truncate proposals.json.
	tmp, err := os.CreateTemp(filepath.Dir(p), "proposals.*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, werr := tmp.Write(append(data, '\n'))
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(name, 0o644)
	}
	if werr == nil {
		werr = os.Rename(name, p)
	}
	if werr != nil {
		_ = os.Remove(name)
	}
	return werr
}

func closedIDs(vaultRoot string) map[string]bool {
	out := map[string]bool{}
	f, err := os.Open(historyPath(vaultRoot))
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		var p Proposal
		if err := json.Unmarshal(sc.Bytes(), &p); err == nil && p.ID != "" {
			// Expired and stale-rejected proposals may be proposed again.
			if p.Status == StatusExpired || isStaleRejection(p) {
				delete(out, p.ID)
				continue
			}
			out[p.ID] = true
		}
	}
	return out
}

func appendHistory(vaultRoot string, p Proposal) error {
	hp := historyPath(vaultRoot)
	if err := os.MkdirAll(filepath.Dir(hp), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(hp, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	line, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	return err
}

const privatePlaceholder = "[memtwig:private-block-hidden]"

// safeTargetPath resolves relPath inside vaultRoot, rejecting traversal, hidden/dot
// segments (.git, .curator, .episodes, ..), and symlinks escaping vaultRoot.
func safeTargetPath(vaultRoot, relPath string) (string, error) {
	rel := filepath.ToSlash(strings.TrimPrefix(strings.TrimSpace(relPath), "/"))
	if rel == "" {
		return "", fmt.Errorf("invalid proposal path: %q", relPath)
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || strings.HasPrefix(seg, ".") {
			return "", fmt.Errorf("refusing hidden or traversal proposal path: %q", relPath)
		}
	}
	abs, err := vault.SafeJoin(vaultRoot, rel)
	if err != nil {
		return "", err
	}
	realRoot, err := filepath.EvalSymlinks(vaultRoot)
	if err != nil {
		realRoot, _ = filepath.Abs(vaultRoot)
	}
	// Walk up to the deepest existing ancestor and verify it stays inside realRoot.
	cur := abs
	for {
		if realCur, err := filepath.EvalSymlinks(cur); err == nil {
			if realCur != realRoot && !strings.HasPrefix(realCur, realRoot+string(os.PathSeparator)) {
				return "", fmt.Errorf("symlink escapes vault root: %s", relPath)
			}
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return abs, nil
}

// restorePrivateIfMasked replaces privatePlaceholder markers with the live note's
// <private> blocks when applying a proposal that was stored masked.
func restorePrivateIfMasked(target, content string) (string, error) {
	existing, err := os.ReadFile(target)
	if err != nil {
		return content, nil
	}
	blocks := extractPrivateBlocks(string(existing))
	if len(blocks) == 0 {
		return content, nil
	}
	// Legacy proposals stored raw <private> blocks directly.
	if strings.Count(content, privatePlaceholder) == 0 {
		if len(extractPrivateBlocks(content)) == len(blocks) {
			return content, nil
		}
		return "", fmt.Errorf("target note has %d <private> block(s): proposal must keep each %s placeholder", len(blocks), privatePlaceholder)
	}
	if strings.Count(content, privatePlaceholder) != len(blocks) {
		return "", fmt.Errorf("target note has %d <private> block(s): expected %d %s placeholders", len(blocks), len(blocks), privatePlaceholder)
	}
	for _, b := range blocks {
		content = strings.Replace(content, privatePlaceholder, b, 1)
	}
	return content, nil
}

func isStaleRejection(p Proposal) bool {
	if p.Status != StatusRejected {
		return false
	}
	dr := strings.ToLower(p.DecisionReason)
	oc := strings.ToLower(p.Outcome)
	return strings.HasPrefix(dr, "stale") || strings.HasPrefix(oc, "stale") ||
		strings.HasPrefix(dr, "superseded by ") || strings.HasPrefix(oc, "superseded by ")
}

// Add records a new proposal unless an identical one is already open or was
// previously approved or rejected (see closedIDs). Only one proposal may be
// open per path: if others are open, Add returns *OpenOnPathError unless the
// new proposal lists all of them in Supersedes, in which case they are closed
// as rejected ("superseded by <id>").
func Add(vaultRoot string, p Proposal) (Proposal, bool, error) {
	if p.Kind == "" {
		p.Kind = "append"
	}
	p.Path = filepath.ToSlash(strings.TrimPrefix(p.Path, "/"))
	target, err := safeTargetPath(vaultRoot, p.Path)
	if err != nil {
		return p, false, err
	}
	idContent := p.Content
	if p.Kind == "invalidate" && strings.TrimSpace(p.Needle) != "" {
		idContent = p.InvalidateNeedle() + "\n" + p.Content
	} else if p.Kind == "edit" {
		idContent = strings.ToLower(strings.TrimSpace(p.EditOp)) + "|" + strings.TrimSpace(p.Section) + "|" + p.OldStr + "|" + p.Content
	}
	p.ID = DeterministicID(p.Kind, p.Path, idContent)
	if p.CreatedAt == "" {
		p.CreatedAt = time.Now().Format("2006-01-02")
	}
	p.Status = StatusOpen
	p.ClosedAt, p.Outcome, p.DecisionReason = "", "", ""

	release, lerr := acquireLock(vaultRoot)
	if lerr != nil {
		return p, false, lerr
	}
	defer release()

	if p.BaseHash == "" {
		p.BaseHash = FileHash(target)
	}
	if p.Kind == "edit" {
		rawBytes, rerr := os.ReadFile(target)
		if rerr != nil {
			return p, false, fmt.Errorf("kind=\"edit\" requires an existing note: %w", rerr)
		}
		_, secHash, perr := PlanEdit(string(rawBytes), p)
		if perr != nil {
			return p, false, perr
		}
		if p.SectionHash == "" && secHash != "" {
			p.SectionHash = secHash
		}
	}

	if closedIDs(vaultRoot)[p.ID] {
		return p, false, nil
	}
	all, err := LoadAll(vaultRoot)
	if err != nil {
		return p, false, err
	}
	if prev, ok := all[p.ID]; ok && prev.Status == StatusOpen {
		return prev, false, nil
	}

	supersedes := map[string]bool{}
	for _, id := range p.Supersedes {
		supersedes[strings.TrimSpace(id)] = true
	}
	var uncovered, covered []string
	for id, other := range all {
		if other.Status != StatusOpen || other.Path != p.Path {
			continue
		}
		if supersedes[id] {
			covered = append(covered, id)
		} else {
			uncovered = append(uncovered, id)
		}
	}
	if len(uncovered) > 0 {
		sort.Strings(uncovered)
		return p, false, &OpenOnPathError{Path: p.Path, IDs: uncovered}
	}

	today := time.Now().Format("2006-01-02")
	sort.Strings(covered)
	var closed []Proposal
	for _, id := range covered {
		old := all[id]
		old.Status = StatusRejected
		old.ClosedAt = today
		old.Outcome = "superseded by " + p.ID
		old.DecisionReason = old.Outcome
		all[id] = old
		closed = append(closed, old)
	}
	all[p.ID] = p
	if err := saveAll(vaultRoot, all); err != nil {
		return p, false, err
	}
	for _, old := range closed {
		_ = appendHistory(vaultRoot, old)
	}
	return p, true, nil
}

// OpenOnPath returns the open proposals targeting relPath.
func OpenOnPath(vaultRoot, relPath string) ([]Proposal, error) {
	relPath = filepath.ToSlash(strings.TrimPrefix(relPath, "/"))
	open, err := List(vaultRoot, false)
	if err != nil {
		return nil, err
	}
	var out []Proposal
	for _, p := range open {
		if p.Path == relPath {
			out = append(out, p)
		}
	}
	return out, nil
}

func List(vaultRoot string, includeClosed bool) ([]Proposal, error) {
	all, err := LoadAll(vaultRoot)
	if err != nil {
		return nil, err
	}
	var out []Proposal
	for _, p := range all {
		if !includeClosed && p.Status != "open" {
			continue
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// IsStale reports whether applying p now would act on a different version of
// the note than the one the proposal was written against. Appends are never
// stale. Proposals without BaseHash (made before v1.7.0) are stale for
// update, delete and split, and for create when the file now exists.
func IsStale(vaultRoot string, p Proposal) bool {
	target, err := safeTargetPath(vaultRoot, p.Path)
	if err != nil {
		return true
	}
	current := FileHash(target)
	switch p.Kind {
	case "append", "review", "archive":
		return false
	case "create":
		if p.BaseHash == "" {
			return current != BaseAbsent
		}
		return current != p.BaseHash
	case "edit":
		if current == BaseAbsent {
			return true
		}
		if p.BaseHash != "" && current == p.BaseHash {
			return false
		}
		rawBytes, rerr := os.ReadFile(target)
		if rerr != nil {
			return true
		}
		return !canAutoRebaseEdit(string(rawBytes), p)
	default:
		if p.BaseHash == "" {
			return true
		}
		return current != p.BaseHash
	}
}

// Approve applies the proposal to the target file inside vaultRoot and archives it.
// It returns ErrStale (and leaves the proposal open) when the note changed since
// the proposal was created.
func Approve(vaultRoot, id string) (Proposal, error) {
	return approve(vaultRoot, id, "")
}

func approve(vaultRoot, id, reason string) (Proposal, error) {
	release, err := acquireLock(vaultRoot)
	if err != nil {
		return Proposal{}, err
	}
	defer release()

	all, err := LoadAll(vaultRoot)
	if err != nil {
		return Proposal{}, err
	}
	p, ok := all[id]
	if !ok {
		return Proposal{}, fmt.Errorf("proposal %s not found", id)
	}
	if p.Status != StatusOpen {
		return p, fmt.Errorf("proposal %s is already %s", id, p.Status)
	}
	target, err := safeTargetPath(vaultRoot, p.Path)
	if err != nil {
		return p, err
	}
	if IsStale(vaultRoot, p) {
		return p, fmt.Errorf("proposal %s on %s: %w", id, p.Path, ErrStale)
	}

	outcome := "applied"
	switch p.Kind {
	case "create", "update":
		finalContent, rerr := restorePrivateIfMasked(target, p.Content)
		if rerr != nil {
			return p, rerr
		}
		if err := vault.WriteFileAtomic(target, []byte(finalContent), 0o644); err != nil {
			return p, err
		}
	case "append":
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return p, err
		}
		f, err := os.OpenFile(target, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return p, err
		}
		_, werr := f.WriteString("\n" + strings.TrimSpace(p.Content) + "\n")
		f.Close()
		if werr != nil {
			return p, werr
		}
	case "edit":
		rawBytes, rerr := os.ReadFile(target)
		if rerr != nil {
			return p, rerr
		}
		rebased := p.BaseHash != "" && FileHash(target) != p.BaseHash
		maskedUpdated, _, perr := PlanEdit(string(rawBytes), p)
		if perr != nil {
			return p, perr
		}
		finalContent, rerr := restorePrivateIfMasked(target, maskedUpdated)
		if rerr != nil {
			return p, rerr
		}
		if err := vault.WriteFileAtomic(target, []byte(finalContent), 0o644); err != nil {
			return p, err
		}
		if rebased {
			outcome = "applied (auto-rebased)"
		}
	case "delete":
		if err := vault.ValidateDeletableNotePath(p.Path); err != nil {
			return p, err
		}
		if err := os.Remove(target); err != nil && !errors.Is(err, os.ErrNotExist) {
			return p, err
		}
	case "review", "archive":
		// Informational proposals from memtwig < 1.7.0: nothing to write.
		outcome = "acknowledged (no file change)"
	default:
		fn, ok := appliers[p.Kind]
		if !ok {
			return p, fmt.Errorf("unsupported proposal kind %q for automatic apply", p.Kind)
		}
		if err := fn(vaultRoot, p); err != nil {
			return p, err
		}
	}

	p.Status = StatusApproved
	p.ClosedAt = time.Now().Format("2006-01-02")
	p.Outcome = outcome
	p.DecisionReason = reason
	all[id] = p
	if err := saveAll(vaultRoot, all); err != nil {
		return p, err
	}
	_ = appendHistory(vaultRoot, p)
	return p, nil
}

// Decide approves or rejects an open proposal on behalf of an agent or the
// nightly curator. action is "approve" or "reject"; reason is required for
// reject and recorded in both cases. Approve returns ErrStale when the note
// changed: reject it then, with a reason starting with "stale".
func Decide(vaultRoot, id, action, reason string) (Proposal, error) {
	reason = strings.TrimSpace(reason)
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "approve", "ok", "yes":
		return approve(vaultRoot, id, reason)
	case "reject", "no":
		if reason == "" {
			return Proposal{}, errors.New("reason is required to reject a proposal")
		}
		return Reject(vaultRoot, id, reason)
	default:
		return Proposal{}, fmt.Errorf("unknown action %q: use approve or reject", action)
	}
}

// Expire closes open proposals created more than maxAgeDays days before now
// (or with no valid creation date) with status "expired" and writes them to
// history. maxAgeDays <= 0 disables expiry.
func Expire(vaultRoot string, maxAgeDays int, now time.Time) ([]Proposal, error) {
	if maxAgeDays <= 0 {
		return nil, nil
	}
	release, err := acquireLock(vaultRoot)
	if err != nil {
		return nil, err
	}
	defer release()
	all, err := LoadAll(vaultRoot)
	if err != nil {
		return nil, err
	}
	cutoff := now.AddDate(0, 0, -maxAgeDays).Format("2006-01-02")
	today := now.Format("2006-01-02")
	var expired []Proposal
	for id, p := range all {
		if p.Status != StatusOpen {
			continue
		}
		if _, perr := time.Parse("2006-01-02", p.CreatedAt); perr == nil && p.CreatedAt >= cutoff {
			continue
		}
		p.Status = StatusExpired
		p.ClosedAt = today
		p.Outcome = fmt.Sprintf("expired: open more than %d days without a decision", maxAgeDays)
		p.DecisionReason = p.Outcome
		all[id] = p
		expired = append(expired, p)
	}
	if len(expired) == 0 {
		return nil, nil
	}
	sort.Slice(expired, func(i, j int) bool { return expired[i].ID < expired[j].ID })
	if err := saveAll(vaultRoot, all); err != nil {
		return nil, err
	}
	for _, p := range expired {
		_ = appendHistory(vaultRoot, p)
	}
	return expired, nil
}

// Get returns a single proposal by ID.
func Get(vaultRoot, id string) (Proposal, bool, error) {
	all, err := LoadAll(vaultRoot)
	if err != nil {
		return Proposal{}, false, err
	}
	p, ok := all[id]
	return p, ok, nil
}

// FormatDiff produces a readable unified-style diff preview against the current live file on disk.
func FormatDiff(vaultRoot string, p Proposal) string {
	var sb strings.Builder
	switch p.Kind {
	case "invalidate":
		sb.WriteString(fmt.Sprintf("--- a/%s\n+++ b/%s\n@@ invalidate: move lines matching %q to archive/ @@\n", p.Path, p.Path, p.InvalidateNeedle()))
		if target, serr := safeTargetPath(vaultRoot, p.Path); serr == nil {
			if raw, err := os.ReadFile(target); err == nil {
				masked := maskPrivateBlocks(string(raw))
				needle := strings.ToLower(p.InvalidateNeedle())
				for _, l := range strings.Split(masked, "\n") {
					if needle != "" && strings.Contains(strings.ToLower(l), needle) {
						sb.WriteString("- " + l + "\n")
					}
				}
			}
		}
		if strings.TrimSpace(p.Needle) != "" && strings.TrimSpace(p.Content) != "" {
			for _, l := range strings.Split(strings.TrimRight(p.Content, "\n"), "\n") {
				sb.WriteString("  " + l + "\n")
			}
		}
		return sb.String()
	case "edit":
		sb.WriteString(fmt.Sprintf("--- a/%s\n+++ b/%s\n", p.Path, p.Path))
		target, serr := safeTargetPath(vaultRoot, p.Path)
		if serr != nil {
			sb.WriteString(fmt.Sprintf("@@ invalid path: %s @@\n", serr.Error()))
			return sb.String()
		}
		existingBytes, err := os.ReadFile(target)
		if err != nil {
			sb.WriteString("@@ target file missing @@\n")
			return sb.String()
		}
		maskedExisting := maskPrivateBlocks(string(existingBytes))
		preview, _, perr := PlanEdit(string(existingBytes), p)
		if perr != nil {
			sb.WriteString(fmt.Sprintf("@@ edit conflict (%s): %s @@\n", p.EditOp, perr.Error()))
			return sb.String()
		}
		existingLines := strings.Split(strings.TrimRight(maskedExisting, "\n"), "\n")
		proposedLines := strings.Split(strings.TrimRight(preview, "\n"), "\n")
		sb.WriteString(lineDiff(existingLines, proposedLines, 2))
		return sb.String()
	case "split", "review", "archive":
		// Plan-type proposals: the content describes the change, it is not the new file.
		sb.WriteString(fmt.Sprintf("--- a/%s\n+++ b/%s\n@@ %s plan @@\n", p.Path, p.Path, p.Kind))
		for _, l := range strings.Split(strings.TrimRight(p.Content, "\n"), "\n") {
			sb.WriteString("  " + l + "\n")
		}
		return sb.String()
	}
	target, serr := safeTargetPath(vaultRoot, p.Path)
	if serr != nil {
		return fmt.Sprintf("--- a/%s\n+++ b/%s\n@@ invalid path: %s @@\n", p.Path, p.Path, serr.Error())
	}
	existingBytes, err := os.ReadFile(target)
	maskedExisting := ""
	if err == nil {
		maskedExisting = maskPrivateBlocks(string(existingBytes))
	}
	maskedProposed := maskPrivateBlocks(p.Content)
	if p.Kind == "delete" {
		sb.WriteString(fmt.Sprintf("--- a/%s\n+++ /dev/null\n", p.Path))
		if err != nil {
			sb.WriteString("@@ file already missing @@\n")
			return sb.String()
		}
		existing := strings.Split(strings.TrimRight(maskedExisting, "\n"), "\n")
		sb.WriteString(fmt.Sprintf("@@ -1,%d +0,0 @@\n", len(existing)))
		for _, l := range existing {
			sb.WriteString("- " + l + "\n")
		}
		return sb.String()
	}
	sb.WriteString(fmt.Sprintf("--- a/%s\n+++ b/%s\n", p.Path, p.Path))
	if err != nil {
		sb.WriteString("@@ new file @@\n")
		for _, l := range strings.Split(strings.TrimRight(maskedProposed, "\n"), "\n") {
			sb.WriteString("+ " + l + "\n")
		}
		return sb.String()
	}
	existing := strings.Split(strings.TrimRight(maskedExisting, "\n"), "\n")
	proposed := strings.Split(strings.TrimRight(maskedProposed, "\n"), "\n")
	switch p.Kind {
	case "append":
		start := len(existing) - 3
		if start < 0 {
			start = 0
		}
		sb.WriteString(fmt.Sprintf("@@ append after line %d @@\n", len(existing)))
		for _, l := range existing[start:] {
			sb.WriteString("  " + l + "\n")
		}
		for _, l := range proposed {
			sb.WriteString("+ " + l + "\n")
		}
	default:
		sb.WriteString(lineDiff(existing, proposed, 2))
	}
	return sb.String()
}

// lineDiff renders a unified-style diff of a and b with ctx lines of context,
// based on a longest-common-subsequence table (notes are small).
func lineDiff(a, b []string, ctx int) string {
	n, m := len(a), len(b)
	// Bound the quadratic LCS table for large notes served over HTTP.
	// Keep every line visible even when we cannot compute minimal hunks.
	if n+1 > 2_000_000/(m+1) {
		var out strings.Builder
		fmt.Fprintf(&out, "@@ -1,%d +1,%d @@\n", n, m)
		for _, line := range a {
			out.WriteString("- " + line + "\n")
		}
		for _, line := range b {
			out.WriteString("+ " + line + "\n")
		}
		return out.String()
	}
	lcs := make([][]int, n+1)
	for i := range lcs {
		lcs[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else if lcs[i+1][j] >= lcs[i][j+1] {
				lcs[i][j] = lcs[i+1][j]
			} else {
				lcs[i][j] = lcs[i][j+1]
			}
		}
	}
	type op struct {
		kind byte // ' ', '-', '+'
		text string
		ai   int // line number in a (1-based) for context and deletions
	}
	var ops []op
	i, j := 0, 0
	for i < n || j < m {
		switch {
		case i < n && j < m && a[i] == b[j]:
			ops = append(ops, op{' ', a[i], i + 1})
			i++
			j++
		case j < m && (i == n || lcs[i][j+1] >= lcs[i+1][j]):
			ops = append(ops, op{'+', b[j], i})
			j++
		default:
			ops = append(ops, op{'-', a[i], i + 1})
			i++
		}
	}
	keep := make([]bool, len(ops))
	changed := false
	for k, o := range ops {
		if o.kind == ' ' {
			continue
		}
		changed = true
		for d := k - ctx; d <= k+ctx; d++ {
			if d >= 0 && d < len(ops) {
				keep[d] = true
			}
		}
	}
	if !changed {
		return "@@ no changes @@\n"
	}
	var sb strings.Builder
	inHunk := false
	for k, o := range ops {
		if !keep[k] {
			inHunk = false
			continue
		}
		if !inHunk {
			sb.WriteString(fmt.Sprintf("@@ line %d @@\n", o.ai))
			inHunk = true
		}
		sb.WriteString(string(o.kind) + " " + o.text + "\n")
	}
	return sb.String()
}

// Reject marks a proposal rejected and writes it to append-only history so it never reopens
// (unless the reason starts with "stale", which allows a fresh proposal on the current note).
func Reject(vaultRoot, id, reason string) (Proposal, error) {
	release, err := acquireLock(vaultRoot)
	if err != nil {
		return Proposal{}, err
	}
	defer release()
	all, err := LoadAll(vaultRoot)
	if err != nil {
		return Proposal{}, err
	}
	p, ok := all[id]
	if !ok {
		return Proposal{}, fmt.Errorf("proposal %s not found", id)
	}
	if p.Status != StatusOpen {
		return p, fmt.Errorf("proposal %s is already %s", id, p.Status)
	}
	stale := IsStale(vaultRoot, p)
	p.Status = StatusRejected
	p.ClosedAt = time.Now().Format("2006-01-02")
	p.Outcome = reason
	p.DecisionReason = reason
	if stale && !strings.HasPrefix(strings.ToLower(strings.TrimSpace(reason)), "stale") {
		// Rejected without being judged against the current note: mark the
		// outcome stale so the same change can be proposed again (closedIDs).
		p.Outcome = "stale: " + reason
	}
	all[id] = p
	if err := saveAll(vaultRoot, all); err != nil {
		return p, err
	}
	_ = appendHistory(vaultRoot, p)
	return p, nil
}
