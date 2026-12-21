package proposal

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"time"
)

var (
	reEditHeading    = regexp.MustCompile(`^(#{1,6})\s+(.+?)\s*#*\s*$`)
	reEditHeaderKV   = regexp.MustCompile(`^[\p{L}_][\p{L}\p{N}_ -]{0,40}:\s*\S`)
	reEditDateBullet = regexp.MustCompile(`^\[\d{4}-\d{2}-\d{2}`)
	reEditUpdatedHdr = regexp.MustCompile(`(?i)^(aggiornato|updated|last[_ -]updated)\s*:\s*\d{4}-\d{2}-\d{2}\s*$`)
	reEditPrivateTag = regexp.MustCompile(`(?i)<\s*private\b`)
)

type editSection struct {
	level      int
	title      string
	path       string
	start, end int // 1-indexed inclusive
}

func editSplitLines(s string) []string {
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return []string{}
	}
	return strings.Split(s, "\n")
}

func editFenceMarker(t string) (byte, int) {
	if len(t) < 3 || (t[0] != '`' && t[0] != '~') {
		return 0, 0
	}
	ch := t[0]
	n := 0
	for n < len(t) && t[n] == ch {
		n++
	}
	return ch, n
}

func parseEditSections(lines []string) []editSection {
	var secs []editSection
	type entry struct {
		level int
		title string
	}
	var stack []entry
	var fenceChar byte
	fenceLen := 0
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if fenceLen == 0 {
			if ch, n := editFenceMarker(t); n >= 3 {
				fenceChar, fenceLen = ch, n
				continue
			}
		} else {
			if ch, n := editFenceMarker(t); ch == fenceChar && n >= fenceLen && strings.TrimSpace(t[n:]) == "" {
				fenceChar, fenceLen = 0, 0
			}
			continue
		}
		if m := reEditHeading.FindStringSubmatch(l); m != nil {
			lvl := len(m[1])
			title := strings.TrimSpace(m[2])
			for len(stack) > 0 && stack[len(stack)-1].level >= lvl {
				stack = stack[:len(stack)-1]
			}
			stack = append(stack, entry{level: lvl, title: title})
			parts := make([]string, len(stack))
			for k, e := range stack {
				parts[k] = e.title
			}
			secs = append(secs, editSection{level: lvl, title: title, path: strings.Join(parts, " > "), start: i + 1})
		}
	}
	for i := range secs {
		end := len(lines)
		for j := i + 1; j < len(secs); j++ {
			if secs[j].level <= secs[i].level {
				end = secs[j].start - 1
				break
			}
		}
		for end > secs[i].start && strings.TrimSpace(lines[end-1]) == "" {
			end--
		}
		secs[i].end = end
	}
	return secs
}

func editSlug(s string) string {
	var sb strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r > 127 && r != '·':
			sb.WriteRune(r)
			dash = false
		default:
			if !dash && sb.Len() > 0 {
				sb.WriteByte('-')
				dash = true
			}
		}
	}
	return strings.Trim(sb.String(), "-")
}

