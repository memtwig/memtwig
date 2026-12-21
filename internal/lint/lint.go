package lint

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/split"
	"github.com/memtwig/memtwig/internal/vault"
)

type Issue struct {
	Severity string `json:"severity"` // error | warning
	Vault    string `json:"vault"`
	Path     string `json:"path"`
	Code     string `json:"code"`
	Message  string `json:"message"`
}

type Report struct {
	VaultName string  `json:"vault"`
	Checked   int     `json:"checked"`
	Errors    int     `json:"errors"`
	Warnings  int     `json:"warnings"`
	Issues    []Issue `json:"issues"`
}

type CheckOptions struct {
	MaxNoteBytes int
	ScanEnvFiles []string
	// OversizeExempt adds glob patterns excluded from oversize_note warnings
	// (decision logs and archive folders are always exempt).
	OversizeExempt []string
}

var (
	secretPatterns = []struct {
		name string
		re   *regexp.Regexp
	}{
		{"openai_key", regexp.MustCompile(`\bsk-(?:ant-|proj-)?[A-Za-z0-9_-]{20,}\b`)},
		{"anthropic_key", regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{20,}\b`)},
		{"github_token", regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9_]{20,}\b`)},
		{"github_pat", regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{25,}\b`)},
		{"aws_access_key", regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)},
		{"slack_token", regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}\b`)},
		{"stripe_key", regexp.MustCompile(`\b(?:sk|rk|pk)_(?:live|test)_[A-Za-z0-9]{10,}\b`)},
		{"google_key", regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`)},
		{"jwt", regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\b`)},
		{"bearer_token", regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9_\-\.=]{24,}`)},
		{"secret_assignment", regexp.MustCompile(`(?i)\b(?:password|passwd|secret|token|api[_-]?key)\b\s*[:=]\s*["']?[A-Za-z0-9_\-/+=]{12,}`)},
		{"url_with_creds", regexp.MustCompile(`\b[A-Za-z][A-Za-z0-9+.\-]*://[^/\s:@]+:[^/\s@]+@`)},
		{"private_key", regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)},
	}

	reConflictMarker = regexp.MustCompile(`(?m)^(?:<<<<<<< |>>>>>>> |=======\r?$)`)
	reIndexLink      = regexp.MustCompile(`\]\(([^)]+\.md)\)`)
)

// CheckVault runs deterministic hygiene and secret checks on a vault.
func CheckVault(vaultName, root string, maxNoteBytes int) (Report, error) {
	return CheckVaultWithOptions(vaultName, root, CheckOptions{MaxNoteBytes: maxNoteBytes})
}

