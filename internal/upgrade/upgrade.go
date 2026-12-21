//go:generate go run ./gen

// Package upgrade reports the manual actions that follow a memtwig update and
// checks them against the live state of the active vaults. The notes text is
// compiled from docs/upgrade.md, so it also works without network access.
package upgrade

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/proposal"
	"github.com/memtwig/memtwig/internal/scope"
	"github.com/memtwig/memtwig/internal/split"
	"github.com/memtwig/memtwig/internal/vault"
)

// RoutineRevision is the revision marker at the top of the nightly routine.
const RoutineRevision = "v3"

// DocAction is one action parsed from docs/upgrade.md.
type DocAction struct {
	ID       string
	Since    string
	Title    string
	Command  string
	Check    string // routine | proposals | oversize | index
	Revision string
	Body     string
}

// VaultState is the checked state of one vault.
type VaultState struct {
	Vault              string   `json:"vault"`
	OpenProposals      int      `json:"open_proposals"`
	ExpirableProposals int      `json:"expirable_proposals"`
	OversizeNotes      []string `json:"oversize_notes,omitempty"`
	IndexStale         bool     `json:"index_stale"`
}

// Action is one upgrade action with the result of its state check.
type Action struct {
	ID       string `json:"id"`
	Since    string `json:"since"`
	Title    string `json:"title"`
	Command  string `json:"command"`
	Check    string `json:"check"`
	Needed   bool   `json:"needed"`
	Advisory bool   `json:"advisory,omitempty"`
	Count    int    `json:"count,omitempty"`
	Detail   string `json:"detail,omitempty"`
	Body     string `json:"body,omitempty"`
}

// Report is the result of an upgrade check.
type Report struct {
	Version            string       `json:"version"`
	RoutineRevision    string       `json:"routine_revision"`
	Vaults             []VaultState `json:"vaults"`
	Actions            []Action     `json:"actions"`
	OpenProposals      int          `json:"open_proposals"`
	ExpirableProposals int          `json:"expirable_proposals"`
	OversizeNotes      int          `json:"oversize_notes"`
	StaleIndexes       int          `json:"stale_indexes"`
	Pending            int          `json:"pending"`
}

var (
	reVersion = regexp.MustCompile(`^##\s+(\d+\.\d+\.\d+)\s*$`)
	reAction  = regexp.MustCompile(`^###\s+([a-z0-9-]+):\s+(.+?)\s*$`)
)

// DocActions parses the compiled copy of docs/upgrade.md.
func DocActions() []DocAction {
	var (
		out     []DocAction
		current *DocAction
		version string
		body    []string
	)
	flush := func() {
		if current == nil {
			return
		}
		current.Body = strings.TrimSpace(strings.Join(body, "\n"))
		out = append(out, *current)
		current = nil
		body = nil
	}
	for _, line := range strings.Split(Docs, "\n") {
		if m := reVersion.FindStringSubmatch(line); m != nil {
			flush()
			version = m[1]
			continue
		}
		if m := reAction.FindStringSubmatch(line); m != nil {
			flush()
			current = &DocAction{ID: m[1], Title: m[2], Since: version}
			continue
		}
		if current == nil {
			continue
		}
		switch {
		case strings.HasPrefix(line, "Command: "):
			current.Command = strings.TrimSpace(strings.TrimPrefix(line, "Command: "))
		case strings.HasPrefix(line, "Check: "):
			current.Check = strings.TrimSpace(strings.TrimPrefix(line, "Check: "))
		case strings.HasPrefix(line, "Routine revision: "):
			current.Revision = strings.TrimSpace(strings.TrimPrefix(line, "Routine revision: "))
		default:
			body = append(body, line)
		}
	}
	flush()
	return out
}