func findEditSection(secs []editSection, q string) (editSection, error) {
	if strings.Contains(q, ">") {
		rawParts := strings.Split(q, ">")
		parts := make([]string, 0, len(rawParts))
		slugParts := make([]string, 0, len(rawParts))
		for _, p := range rawParts {
			tp := strings.ToLower(strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(p), "#")))
			if tp != "" {
				parts = append(parts, tp)
				slugParts = append(slugParts, editSlug(tp))
			}
		}
		if len(parts) >= 2 {
			matchSuffix := func(secParts, want []string, useSlug bool) bool {
				if len(secParts) < len(want) {
					return false
				}
				off := len(secParts) - len(want)
				for i, w := range want {
					got := strings.ToLower(strings.TrimSpace(secParts[off+i]))
					if useSlug {
						if editSlug(got) != w {
							return false
						}
					} else if got != w {
						return false
					}
				}
				return true
			}
			var exact, slugged []editSection
			for _, s := range secs {
				sp := strings.Split(s.path, " > ")
				if matchSuffix(sp, parts, false) {
					exact = append(exact, s)
				} else if matchSuffix(sp, slugParts, true) {
					slugged = append(slugged, s)
				}
			}
			hits := exact
			if len(hits) == 0 {
				hits = slugged
			}
			if len(hits) == 1 {
				return hits[0], nil
			}
			if len(hits) > 1 {
				names := make([]string, len(hits))
				for i, h := range hits {
					names[i] = fmt.Sprintf("%q (line %d)", h.path, h.start)
				}
				return editSection{}, fmt.Errorf("section %q is ambiguous: %s", q, strings.Join(names, ", "))
			}
		}
	}

	q = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(q), "#"))
	lq, sq := strings.ToLower(q), editSlug(q)
	if lq == "" {
		return editSection{}, fmt.Errorf("section is required")
	}
	check := func(hits []editSection) (editSection, bool, error) {
		if len(hits) == 1 {
			return hits[0], true, nil
		}
		if len(hits) > 1 {
			names := make([]string, len(hits))
			for i, h := range hits {
				names[i] = fmt.Sprintf("%q (line %d)", h.path, h.start)
			}
			return editSection{}, true, fmt.Errorf("section %q is ambiguous (use \"Parent > Child\"): %s", q, strings.Join(names, ", "))
		}
		return editSection{}, false, nil
	}
	var exact []editSection
	for _, s := range secs {
		if strings.ToLower(s.title) == lq {
			exact = append(exact, s)
		}
	}
	if sec, done, err := check(exact); done {
		return sec, err
	}
	var slugged []editSection
	for _, s := range secs {
		if sq != "" && editSlug(s.title) == sq {
			slugged = append(slugged, s)
		}
	}
	if sec, done, err := check(slugged); done {
		return sec, err
	}
	var sub []editSection
	for _, s := range secs {
		if strings.Contains(strings.ToLower(s.title), lq) || (sq != "" && strings.Contains(editSlug(s.title), sq)) {
			sub = append(sub, s)
		}
	}
	if sec, done, err := check(sub); done {
		return sec, err
	}
	titles := make([]string, 0, len(secs))
	for _, s := range secs {
		titles = append(titles, s.path)
	}
	return editSection{}, fmt.Errorf("section %q not found (headings: %s)", q, strings.Join(titles, " | "))
}

