package hook

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/index"
)

// sessionVault builds a vault with several distinct notes so a 10-turn session can
// exercise dedup, pointer reminders, coreference and budgets.
func sessionVault(t *testing.T, extra map[string]string) (*config.Config, *index.Store, string) {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("MEMTWIG_CACHE_DIR", filepath.Join(tmp, "cache"))
	root := filepath.Join(tmp, "vault")
	notes := map[string]string{
		"infra/server-hetzner.md":   "---\nstatus: active\nupdated: 2026-11-18\n---\n# Server Hetzner\n\nServer dedicato Hetzner AX52 a Falkenstein con Coolify, fail2ban e Tailscale per SSH.\n",
		"projects/memtwig.md":       "---\nstatus: active\nupdated: 2026-12-01\n---\n# Memtwig\n\nMemtwig usa SQLite FTS5 e RaBitQ per la ricerca ibrida, porta 8787.\n",
		"clients/acme-logistics.md": "---\nstatus: active\nupdated: 2026-10-10\n---\n# Acme Logistics\n\nAcme Logistics usa Postgres 17 e un portale ordini in Next.js.\n",
	}
	for k, v := range extra {
		notes[k] = v
	}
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
	cfg.Identity.InjectOnSessionStart = true
	cfg.Vaults = map[string]config.VaultConfig{"personal": {Path: root, Kind: "personal"}}
	st, err := index.Open(filepath.Join(tmp, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.RebuildOrUpdate(context.Background(), cfg, true); err != nil {
		t.Fatal(err)
	}
	return cfg, st, root
}

func runTurn(t *testing.T, cfg *config.Config, st *index.Store, cwd, conv, prompt string) string {
	t.Helper()
	payload, _ := json.Marshal(map[string]any{"prompt": prompt, "cwd": cwd, "session_id": conv})
	var out bytes.Buffer
	if err := Run(context.Background(), "claude", cfg, st, bytes.NewReader(payload), &out); err != nil {
		t.Fatalf("Run(%q): %v", prompt, err)
	}
	var resp struct {
		HookSpecificOutput struct {
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	_ = json.Unmarshal(out.Bytes(), &resp)
	return resp.HookSpecificOutput.AdditionalContext
}

func TestSessionDedupOverTenTurns(t *testing.T) {
	cfg, st, root := sessionVault(t, nil)
	clock := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	nowFunc = func() time.Time { return clock }
	t.Cleanup(func() { nowFunc = time.Now })

	const conv = "conv-10"
	const q = "server hetzner falkenstein coolify"
	first := runTurn(t, cfg, st, root, conv, q)
	if !strings.Contains(first, "infra/server-hetzner.md") || !strings.Contains(first, "updated 2026-11-18") {
		t.Fatalf("turn 1 must inject the hetzner L1 card, got %q", first)
	}
	// Turns 2..9: same topic, different wording each turn -> the hetzner chunk was
	// already injected within the last 8 turns, so it must never be re-dumped.
	for turn := 2; turn <= 9; turn++ {
		clock = clock.Add(time.Minute)
		out := runTurn(t, cfg, st, root, conv, fmt.Sprintf("%s turno %d", q, turn))
		if strings.Contains(out, "Falkenstein con Coolify") {
			t.Fatalf("turn %d re-injected an already injected chunk: %q", turn, out)
		}
	}
	// Turn 10: the chunk was injected 9 turns ago (> 8): a 1-line L0 pointer replaces it.
	clock = clock.Add(time.Minute)
	tenth := runTurn(t, cfg, st, root, conv, q+" turno 10")
	if !strings.Contains(tenth, "[in context from earlier turn, updated 2026-11-18]: infra/server-hetzner.md") {
		t.Fatalf("turn 10 must emit an L0 pointer reminder, got %q", tenth)
	}
	if strings.Contains(tenth, "Falkenstein con Coolify") {
		t.Fatalf("turn 10 must not re-dump the snippet: %q", tenth)
	}

	// A different conversation is independent and gets the full card.
	other := runTurn(t, cfg, st, root, "conv-other", q)
	if !strings.Contains(other, "Falkenstein con Coolify") {
		t.Fatalf("separate conversation must get the full card: %q", other)
	}

	// A changed note on disk has a new chunk hash: it is re-injected despite the window.
	note := filepath.Join(root, "infra", "server-hetzner.md")
	if err := os.WriteFile(note, []byte("---\nstatus: active\nupdated: 2026-12-08\n---\n# Server Hetzner\n\nServer dedicato Hetzner AX102 a Falkenstein con Coolify, ora con 128 GB RAM.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RebuildOrUpdate(context.Background(), cfg, false); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(time.Minute)
	changed := runTurn(t, cfg, st, root, conv, q+" aggiornato")
	if !strings.Contains(changed, "AX102") {
		t.Fatalf("changed chunk must be re-injected, got %q", changed)
	}

	// Turn counter and decayed entities live in hook_session_state; telemetry counts exposures.
	var turns int
	var ents string
	if err := st.DB.QueryRow(`SELECT turn_count, recent_entities_json FROM hook_session_state WHERE session_id = ?`, conv).Scan(&turns, &ents); err != nil || turns != 11 {
		t.Fatalf("expected turn_count=11, got %d (%v)", turns, err)
	}
	var injected int
	if err := st.DB.QueryRow(`SELECT COALESCE(SUM(injected_count),0) FROM memory_telemetry WHERE rel_path = 'infra/server-hetzner.md'`).Scan(&injected); err != nil || injected < 2 {
		t.Fatalf("expected hook exposures in memory_telemetry, got %d (%v)", injected, err)
	}
	// The same injections feed the curator's note-level FadeMem/MemRL row.
	var exposures int
	if err := st.DB.QueryRow(`SELECT exposures FROM memory_telemetry WHERE chunk_sha256 = 'note:infra/server-hetzner.md'`).Scan(&exposures); err != nil || exposures < 2 {
		t.Fatalf("expected curator exposures on the note row, got %d (%v)", exposures, err)
	}

	// 24h TTL GC drops stale sessions.
	clock = clock.Add(25 * time.Hour)
	runTurn(t, cfg, st, root, "conv-gc", "memtwig sqlite fts5")
	var n int
	_ = st.DB.QueryRow(`SELECT COUNT(*) FROM hook_session_state WHERE session_id = ?`, conv).Scan(&n)
	if n != 0 {
		t.Fatalf("stale session state must be garbage collected, %d rows left", n)
	}
}

func TestExactRetrySkipped(t *testing.T) {
	cfg, st, root := sessionVault(t, nil)
	if out := runTurn(t, cfg, st, root, "conv-retry", "memtwig sqlite fts5 porta"); !strings.Contains(out, "projects/memtwig.md") {
		t.Fatalf("expected injection, got %q", out)
	}
	if out := runTurn(t, cfg, st, root, "conv-retry", "memtwig sqlite fts5 porta"); out != "" {
		t.Fatalf("exact consecutive retry must be skipped, got %q", out)
	}
}

func TestCodePasteSkip(t *testing.T) {
	cfg, st, root := sessionVault(t, nil)
	var sb strings.Builder
	sb.WriteString("panic: runtime error: index out of range\n\ngoroutine 1 [running]:\n")
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&sb, "\tgithub.com/acme/app/internal/worker.(*Pool).run(0xc000%04d, 0x%x)\n", i, i*16)
		fmt.Fprintf(&sb, "\t\t/home/dev/app/internal/worker/pool.go:%d +0x%x\n", 100+i, i)
	}
	paste := sb.String()
	if len(paste) <= codePasteMinChars || !isCodePaste(paste) {
		t.Fatalf("fixture must be a >1500 char code paste (len %d)", len(paste))
	}
	if out := runTurn(t, cfg, st, root, "conv-code", paste); out != "" {
		t.Fatalf("raw stack-trace paste must be skipped, got %q", out)
	}
	// Same paste mentioning a vault note title is NOT skipped by the code gate.
	if isCodePaste("short") {
		t.Fatal("short prompts are never code pastes")
	}
	names := []vaultName{{Rel: "projects/memtwig.md", Stem: "memtwig", Bare: "memtwig", Title: "memtwig"}}
	if len(matchVaultNames(paste+"\nquesto succede in memtwig", names)) == 0 {
		t.Fatal("vault title mention must be detected inside a paste")
	}
	prose := strings.Repeat("Vorrei capire come organizzare meglio le note del progetto e le decisioni prese con il cliente. ", 20)
	if isCodePaste(prose) {
		t.Fatal("long prose must not be classified as a code paste")
	}
}

func TestCoreferenceExpansionITEN(t *testing.T) {
	cfg, st, root := sessionVault(t, nil)
	for _, tc := range []struct{ conv, first, follow string }{
		{"conv-it", "Acme Logistics usa Postgres?", "e quello che versione ha?"},
		{"conv-en", "what does Acme Logistics run on?", "is that still the same?"},
	} {
		if out := runTurn(t, cfg, st, root, tc.conv, tc.first); !strings.Contains(out, "clients/acme-logistics.md") {
			t.Fatalf("%s: first turn must recall acme, got %q", tc.conv, out)
		}
		var ents string
		_ = st.DB.QueryRow(`SELECT recent_entities_json FROM hook_session_state WHERE session_id = ?`, tc.conv).Scan(&ents)
		if !strings.Contains(strings.ToLower(ents), "acme") {
			t.Fatalf("%s: expected acme in recent entities, got %s", tc.conv, ents)
		}
		if !needsExpansion(tc.follow, false) {
			t.Fatalf("%s: anaphoric follow-up %q must trigger expansion", tc.conv, tc.follow)
		}
		var state []recentEntity
		_ = json.Unmarshal([]byte(ents), &state)
		terms := expansionTerms(tc.follow, 2, state)
		if len(terms) == 0 || len(terms) > maxExpansionTerms {
			t.Fatalf("%s: expected 1..3 expansion terms, got %v", tc.conv, terms)
		}
	}
	// Without session state the bare anaphoric follow-up finds nothing to recall.
	if out := runTurn(t, cfg, st, root, "conv-fresh", "e quello che versione ha?"); strings.Contains(out, "acme-logistics") {
		t.Fatalf("no expansion expected without history, got %q", out)
	}
	// End-to-end: a remembered entity from turn t-1 (nothing injected yet) makes the
	// bare anaphoric follow-up recall the right note.
	if err := EnsureSessionSchema(context.Background(), st.DB); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO hook_session_state(session_id, turn_count, last_prompt_sha, recent_entities_json, updated_at)
		VALUES ('conv-e2e', 1, '', '[{"t":"Acme Logistics","n":1,"w":1}]', ?)`, stamp(time.Now())); err != nil {
		t.Fatal(err)
	}
	if out := runTurn(t, cfg, st, root, "conv-e2e", "e quello che versione ha?"); !strings.Contains(out, "clients/acme-logistics.md") {
		t.Fatalf("coreference expansion must recall acme, got %q", out)
	}
	// Explicit, long prompts with their own entities are never expanded.
	if needsExpansion("Spiegami nel dettaglio come configurare Coolify sul nuovo server Hetzner con Tailscale e backup", true) {
		t.Fatal("explicit long prompt must not be expanded")
	}
	// Entities older than t-2 decay out.
	old := []recentEntity{{Term: "Acme", Turn: 1, Weight: 1}}
	if terms := expansionTerms("e quello?", 5, old); len(terms) != 0 {
		t.Fatalf("entities from t-4 must not expand, got %v", terms)
	}
}

func TestTokenBudgetCap(t *testing.T) {
	long := strings.Repeat("Il backup notturno del cluster postgres replica i dati sul bucket R2 con retention trenta giorni. ", 12)
	extra := map[string]string{}
	for i := 0; i < 6; i++ {
		extra[fmt.Sprintf("infra/backup-%d.md", i)] = fmt.Sprintf("---\nstatus: active\nupdated: 2026-11-0%d\n---\n# Backup %d\n\n%s\n", i+1, i, long)
	}
	cfg, st, root := sessionVault(t, extra)
	cfg.Retrieval.DefaultTopK = 6
	cfg.Retrieval.MaxSnippetChars = 1200
	cfg.Hook.MaxInjectTokens = 200 // ~800 chars
	out := runTurn(t, cfg, st, root, "conv-budget", "backup notturno cluster postgres bucket R2")
	if out == "" {
		t.Fatal("expected an injection")
	}
	start := strings.Index(out, ">")
	end := strings.LastIndex(out, "</memtwig_note_data>")
	if start < 0 || end < 0 {
		t.Fatalf("expected untrusted envelope, got %q", out)
	}
	body := out[start+1 : end]
	if n := utf8.RuneCountInString(strings.TrimSpace(body)); n > 800 {
		t.Fatalf("injected body %d chars exceeds the 200-token budget (800 chars)", n)
	}
	if !strings.Contains(out, "<memtwig_note_data") {
		t.Fatal("cards must be wrapped in memtwig_note_data")
	}
	for _, line := range strings.Split(strings.TrimSpace(body), "\n") {
		if !strings.HasPrefix(line, "- [personal] ") && !strings.HasPrefix(line, "- [in context") {
			t.Fatalf("unexpected card line %q", line)
		}
	}
	// Default budget: 450 tokens.
	cfg.Hook.MaxInjectTokens = 0
	out = runTurn(t, cfg, st, root, "conv-budget-2", "backup notturno cluster postgres bucket R2")
	body = out[strings.Index(out, ">")+1 : strings.LastIndex(out, "</memtwig_note_data>")]
	if n := utf8.RuneCountInString(strings.TrimSpace(body)); n > 1800 {
		t.Fatalf("default budget exceeded: %d chars", n)
	}
}

func TestCorrectionPenaltyRecorded(t *testing.T) {
	cfg, st, root := sessionVault(t, nil)
	runTurn(t, cfg, st, root, "conv-corr", "memtwig sqlite fts5 porta")
	out := runTurn(t, cfg, st, root, "conv-corr", "no, sbagliato: memtwig ora usa la porta 9090, correggi")
	if !strings.Contains(out, "correcting") {
		t.Fatalf("expected correction nudge, got %q", out)
	}
	var corr int
	if err := st.DB.QueryRow(`SELECT COALESCE(SUM(correction_count),0) FROM memory_telemetry WHERE rel_path = 'projects/memtwig.md'`).Scan(&corr); err != nil || corr == 0 {
		t.Fatalf("expected correction penalty in memory_telemetry, got %d (%v)", corr, err)
	}
}

func TestSessionStartPrefixStableWithL0Map(t *testing.T) {
	cfg, _, root := sessionVault(t, nil)
	cfg.Identity.SoulFile = filepath.Join(root, "missing-SOUL.md")
	cwd, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(cwd) })
	_ = os.Chdir(root)
	var a, b bytes.Buffer
	if err := RunSessionStart("claude", cfg, &a); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond) // a second-level clock leak would change the bytes
	if err := RunSessionStart("claude", cfg, &b); err != nil {
		t.Fatal(err)
	}
	if a.String() != b.String() {
		t.Fatalf("SessionStart must be byte-identical across calls:\n%s\n%s", a.String(), b.String())
	}
	m := L0VaultMap(cfg, root)
	if !strings.Contains(m, "personal") || !strings.Contains(m, "infra/") || len(m) > 600 {
		t.Fatalf("unexpected L0 map (%d bytes): %q", len(m), m)
	}
	if !strings.Contains(a.String(), "infra/") {
		t.Fatalf("SessionStart must include the L0 map by default: %s", a.String())
	}
	off := false
	cfg.Hook.IncludeL0Map = &off
	var c bytes.Buffer
	_ = RunSessionStart("claude", cfg, &c)
	if strings.Contains(c.String(), "infra/") {
		t.Fatalf("include_l0_map=false must drop the map: %s", c.String())
	}
}

func TestAntecedentSkipsDatesAndDecisions(t *testing.T) {
	cases := []struct {
		rel  string
		want string
	}{
		{"decisions/2026-10.md", ""},
		{"decisions/2026-12.md", ""},
		{"archive/old-project.md", ""},
		{"progetti/archivio/tess-app.md", ""},
		{"persone/altri.md", ""},
		{"progetti/index.md", ""},
		{"progetti/index-parcheggiati.md", ""},
		{"infra/watchtower/regole.md", "watchtower"},
		{"progetti/memtwig/sezioni.md", "memtwig"},
		{"clienti/hard-rock-palermo/stato-2026-10-05-ultimo-dato-noto.md", "hard-rock-palermo"},
		{"clients/acme-logistics.md", "acme-logistics"},
	}
	for _, tc := range cases {
		if got := antecedentEntity(tc.rel); got != tc.want {
			t.Errorf("antecedentEntity(%q) = %q, want %q", tc.rel, got, tc.want)
		}
	}

	// Legacy date entities already stored in SQLite must never expand follow-ups.
	legacy := []recentEntity{{Term: "2026-10", Turn: 1, Weight: 0.8}, {Term: "watchtower", Turn: 1, Weight: 0.8}}
	terms := expansionTerms("ok allora lasciamo docker", 2, legacy)
	for _, term := range terms {
		if term == "2026-10" {
			t.Fatalf("date stem must never be emitted by expansionTerms: %v", terms)
		}
	}

	// End-to-end: recalling decisions/2026-10.md must not poison turn 2 with "2026-10".
	extra := map[string]string{
		"decisions/2026-10.md":       "---\nstatus: active\nupdated: 2026-10-29\n---\n# Decisioni 2026-10\n\n- 2026-10-20 podman valutato come alternativa.\n",
		"clients/october-noise.md":   "---\nstatus: active\nupdated: 2026-10-20\n---\n# October Noise\n\nCampagna 2026-10-20 report ADV 2026-10-20 invio 2026-10-20.\n",
		"infra/watchtower/regole.md": "---\nstatus: active\nupdated: 2026-11-30\n---\n# Watchtower Regole\n\nDocker rootless installato come utente con docker.service.\n",
	}
	cfg, st, root := sessionVault(t, extra)
	_ = runTurn(t, cfg, st, root, "conv-date-loop", "podman alternativa valutata")
	var ents string
	_ = st.DB.QueryRow(`SELECT recent_entities_json FROM hook_session_state WHERE session_id = 'conv-date-loop'`).Scan(&ents)
	if strings.Contains(ents, "2026-10") {
		t.Fatalf("decisions/2026-10.md poisoned recent_entities_json: %s", ents)
	}
	out2 := runTurn(t, cfg, st, root, "conv-date-loop", "ok allora lasciamo docker")
	if strings.Contains(out2, "october-noise.md") {
		t.Fatalf("turn 2 was poisoned by 2026-10 date expansion: %q", out2)
	}
	if !strings.Contains(out2, "infra/watchtower/regole.md") {
		t.Fatalf("turn 2 should recall docker note, got %q", out2)
	}
}