// CheckVaultWithOptions runs hygiene, secret regex, env literal secret, and merge-conflict checks on a vault.
func CheckVaultWithOptions(vaultName, root string, opts CheckOptions) (Report, error) {
	maxNoteBytes := opts.MaxNoteBytes
	if maxNoteBytes <= 0 {
		maxNoteBytes = 8192
	}
	rep := Report{VaultName: vaultName}
	notes, err := vault.WalkNotes(vaultName, root)
	if err != nil {
		return rep, err
	}
	literals := config.ExtractSecretLiterals(opts.ScanEnvFiles)
	today := time.Now().Format("2006-01-02")

	add := func(sev, rel, code, msg string) {
		rep.Issues = append(rep.Issues, Issue{
			Severity: sev,
			Vault:    vaultName,
			Path:     rel,
			Code:     code,
			Message:  msg,
		})
		if sev == "error" {
			rep.Errors++
		} else {
			rep.Warnings++
		}
	}

	scanSecretsAndConflicts := func(rel, raw string) {
		if !utf8.ValidString(raw) {
			add("error", rel, "invalid_utf8", "file is not valid UTF-8")
		}
		for _, sp := range secretPatterns {
			if sp.re.MatchString(raw) {
				add("error", rel, "secret_detected", fmt.Sprintf("potential secret matched (%s)", sp.name))
			}
		}
		for _, lit := range literals {
			if strings.Contains(raw, lit) {
				add("error", rel, "secret_literal", "literal secret value from configured env file detected (value hidden)")
				break
			}
		}
		if reConflictMarker.MatchString(raw) {
			add("error", rel, "merge_conflict", "unresolved git merge conflict marker found")
		}
	}

	for _, n := range notes {
		rep.Checked++
		scanSecretsAndConflicts(n.RelPath, n.Raw)
		if n.Updated != "" && n.Updated > today {
			add("error", n.RelPath, "future_date", fmt.Sprintf("updated date %s is in the future", n.Updated))
		}
		if int(n.SizeBytes) > maxNoteBytes && !split.IsExempt(n.RelPath, opts.OversizeExempt) {
			add("warning", n.RelPath, "oversize_note", fmt.Sprintf("size %d bytes exceeds %d bytes cap (run memtwig split %s)", n.SizeBytes, maxNoteBytes, n.RelPath))
		}
		if n.Updated == "" && !vault.IsDecisionLog(n.RelPath) {
			add("warning", n.RelPath, "missing_updated", "missing updated/Aggiornato date in header")
		}
	}

	// Scan archived Markdown files for secrets and conflict markers without emitting oversize/date warnings.
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if name == ".git" || name == ".curator" || name == "private" || name == "bin" || name == "node_modules" {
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
		wrapped := "/" + rel
		if !strings.Contains(wrapped, "/archive/") && !strings.Contains(wrapped, "/archivio/") {
			return nil
		}
		if raw, err := os.ReadFile(p); err == nil {
			scanSecretsAndConflicts(rel, string(raw))
		}
		return nil
	})

	// Scan episodic logs (<vault>/.episodes/*.jsonl): a secret that slipped
	// into an episode/summary must still fail `memtwig check` (and block any
	// sync push) instead of riding along in git. Only episode/summary record
	// text is scanned; .lock and other files are ignored.
	if epDir := filepath.Join(root, ".episodes"); true {
		if entries, err := os.ReadDir(epDir); err == nil {
			for _, e := range entries {
				if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
					continue
				}
				rel := ".episodes/" + e.Name()
				f, err := os.Open(filepath.Join(epDir, e.Name()))
				if err != nil {
					continue
				}
				sc := bufio.NewScanner(f)
				sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
				for sc.Scan() {
					line := strings.TrimSpace(sc.Text())
					if line == "" {
						continue
					}
					var rec struct {
						Type    string `json:"type"`
						Text    string `json:"text"`
						Summary string `json:"summary"`
					}
					if err := json.Unmarshal([]byte(line), &rec); err != nil {
						// Unparseable line: scan the raw line so a secret hiding in
						// corrupt JSONL still fails the check.
						scanSecretsAndConflicts(rel, line)
						continue
					}
					switch rec.Type {
					case "episode":
						scanSecretsAndConflicts(rel, rec.Text)
					case "summary":
						scanSecretsAndConflicts(rel, rec.Summary)
					}
				}
				_ = f.Close()
			}
		}
	}

	// Check broken links in index.md if present
	indexPath := filepath.Join(root, "index.md")
	if data, err := os.ReadFile(indexPath); err == nil {
		matches := reIndexLink.FindAllStringSubmatch(string(data), -1)
		seen := map[string]int{}
		for _, m := range matches {
			target := m[1]
			if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") {
				continue
			}
			seen[target]++
			full := filepath.Join(root, filepath.FromSlash(target))
			if _, err := os.Stat(full); err != nil {
				add("error", "index.md", "broken_link", fmt.Sprintf("broken link to %s", target))
			}
		}
		for target, count := range seen {
			if count > 1 {
				add("warning", "index.md", "duplicate_link", fmt.Sprintf("duplicate link to %s (%dx)", target, count))
			}
		}
	}

	return rep, nil
}

// RedactedSecretPlaceholder replaces secret tokens removed by RedactSecrets.
const RedactedSecretPlaceholder = "[REDACTED_SECRET]"

// SecretFinding describes a potential secret detected by ScanSecrets. It never
// carries the matched value, so it is safe to echo back to clients and logs.
type SecretFinding struct {
	Kind  string `json:"kind"`
	Line  int    `json:"line"`
	Count int    `json:"count"`
}

