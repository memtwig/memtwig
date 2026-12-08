package curator_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/memtwig/memtwig/internal/curator"
)

func TestSleepBriefLifecycle(t *testing.T) {
	root := v3Vault(t)
	now := time.Date(2026, 12, 8, 3, 0, 0, 0, time.UTC)
	writeV3(t, root, "meetings/2026-12-07-call.md", "---\nstato: attivo\nAggiornato: 2026-12-07\n---\n# Call\n\nIeri abbiamo deciso la migrazione, vedi [piano](piano-mancante.md) e [acme](../clients/acme.md).\n")

	b, err := curator.BuildSleepBrief("v", root, curator.BriefOptions{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if !b.Watermark.FullScan || b.Watermark.LastRun != "" || b.Watermark.DirtyNotes != b.Watermark.TotalNotes {
		t.Fatalf("first run must be a full scan: %+v", b.Watermark)
	}
	if b.Clean || len(b.ConflictClusters) == 0 {
		t.Fatalf("expected conflicts on the first run: %+v", b)
	}
	foundCross := false
	for _, c := range b.ConflictClusters {
		for _, p := range c.Pairs {
			if (p.NoteA == "clients/acme.md" && p.NoteB == "infra/servers.md") || (p.NoteB == "clients/acme.md" && p.NoteA == "infra/servers.md") {
				foundCross = p.LineA > 0 && p.LineB > 0 && p.TextA != "" && p.TextB != "" && len(p.TriggerSignals) > 0 && p.Suggested != ""
			}
		}
	}
	if !foundCross {
		t.Fatalf("cross-folder conflict cluster missing evidence: %+v", b.ConflictClusters)
	}
	var rel *curator.RelativeDateFinding
	for i := range b.RelativeDateLint {
		if b.RelativeDateLint[i].Path == "meetings/2026-12-07-call.md" {
			rel = &b.RelativeDateLint[i]
		}
	}
	if rel == nil || rel.Term != "ieri" || rel.Anchor != "2026-12-07" || rel.Suggested != "2026-12-06" || rel.Line != 7 {
		t.Fatalf("relative date lint: %+v", b.RelativeDateLint)
	}
	if len(b.BrokenLinks) != 1 || b.BrokenLinks[0].Target != "piano-mancante.md" {
		t.Fatalf("broken links: %+v", b.BrokenLinks)
	}
	raw, err := json.Marshal(b)
	if err != nil || !strings.Contains(string(raw), `"conflict_clusters"`) || !strings.Contains(string(raw), `"relative_date_lint"`) {
		t.Fatalf("json: %v %s", err, raw)
	}
	if b.ElapsedMs > 100 {
		t.Logf("warning: brief took %.1fms", b.ElapsedMs)
	}

	// Mark done: the next brief is clean once nothing changed (pairs reviewed + lint fixed).
	for _, c := range b.ConflictClusters {
		for _, p := range c.Pairs {
			if err := curator.MarkPairJudged(root, p.NoteA, p.NoteB); err != nil {
				t.Fatal(err)
			}
		}
	}
	writeV3(t, root, "meetings/2026-12-07-call.md", "---\nstato: attivo\nAggiornato: 2026-12-07\n---\n# Call\n\nIl 2026-12-06 abbiamo deciso la migrazione, vedi [acme](../clients/acme.md).\n")
	if _, err := curator.MarkBriefDone("v", root, "", now); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, ".curator", "brief_watermark.json")); err != nil {
		t.Fatal("watermark not persisted")
	}
	b2, err := curator.BuildSleepBrief("v", root, curator.BriefOptions{Now: now.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if !b2.Clean || b2.Watermark.DirtyNotes != 0 || b2.Watermark.FullScan {
		t.Fatalf("expected clean brief after mark-brief-done: %+v", b2)
	}

	// A new dated correction makes exactly that note dirty and surfaces its conflict.
	writeV3(t, root, "projects/billing-polar.md", "---\nstatus: active\nupdated: 2026-12-08\n---\n# Billing Polar\n\n- [2026-12-08 · decisione] Da oggi i pagamenti passano a Polar, Stripe non è più usato, commissione 4%.\n")
	b3, err := curator.BuildSleepBrief("v", root, curator.BriefOptions{Now: now.Add(2 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if b3.Watermark.DirtyNotes != 1 || len(b3.DirtyDelta) != 1 || b3.DirtyDelta[0].Status != "new" || len(b3.DirtyDelta[0].DatedLines) != 1 {
		t.Fatalf("dirty delta: %+v %+v", b3.Watermark, b3.DirtyDelta)
	}
	if len(b3.ConflictClusters) == 0 {
		t.Fatalf("new dated correction must surface a conflict: %+v", b3)
	}
	for _, c := range b3.ConflictClusters {
		for _, p := range c.Pairs {
			if p.NoteA != "projects/billing-polar.md" && p.NoteB != "projects/billing-polar.md" {
				t.Fatalf("watermarked brief reported a pair without dirty notes: %+v", p)
			}
		}
	}
}

func TestSleepBriefHygieneAndDrift(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 8, 3, 0, 0, 0, time.UTC)
	writeV3(t, root, "persona/profile.md", "---\nstatus: active\nupdated: 2026-11-01\n---\n# Profilo\n\n"+curator.ProfileAutoStartMarker+"\n- Ruolo: dev\n\n"+curator.ForesightHeading+"\n- Demo [until: 2026-11-30]\n"+curator.ProfileAutoEndMarker+"\n")
	writeV3(t, root, "decisions/2026-12.md", "# Decisioni\n\n- 2026-12-03 memtwig: passaggio a Polar -> projects/billing.md\n")
	writeV3(t, root, "projects/billing.md", "---\nstatus: active\nupdated: 2026-11-01\n---\n# Billing\n\nStripe.\n")
	writeV3(t, root, "projects/big.md", "---\nstatus: active\nupdated: 2026-11-01\n---\n# Big\n\n"+strings.Repeat("riga lunga di testo per superare il limite\n", 300))
	b, err := curator.BuildSleepBrief("v", root, curator.BriefOptions{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if !b.ProfileDossierDrift.NeedsRefresh || b.ProfileDossierDrift.ExpiredLoops != 1 || len(b.ProfileDossierDrift.DecisionsSince) != 1 {
		t.Fatalf("drift: %+v", b.ProfileDossierDrift)
	}
	if len(b.Hygiene.OversizeNotes) != 1 || b.Hygiene.OversizeNotes[0] != "projects/big.md" {
		t.Fatalf("oversize: %+v", b.Hygiene)
	}
	if len(b.Hygiene.UnsyncedDecisions) != 1 {
		t.Fatalf("unsynced decisions: %+v", b.Hygiene)
	}
	if len(b.NextSteps) == 0 || b.Clean {
		t.Fatalf("next steps: %+v", b.NextSteps)
	}
}