func hashSectionLines(lines []string, sec editSection) string {
	chunk := strings.Join(lines[sec.start-1:sec.end], "\n")
	sum := sha256.Sum256([]byte(chunk))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func editTopHeaderEnd(lines []string) int {
	if len(lines) == 0 {
		return 0
	}
	if strings.TrimSpace(lines[0]) == "---" {
		for i := 1; i < len(lines) && i < 60; i++ {
			if strings.TrimSpace(lines[i]) == "---" {
				return i + 1
			}
		}
	}
	end := 0
	for i, l := range lines {
		if i >= 16 {
			break
		}
		t := strings.TrimSpace(l)
		if t == "" {
			if end > 0 {
				break
			}
			continue
		}
		if reEditHeading.MatchString(l) {
			if end > 0 {
				break
			}
			continue
		}
		if reEditHeaderKV.MatchString(t) && !strings.HasPrefix(t, "- ") {
			end = i + 1
			continue
		}
		break
	}
	return end
}

func editBumpUpdatedHeader(text string) string {
	lines := strings.SplitAfter(text, "\n")
	end := editTopHeaderEnd(editSplitLines(text))
	today := time.Now().Format("2006-01-02")
	for i := 0; i < end && i < len(lines); i++ {
		l := strings.TrimRight(lines[i], "\n")
		if m := reEditUpdatedHdr.FindStringSubmatch(strings.TrimSpace(l)); m != nil {
			nl := strings.TrimPrefix(lines[i], l)
			lines[i] = m[1] + ": " + today + nl
			break
		}
	}
	return strings.Join(lines, "")
}

// PlanEdit applies a surgical kind="edit" proposal to raw note text (masking
// <private> blocks first so private content is never inspected or altered).
// It returns the resulting masked Markdown, the hash of the targeted section
// (empty for str_replace or whole-note append_bullet), or an error if the edit
// cannot be applied cleanly.
func PlanEdit(raw string, p Proposal) (maskedUpdated string, secHash string, err error) {
	if reEditPrivateTag.MatchString(p.Content) {
		return "", "", fmt.Errorf("edit proposal cannot add <private> blocks")
	}
	masked := maskPrivateBlocks(raw)
	op := strings.ToLower(strings.TrimSpace(p.EditOp))
	if op == "" {
		return "", "", fmt.Errorf("kind=\"edit\" requires edit_op (str_replace, append_bullet, or replace_section)")
	}
	var updated string
	switch op {
	case "str_replace":
		if p.OldStr == "" {
			return "", "", fmt.Errorf("str_replace requires old_str")
		}
		switch n := strings.Count(masked, p.OldStr); n {
		case 0:
			return "", "", fmt.Errorf("old_str not found in current note")
		case 1:
			updated = strings.Replace(masked, p.OldStr, p.Content, 1)
		default:
			return "", "", fmt.Errorf("old_str matches %d times in current note (must be unique)", n)
		}
	case "append_bullet":
		b := strings.TrimSpace(p.Content)
		if b == "" {
			return "", "", fmt.Errorf("append_bullet requires bullet content")
		}
		b = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(b, "- "), "* "))
		if !reEditDateBullet.MatchString(b) {
			src := strings.TrimSpace(p.Author)
			if src == "" {
				src = "agent"
			}
			b = fmt.Sprintf("[%s · %s] %s", time.Now().Format("2006-01-02"), src, b)
		}
		b = "- " + strings.ReplaceAll(b, "\n", " ")
		trailingNL := strings.HasSuffix(masked, "\n")
		lines := editSplitLines(masked)
		if strings.TrimSpace(p.Section) == "" {
			end := len(lines)
			for end > 0 && strings.TrimSpace(lines[end-1]) == "" {
				end--
			}
			out := append(append([]string{}, lines[:end]...), b)
			updated = strings.Join(out, "\n") + "\n"
		} else {
			secs := parseEditSections(lines)
			sec, ferr := findEditSection(secs, p.Section)
			if ferr != nil {
				return "", "", ferr
			}
			secHash = hashSectionLines(lines, sec)
			insertAt := sec.end
			for _, s := range secs {
				if s.start > sec.start && s.start <= sec.end {
					insertAt = s.start - 1
					for insertAt > sec.start && strings.TrimSpace(lines[insertAt-1]) == "" {
						insertAt--
					}
					break
				}
			}
			out := make([]string, 0, len(lines)+1)
			out = append(out, lines[:insertAt]...)
			out = append(out, b)
			out = append(out, lines[insertAt:]...)
			res := strings.Join(out, "\n")
			if trailingNL || insertAt == len(lines) {
				res += "\n"
			}
			updated = res
		}
	case "replace_section":
		if strings.TrimSpace(p.Section) == "" {
			return "", "", fmt.Errorf("replace_section requires section")
		}
		trailingNL := strings.HasSuffix(masked, "\n")
		lines := editSplitLines(masked)
		secs := parseEditSections(lines)
		sec, ferr := findEditSection(secs, p.Section)
		if ferr != nil {
			return "", "", ferr
		}
		secHash = hashSectionLines(lines, sec)
		body := strings.Trim(p.Content, "\n")
		if bl := editSplitLines(body); len(bl) > 0 && strings.TrimSpace(bl[0]) == strings.TrimSpace(lines[sec.start-1]) {
			body = strings.Trim(strings.Join(bl[1:], "\n"), "\n")
		}
		out := make([]string, 0, len(lines))
		out = append(out, lines[:sec.start]...)
		if body != "" {
			out = append(out, editSplitLines(body)...)
		}
		rest := lines[sec.end:]
		if len(rest) > 0 && strings.TrimSpace(rest[0]) != "" {
			out = append(out, "")
		}
		out = append(out, rest...)
		res := strings.Join(out, "\n")
		if trailingNL {
			res += "\n"
		}
		updated = res
	default:
		return "", "", fmt.Errorf("unknown edit_op %q (use str_replace, append_bullet, or replace_section)", p.EditOp)
	}
	if updated == masked {
		return masked, secHash, nil
	}
	updated = editBumpUpdatedHeader(updated)
	return updated, secHash, nil
}

// canAutoRebaseEdit checks whether a kind="edit" proposal can be cleanly
// auto-rebased onto raw even though the whole file changed since BaseHash.
func canAutoRebaseEdit(raw string, p Proposal) bool {
	op := strings.ToLower(strings.TrimSpace(p.EditOp))
	masked := maskPrivateBlocks(raw)
	switch op {
	case "str_replace":
		return p.OldStr != "" && strings.Count(masked, p.OldStr) == 1
	case "append_bullet":
		if strings.TrimSpace(p.Section) == "" {
			return true
		}
		_, err := findEditSection(parseEditSections(editSplitLines(masked)), p.Section)
		return err == nil
	case "replace_section":
		if strings.TrimSpace(p.Section) == "" {
			return false
		}
		lines := editSplitLines(masked)
		sec, err := findEditSection(parseEditSections(lines), p.Section)
		if err != nil {
			return false
		}
		// Auto-rebase succeeds only if the targeted section itself is untouched
		// (human edited a different section).
		if p.SectionHash != "" {
			return hashSectionLines(lines, sec) == p.SectionHash
		}
		return false
	default:
		return false
	}
}