var (
	// rePEMBlock matches a whole PEM private key block (header through footer) for redaction;
	// an unterminated block is redacted to end of input.
	rePEMBlock = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----(?:.*?-----END [A-Z0-9 ]*PRIVATE KEY-----|.*\z)`)
	// Value-only redaction for patterns whose prefix is useful context.
	reSecretAssignValue = regexp.MustCompile(`(?i)(\b(?:password|passwd|secret|token|api[_-]?key)\b\s*[:=]\s*["']?)[A-Za-z0-9_\-/+=]{12,}`)
	reBearerValue       = regexp.MustCompile(`(?i)(\bbearer\s+)[A-Za-z0-9_\-\.=]{24,}`)
	reURLCredsValue     = regexp.MustCompile(`(\b[A-Za-z][A-Za-z0-9+.\-]*://)[^/\s:@]+:[^/\s@]+@`)
	// reCredentialAssignLoose is redaction-only (never a write-rejection trigger): any
	// value assigned to a credential-like key, even short ones such as "pwd: hunter2".
	reCredentialAssignLoose = regexp.MustCompile(`(?i)(\b(?:password|passwd|pwd|passphrase|secret|client[_-]?secret|api[_-]?key|access[_-]?token|auth[_-]?token|refresh[_-]?token|token)\s*[:=]\s*)("[^"]+"|'[^']+'|[^\s"']+)`)

	rePrivateBlock     = regexp.MustCompile(`(?is)<\s*private\b[^>]*>.*?<\s*/\s*private\s*>`)
	rePrivateUnclosed  = regexp.MustCompile(`(?is)<\s*private\b[^>]*>.*\z`)
	reInvisibleUnicode = regexp.MustCompile(`[\x{200B}-\x{200F}\x{202A}-\x{202E}\x{2060}-\x{206F}\x{FEFF}]`)
)

// ScanSecrets reports every secret pattern (and configured env literal) found in raw,
// with the 1-based line of the first match. Findings never include the secret value.
func ScanSecrets(raw string, envLiterals []string) []SecretFinding {
	var out []SecretFinding
	lineOf := func(offset int) int { return strings.Count(raw[:offset], "\n") + 1 }
	for _, sp := range secretPatterns {
		locs := sp.re.FindAllStringIndex(raw, -1)
		if len(locs) == 0 {
			continue
		}
		out = append(out, SecretFinding{Kind: sp.name, Line: lineOf(locs[0][0]), Count: len(locs)})
	}
	for _, lit := range envLiterals {
		if lit == "" {
			continue
		}
		if idx := strings.Index(raw, lit); idx >= 0 {
			out = append(out, SecretFinding{Kind: "env_literal", Line: lineOf(idx), Count: strings.Count(raw, lit)})
		}
	}
	return out
}

// SecretFindingKinds returns the distinct finding kinds, in order, for error messages.
func SecretFindingKinds(findings []SecretFinding) []string {
	seen := map[string]bool{}
	var kinds []string
	for _, f := range findings {
		if !seen[f.Kind] {
			seen[f.Kind] = true
			kinds = append(kinds, f.Kind)
		}
	}
	return kinds
}

// SecretRejectionMessage is a client-safe explanation naming finding kinds and lines
// (never the secret value) for writes rejected by the write-time secret scanner.
func SecretRejectionMessage(findings []SecretFinding) string {
	parts := make([]string, 0, len(findings))
	for _, f := range findings {
		parts = append(parts, fmt.Sprintf("%s (line %d)", f.Kind, f.Line))
	}
	return "write rejected: content contains potential secret(s): " + strings.Join(parts, ", ") +
		". Remove the value (store it in a secret manager and reference it by name) and retry."
}

// RedactSecrets replaces every secret token matched by the shared secret patterns with
// [REDACTED_SECRET], keeping harmless context such as "password=" or "Bearer ". It also
// redacts any value assigned to a credential-like key (redaction is cheap to over-apply;
// ScanSecrets stays strict because it rejects writes).
func RedactSecrets(raw string) (string, int) {
	count := 0
	repl := func(in string, re *regexp.Regexp, keepPrefix bool) string {
		return re.ReplaceAllStringFunc(in, func(m string) string {
			count++
			if keepPrefix {
				if sub := re.FindStringSubmatch(m); len(sub) > 1 {
					return sub[1] + RedactedSecretPlaceholder
				}
			}
			return RedactedSecretPlaceholder
		})
	}
	out := repl(raw, rePEMBlock, false)
	out = repl(out, reSecretAssignValue, true)
	out = repl(out, reBearerValue, true)
	out = repl(out, reURLCredsValue, true)
	out = reCredentialAssignLoose.ReplaceAllStringFunc(out, func(m string) string {
		sub := reCredentialAssignLoose.FindStringSubmatch(m)
		if strings.Contains(sub[2], RedactedSecretPlaceholder) {
			return m
		}
		count++
		return sub[1] + RedactedSecretPlaceholder
	})
	for _, sp := range secretPatterns {
		switch sp.name {
		case "secret_assignment", "bearer_token", "url_with_creds", "private_key":
			continue // handled above with context-preserving or whole-block regexes
		}
		out = repl(out, sp.re, false)
	}
	return out, count
}

// ReplacePrivateBlocks replaces every <private>...</private> block (case-insensitive,
// multiline, non-greedy) with repl. An unclosed trailing <private> hides everything to EOF.
func ReplacePrivateBlocks(raw, repl string) string {
	if !strings.Contains(strings.ToLower(raw), "private") {
		return raw
	}
	out := rePrivateBlock.ReplaceAllLiteralString(raw, repl)
	return rePrivateUnclosed.ReplaceAllLiteralString(out, repl)
}

// StripPrivateBlocks removes every <private>...</private> block from raw.
func StripPrivateBlocks(raw string) string {
	return ReplacePrivateBlocks(raw, "")
}

// BlankPrivateBlocks removes every <private>...</private> block from raw but keeps the
// newlines it spanned, so line numbers of the surrounding text stay stable (index-time
// stripping: chunk line_start/line_end must still point at the real file lines).
func BlankPrivateBlocks(raw string) string {
	return MaskPrivateBlocksKeepLines(raw, "")
}

// MaskPrivateBlocksKeepLines replaces every <private> block with placeholder followed by
// the newlines the block spanned, so line-addressed views (outline, sections) stay exact.
func MaskPrivateBlocksKeepLines(raw, placeholder string) string {
	if !strings.Contains(strings.ToLower(raw), "private") {
		return raw
	}
	keepNewlines := func(m string) string { return placeholder + strings.Repeat("\n", strings.Count(m, "\n")) }
	out := rePrivateBlock.ReplaceAllStringFunc(raw, keepNewlines)
	return rePrivateUnclosed.ReplaceAllStringFunc(out, keepNewlines)
}

// PrivateBlocks returns the <private> blocks of raw in order (an unclosed trailing block
// runs to EOF).
func PrivateBlocks(raw string) []string {
	if !strings.Contains(strings.ToLower(raw), "private") {
		return nil
	}
	blocks := rePrivateBlock.FindAllString(raw, -1)
	rest := rePrivateBlock.ReplaceAllLiteralString(raw, "")
	if tail := rePrivateUnclosed.FindString(rest); tail != "" {
		blocks = append(blocks, tail)
	}
	return blocks
}

// StripInvisibleUnicode removes zero-width, bidi-override, and other invisible format
// characters (U+200B-200F, U+202A-202E, U+2060-206F, U+FEFF) used to smuggle instructions.
func StripInvisibleUnicode(s string) string {
	return reInvisibleUnicode.ReplaceAllString(s, "")
}

// WrapUntrustedData wraps content in <tag attrs>...</tag> after stripping invisible
// Unicode and neutralizing any embedded opening or closing <tag> (case-insensitive,
// whitespace-tolerant), so the data can never break out of its boundary.
func WrapUntrustedData(tag, attrs, content string) string {
	tag = strings.TrimSpace(tag)
	clean := StripInvisibleUnicode(content)
	if tag != "" {
		reTag := regexp.MustCompile(`(?i)<(\s*/?\s*)(` + regexp.QuoteMeta(tag) + `)`)
		clean = reTag.ReplaceAllString(clean, "&lt;${1}${2}")
	}
	open := "<" + tag
	if a := strings.TrimSpace(attrs); a != "" {
		open += " " + a
	}
	return open + ">\n" + strings.TrimRight(clean, "\n") + "\n</" + tag + ">"
}

// UntrustedAttr formats key="value" for WrapUntrustedData with quotes and angle brackets escaped.
func UntrustedAttr(key, value string) string {
	r := strings.NewReplacer(`&`, "&amp;", `"`, "&quot;", `<`, "&lt;", `>`, "&gt;", "\n", " ", "\r", " ")
	return key + `="` + r.Replace(StripInvisibleUnicode(value)) + `"`
}

var reOrphanPrivateClose = regexp.MustCompile(`(?is)\A.*<\s*/\s*private\s*>`)

// RedactPrivateSnippet removes private content from a search/recall snippet taken from
// a note whose full text is fullRaw. Complete and dangling <private> fragments are
// stripped; when the snippet still overlaps text that lives inside a private block of
// fullRaw (a chunk cut from the middle of a block), the overlapping lines are dropped.
func RedactPrivateSnippet(snippet, fullRaw string) string {
	out := StripPrivateBlocks(snippet)
	if reOrphanPrivateClose.MatchString(out) {
		out = reOrphanPrivateClose.ReplaceAllLiteralString(out, "")
	}
	blocks := PrivateBlocks(fullRaw)
	if len(blocks) == 0 {
		return out
	}
	var kept []string
	for _, line := range strings.Split(out, "\n") {
		t := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(line), "…"))
		hidden := false
		if len(t) >= 4 {
			for _, b := range blocks {
				if strings.Contains(b, t) {
					hidden = true
					break
				}
			}
		} else if len(t) > 0 {
			for _, b := range blocks {
				for _, bl := range strings.Split(b, "\n") {
					if strings.TrimSpace(bl) == t {
						hidden = true
						break
					}
				}
				if hidden {
					break
				}
			}
		}
		if !hidden {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n")
}
