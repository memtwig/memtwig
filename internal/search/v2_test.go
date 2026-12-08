package search_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/index"
	"github.com/memtwig/memtwig/internal/scope"
	"github.com/memtwig/memtwig/internal/search"
)

type fixture struct {
	st     *index.Store
	cfg    *config.Config
	active []scope.ActiveVault
}

func setup(t *testing.T, provider string, notes map[string]string) fixture {
	t.Helper()
	tmp := t.TempDir()
	root := filepath.Join(tmp, "vault")
	for rel, body := range notes {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Default()
	cfg.Embeddings = config.EmbeddingsConfig{Provider: provider, CosineThreshold: 0.25}
	if provider == "stub" {
		cfg.Embeddings.Model, cfg.Embeddings.Dimensions = "stub", 1024
	}
	cfg.Vaults = map[string]config.VaultConfig{"personal": {Path: root, Kind: "personal"}}
	st, err := index.Open(filepath.Join(tmp, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.RebuildOrUpdate(context.Background(), cfg, true); err != nil {
		t.Fatal(err)
	}
	return fixture{st: st, cfg: cfg, active: []scope.ActiveVault{{Name: "personal", Config: cfg.Vaults["personal"], FullAccess: true}}}
}

func (f fixture) q(t *testing.T, query string, opts search.Options) []search.Result {
	t.Helper()
	res, _, err := search.Query(context.Background(), f.st, f.cfg, f.active, query, opts)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func paths(rs []search.Result) []string {
	var out []string
	for _, r := range rs {
		out = append(out, r.Path)
	}
	return out
}

func has(rs []search.Result, p string) bool {
	for _, r := range rs {
		if r.Path == p {
			return true
		}
	}
	return false
}

func TestItalianElisionRegression(t *testing.T) {
	f := setup(t, "none", map[string]string{
		"projects/api.md":    "# Gateway\n\nLa chiave dell'API è ruotata ogni mese nell'indice dei segreti.\n",
		"projects/altro.md":  "# Altro\n\nDella configurazione dello stack e della rete parliamo dopo.\n",
		"projects/utente.md": "# Utenti\n\nL'utente admin ha quest'anno un'altra password.\n",
	})
	res := f.q(t, "dell'api", search.Options{TopK: 5})
	if len(res) == 0 || res[0].Path != "projects/api.md" || has(res, "projects/altro.md") {
		t.Fatalf("dell'api -> %v", paths(res))
	}
	res = f.q(t, "nell'indice l'utente", search.Options{TopK: 5})
	if !has(res, "projects/api.md") || !has(res, "projects/utente.md") || has(res, "projects/altro.md") {
		t.Fatalf("elided query -> %v", paths(res))
	}
	res = f.q(t, "quest'anno un'altra password", search.Options{TopK: 5})
	if len(res) == 0 || res[0].Path != "projects/utente.md" {
		t.Fatalf("quest'anno -> %v", paths(res))
	}
}

func TestStemmingAndQuotedPhrase(t *testing.T) {
	f := setup(t, "none", map[string]string{
		"infra/deploy.md": "# Rilasci\n\nLe configurazioni di deployment vivono in ansible.\n",
		"infra/other.md":  "# Other\n\nAnsible roles for the mail server. Deployment notes elsewhere.\n",
	})
	res := f.q(t, "configurazione", search.Options{TopK: 3})
	if len(res) == 0 || res[0].Path != "infra/deploy.md" {
		t.Fatalf("IT stem match failed: %v", paths(res))
	}
	res = f.q(t, `"mail server"`, search.Options{TopK: 3})
	if len(res) != 1 || res[0].Path != "infra/other.md" {
		t.Fatalf("quoted phrase -> %v", paths(res))
	}
}

func TestObsoleteFactSuppression(t *testing.T) {
	f := setup(t, "none", map[string]string{
		"infra/hosting.md": "---\nstatus: active\n---\n# Hosting\n\n## Storia\n\n- ~~deploy su heroku dyno~~\n\n## Attuale\n\n- [2026-11-01 · tess] deploy su fly.io regione fra\n",
	})
	res := f.q(t, "heroku", search.Options{TopK: 5})
	if len(res) != 0 {
		t.Fatalf("superseded fact leaked into default search: %+v", res)
	}
	res = f.q(t, "heroku", search.Options{TopK: 5, IncludeArchive: true})
	if len(res) != 1 || !strings.Contains(res[0].Snippet, "heroku") {
		t.Fatalf("superseded fact must be reachable historically: %+v", res)
	}
	res = f.q(t, "deploy", search.Options{TopK: 5})
	if len(res) != 1 || !strings.Contains(res[0].Snippet, "fly.io") || strings.Contains(res[0].Snippet, "heroku") {
		t.Fatalf("live fact expected: %+v", res)
	}
}

func TestBiTemporalAsOfTimeTravelOverArchive(t *testing.T) {
	f := setup(t, "none", map[string]string{
		"infra/db.md":         "---\nstatus: active\nupdated: 2026-12-01\n---\n# Database\n\n- [2026-11-02 · tess] Database di produzione: PostgreSQL 17.\n- [2026-11-02 · invalidated] 1 line(s) moved to `infra/archive/db.md`.\n",
		"infra/archive/db.md": "# Database (archivio)\n\n## Archived 2026-11-02 (superseded)\n\n- [2026-03-01 · tess] Database di produzione: MySQL 5.7.\n",
	})
	res := f.q(t, "database produzione", search.Options{TopK: 5})
	if len(res) != 1 || res[0].Path != "infra/db.md" || res[0].IsArchived {
		t.Fatalf("default must only see live facts: %v", paths(res))
	}
	res = f.q(t, "database produzione", search.Options{TopK: 5, AsOf: "2026-06-15"})
	if len(res) != 1 || res[0].Path != "infra/archive/db.md" || !res[0].IsArchived || !strings.Contains(res[0].Snippet, "MySQL") {
		t.Fatalf("as-of 2026-06-15 must return the archived MySQL fact: %+v", res)
	}
	res = f.q(t, "database produzione", search.Options{TopK: 5, AsOf: "2026-11-20"})
	if len(res) != 1 || res[0].Path != "infra/db.md" {
		t.Fatalf("as-of 2026-11-20 must return PostgreSQL: %v", paths(res))
	}
	res = f.q(t, "database produzione nell'archivio storico", search.Options{TopK: 5})
	if !has(res, "infra/archive/db.md") || !has(res, "infra/db.md") {
		t.Fatalf("historical wording must include the cold partition: %v", paths(res))
	}
}

func TestPersonaZeroDecay(t *testing.T) {
	old := time.Now().AddDate(-3, 0, 0).Format("2006-01-02")
	body := "---\nstatus: active\nupdated: " + old + "\n---\n# Nota\n\nScrivi messaggi brevi e diretti in minuscolo.\n"
	f := setup(t, "none", map[string]string{"persona/stile.md": body, "progetti/stile.md": body})
	res := f.q(t, "messaggi brevi minuscolo", search.Options{TopK: 2})
	if len(res) != 2 || res[0].Path != "persona/stile.md" || !(res[0].Score > res[1].Score*1.1) {
		t.Fatalf("persona/ must not decay: %+v", res)
	}
}

func TestGraphPPRMultiHopBoost(t *testing.T) {
	notes := map[string]string{
		"projects/kiwi.md":    "# Kiwi\n\nIl progetto kiwi usa la [procedura](../infra/runbook.md) standard.\n",
		"infra/runbook.md":    "# Runbook\n\nPassi: build, firma, upload sullo store, tag git.\n",
		"infra/unrelated.md":  "# Mail\n\nPostfix e dovecot sul server di posta.\n",
		"projects/hub.md":     "# Hub\n\nIndice dei progetti.\n",
		"projects/kiwi/ui.md": "# UI\n\nParte di: [Kiwi](../kiwi.md)\n\nSchermate e componenti.\n",
	}
	f := setup(t, "none", notes)
	res := f.q(t, "kiwi", search.Options{TopK: 5})
	if !has(res, "infra/runbook.md") || !has(res, "projects/kiwi/ui.md") || has(res, "infra/unrelated.md") {
		t.Fatalf("PPR should surface linked notes 1 hop away: %v", paths(res))
	}
	if res[0].Path != "projects/kiwi.md" {
		t.Fatalf("direct hit must stay first: %v", paths(res))
	}
	f.cfg.Retrieval.GraphWeight = -1
	res = f.q(t, "kiwi", search.Options{TopK: 5})
	if has(res, "infra/runbook.md") {
		t.Fatalf("graph disabled should not surface runbook: %v", paths(res))
	}
}

func TestMemPursuitDiversityAndTokenBudget(t *testing.T) {
	var big strings.Builder
	big.WriteString("# Deploy\n")
	for i := 0; i < 6; i++ {
		big.WriteString("\n## Passo " + string(rune('A'+i)) + "\n\nDeploy kubernetes cluster helm chart rollout.\n")
	}
	f := setup(t, "none", map[string]string{
		"infra/deploy.md": big.String(),
		"infra/helm.md":   "# Helm\n\nHelm chart values for kubernetes deploy.\n",
	})
	res := f.q(t, "deploy kubernetes helm", search.Options{TopK: 5})
	per := map[string]map[string]bool{}
	for _, r := range res {
		if per[r.Path] == nil {
			per[r.Path] = map[string]bool{}
		}
		if per[r.Path][r.HeadingPath] {
			t.Fatalf("duplicate heading from the same note: %+v", r)
		}
		per[r.Path][r.HeadingPath] = true
	}
	if len(per["infra/deploy.md"]) > 2 || !has(res, "infra/helm.md") {
		t.Fatalf("max 2 chunks per note and diverse notes expected: %v", paths(res))
	}
	small := f.q(t, "deploy kubernetes helm", search.Options{TopK: 5, TokenBudget: 15})
	if len(small) == 0 || len(small) >= len(res) {
		t.Fatalf("token budget must cap results: %d vs %d", len(small), len(res))
	}
}

func TestResultMetadataAndStructurePreservingSnippet(t *testing.T) {
	f := setup(t, "stub", map[string]string{
		"projects/m.md": "---\nstatus: parked\nupdated: 2026-11-01\n---\n# M\n\n## Log\n\n- [2026-10-01 · tess] primo punto memtwig\n- [2026-10-02 · tess] secondo punto memtwig\n",
	})
	res := f.q(t, "memtwig", search.Options{TopK: 1})
	if len(res) != 1 {
		t.Fatal("no result")
	}
	r := res[0]
	if r.Status != "parked" || r.UpdatedAt != "2026-11-01" || r.HeadingPath != "M > Log" || r.LineStart != 9 || r.LineEnd != 10 ||
		r.DocID == 0 || r.Trust != "human" || r.EventDate != "2026-10-02" || r.IsArchived || r.Cosine == 0 {
		t.Fatalf("metadata = %+v", r)
	}
	if !strings.Contains(r.Snippet, "memtwig\n- [2026-10-02") {
		t.Fatalf("snippet lost line breaks: %q", r.Snippet)
	}
}

func TestFusionModesAndVectorChannel(t *testing.T) {
	f := setup(t, "stub", map[string]string{
		"a.md": "# Kangaroo\n\nHops around Australia with a pouch.\n",
		"b.md": "# Taxes\n\nFile the yearly return.\n",
	})
	for _, mode := range []string{"", "cc", "rrf"} {
		res := f.q(t, "kangaroo pouch", search.Options{TopK: 2, FusionMode: mode})
		if len(res) == 0 || res[0].Path != "a.md" {
			t.Fatalf("mode %q -> %v", mode, paths(res))
		}
	}
}

// Off-topic multi-term queries that share one incidental word with a note must abstain
// instead of returning a confident-looking relaxed (OR) hit.
func TestRelaxedOnlyHitsNeedQueryCoverage(t *testing.T) {
	f := setup(t, "none", map[string]string{
		"infra/backup-nas.md": "# Backup NAS\n\nIl backup automatico del NAS gira ogni notte con restic.\n",
		"clients/dent.md":     "# Dental Care\n\nPrenotazioni online per lo studio dentistico, promemoria SMS.\n",
	})
	if res := f.q(t, "scadenza assicurazione polizza auto", search.Options{TopK: 5}); len(res) != 0 {
		t.Fatalf("expected abstention, got %v", paths(res))
	}
	if res := f.q(t, "backup automatico NAS", search.Options{TopK: 5}); len(res) == 0 || res[0].Path != "infra/backup-nas.md" {
		t.Fatalf("on-topic query lost: %v", paths(res))
	}
}

// With no live note matching every term, an archived note that does is still reachable
// (penalized), so retired facts are not silently lost from default search.
func TestColdPartitionFallbackWhenNoLiveMatch(t *testing.T) {
	f := setup(t, "none", map[string]string{
		"infra/monitoring.md":       "---\nstatus: active\n---\n# Monitoring\n\nUptime Kuma controlla i servizi.\n",
		"archivio/infra/grafana.md": "---\nstatus: chiuso\n---\n# Grafana\n\nAlert Telegram con troppi falsi positivi sul disco.\n",
	})
	res := f.q(t, "alert telegram falsi positivi disco", search.Options{TopK: 5})
	if len(res) == 0 || res[0].Path != "archivio/infra/grafana.md" || !res[0].IsArchived {
		t.Fatalf("archived-only fact unreachable: %v", paths(res))
	}
	if res := f.q(t, "uptime kuma servizi", search.Options{TopK: 5}); len(res) != 1 || res[0].Path != "infra/monitoring.md" {
		t.Fatalf("live match must keep the default view current: %v", paths(res))
	}
}