// Check compares the upgrade actions with the live vaults. dbPath is the local
// SQLite index; an empty path only skips the index freshness check. Actions
// newer than version are left out.
func Check(cfg *config.Config, targets []scope.ActiveVault, dbPath, version string, now time.Time) (Report, error) {
	rep := Report{Version: version, RoutineRevision: RoutineRevision, Vaults: []VaultState{}, Actions: []Action{}}
	dbInfo, dbErr := os.Stat(dbPath)
	var dbMod time.Time
	if dbPath == "" {
		dbErr = os.ErrNotExist
	} else if dbErr == nil {
		dbMod = dbInfo.ModTime()
		// SQLite runs in WAL mode: incremental writes update index.db-wal without
		// touching index.db's mtime until checkpointing.
		if walInfo, walErr := os.Stat(dbPath + "-wal"); walErr == nil && walInfo.ModTime().After(dbMod) {
			dbMod = walInfo.ModTime()
		}
	}
	for _, av := range targets {
		root := config.ExpandHome(av.Config.Path)
		state := VaultState{Vault: av.Name}

		props, err := proposal.List(root, false)
		if err != nil {
			return rep, fmt.Errorf("vault %s: %w", av.Name, err)
		}
		expiryDays := av.Config.ProposalExpiryDays()
		cutoff := now.AddDate(0, 0, -expiryDays).Format("2006-01-02")
		for _, p := range props {
			state.OpenProposals++
			if expiryDays > 0 {
				if _, perr := time.Parse("2006-01-02", p.CreatedAt); perr != nil || p.CreatedAt < cutoff {
					state.ExpirableProposals++
				}
			}
		}

		maxBytes := av.Config.MaxNoteBytes
		if maxBytes <= 0 {
			maxBytes = 8192
		}
		oversize, err := split.Oversize(root, maxBytes, av.Config.OversizeExempt)
		if err != nil {
			return rep, fmt.Errorf("vault %s: %w", av.Name, err)
		}
		state.OversizeNotes = oversize

		if dbPath != "" {
			if dbErr != nil {
				state.IndexStale = true
			} else {
				notes, err := vault.WalkNotes(av.Name, root)
				if err != nil {
					return rep, fmt.Errorf("vault %s: %w", av.Name, err)
				}
				for _, n := range notes {
					if info, err := os.Stat(n.AbsPath); err == nil && info.ModTime().After(dbMod) {
						state.IndexStale = true
						break
					}
				}
			}
		}

		rep.OpenProposals += state.OpenProposals
		rep.ExpirableProposals += state.ExpirableProposals
		rep.OversizeNotes += len(state.OversizeNotes)
		if state.IndexStale {
			rep.StaleIndexes++
		}
		rep.Vaults = append(rep.Vaults, state)
	}

	for _, d := range DocActionsFor(version) {
		a := Action{ID: d.ID, Since: d.Since, Title: d.Title, Command: d.Command, Check: d.Check, Body: d.Body}
		switch d.Check {
		case "proposals":
			a.Needed = rep.OpenProposals > 0
			a.Count = rep.OpenProposals
			if rep.ExpirableProposals > 0 {
				a.Detail = fmt.Sprintf("%d open, %d expire on the next curate", rep.OpenProposals, rep.ExpirableProposals)
			} else {
				a.Detail = fmt.Sprintf("%d open", rep.OpenProposals)
			}
		case "oversize":
			a.Needed = rep.OversizeNotes > 0
			a.Count = rep.OversizeNotes
			a.Detail = fmt.Sprintf("%d live note(s) over max_note_bytes", rep.OversizeNotes)
		case "index":
			a.Needed = rep.StaleIndexes > 0 && dbPath != ""
			a.Count = rep.StaleIndexes
			a.Detail = fmt.Sprintf("%d vault(s) with a stale search index", rep.StaleIndexes)
		case "routine":
			a.Advisory = true
			a.Detail = fmt.Sprintf("current revision %s; memtwig cannot read the copy installed in an agent", RoutineRevision)
		default:
			a.Advisory = true
			a.Detail = "not checked automatically"
		}
		if a.Needed {
			rep.Pending++
		}
		rep.Actions = append(rep.Actions, a)
	}
	return rep, nil
}

// FormatText renders the report for people.
func FormatText(rep Report) string {
	var b strings.Builder
	fmt.Fprintf(&b, "memtwig %s upgrade check (nightly routine %s)\n", rep.Version, rep.RoutineRevision)
	for _, v := range rep.Vaults {
		fmt.Fprintf(&b, "vault %s: %d open proposal(s), %d expirable, %d oversize note(s), stale index: %t\n",
			v.Vault, v.OpenProposals, v.ExpirableProposals, len(v.OversizeNotes), v.IndexStale)
		for _, n := range v.OversizeNotes {
			fmt.Fprintf(&b, "  oversize: %s\n", n)
		}
	}
	b.WriteString("\nactions:\n")
	for _, a := range rep.Actions {
		mark := "[ ]"
		switch {
		case a.Advisory:
			mark = "[i]"
		case !a.Needed:
			mark = "[x]"
		}
		fmt.Fprintf(&b, "%s %s (since %s)\n", mark, a.Title, a.Since)
		for _, line := range strings.Split(a.Body, "\n") {
			if strings.TrimSpace(line) != "" {
				fmt.Fprintf(&b, "    %s\n", line)
			}
		}
		fmt.Fprintf(&b, "    %s\n", a.Detail)
		if a.Command != "" {
			fmt.Fprintf(&b, "    %s\n", a.Command)
		}
	}
	if rep.Pending == 0 {
		b.WriteString("\nnothing left from the upgrade.\n")
	} else {
		fmt.Fprintf(&b, "\n%d action(s) left; `memtwig upgrade --check` exits 1 while any is pending.\n", rep.Pending)
	}
	return b.String()
}

// PendingSummary returns a short block for MCP initialize, or an empty string
// when no vault work is pending. The routine advisory is not counted.
func PendingSummary(cfg *config.Config, targets []scope.ActiveVault, dbPath, version string, now time.Time) string {
	rep, err := Check(cfg, targets, dbPath, version, now)
	if err != nil || rep.Pending == 0 {
		return ""
	}
	return fmt.Sprintf("Pending maintenance on this machine: %d open proposal(s), %d oversize note(s), %d vault(s) with a stale search index. Run `memtwig upgrade --json` for details and `memtwig curate --print-routine` for the current nightly routine (%s).",
		rep.OpenProposals, rep.OversizeNotes, rep.StaleIndexes, RoutineRevision)
}

// DefaultDBPath returns the configured index path, or the usual default.
func DefaultDBPath(explicit string) string {
	if explicit != "" {
		return config.ExpandHome(explicit)
	}
	p, _ := config.DefaultDBPath()
	return p
}

// DocActionsFor returns the actions to show for an installed version: every
// section up to that version, never a future one.
func DocActionsFor(version string) []DocAction {
	all := DocActions()
	if version == "" {
		return all
	}
	out := make([]DocAction, 0, len(all))
	for _, a := range all {
		if versionAtMost(a.Since, version) {
			out = append(out, a)
		}
	}
	return out
}

// versionAtMost reports whether a <= b for dotted numeric versions.
func versionAtMost(a, b string) bool {
	pa, pb := versionParts(a), versionParts(b)
	for i := 0; i < 3; i++ {
		if pa[i] != pb[i] {
			return pa[i] < pb[i]
		}
	}
	return true
}

func versionParts(v string) [3]int {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(strings.TrimPrefix(v, "v"), "V")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	var out [3]int
	for i, p := range strings.SplitN(v, ".", 3) {
		if i > 2 {
			break
		}
		out[i], _ = strconv.Atoi(p)
	}
	return out
}
