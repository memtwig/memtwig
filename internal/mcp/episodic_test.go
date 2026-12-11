package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/episodic"
	"github.com/memtwig/memtwig/internal/index"
	"github.com/memtwig/memtwig/internal/scope"
)

// --- local episodic fixture ---------------------------------------------------

func newEpisodeLocalServer(t *testing.T) (*Server, string, string, string) {
	t.Helper()
	tmp := t.TempDir()
	direct := filepath.Join(tmp, "personal")
	org := filepath.Join(tmp, "org")
	ro := filepath.Join(tmp, "archive")
	for _, d := range []string{direct, org, ro} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Default()
	cfg.Vaults["personal"] = config.VaultConfig{Path: direct, Kind: "personal", DefaultWrite: "direct", AlwaysInclude: []string{"**"}}
	cfg.Vaults["org"] = config.VaultConfig{Path: org, Kind: "org", DefaultWrite: "propose", MatchPaths: []string{org + "/**"}}
	cfg.Vaults["archive"] = config.VaultConfig{Path: ro, Kind: "personal", DefaultWrite: "readonly"}
	st, err := index.Open(filepath.Join(tmp, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.RebuildOrUpdate(context.Background(), cfg, true); err != nil {
		t.Fatal(err)
	}
	return &Server{Cfg: cfg, Store: st, Cwd: tmp, Version: "test"}, direct, org, ro
}

func episodeJSONMap(t *testing.T, out toolOut) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(out.text()), &m); err != nil {
		t.Fatalf("episode tool must return JSON, got %q: %v", out.text(), err)
	}
	return m
}

func episodeSpans(t *testing.T, m map[string]any) []map[string]any {
	t.Helper()
	raw, ok := m["spans"].([]any)
	if !ok {
		t.Fatalf("spans missing/not a list: %v", m)
	}
	out := make([]map[string]any, 0, len(raw))
	for _, v := range raw {
		if sm, ok := v.(map[string]any); ok {
			out = append(out, sm)
		}
	}
	return out
}

func TestLocalEpisodeToolsFlow(t *testing.T) {
	s, direct, orgDir, _ := newEpisodeLocalServer(t)

	// add: first episode, no pending block yet.
	out := callTool(t, s, "memory_episode_add", map[string]any{"vault": "personal", "date": "2026-12-01", "text": "Deploy on Friday to orione"})
	if out.IsError {
		t.Fatalf("add 1: %s", out.text())
	}
	m := episodeJSONMap(t, out)
	ep, _ := m["episode"].(map[string]any)
	if m["vault"] != "personal" || m["scope"] != "default" || m["total"] != float64(1) || ep["idx"] != float64(0) {
		t.Fatalf("add 1 payload: %+v", m)
	}
	if m["pending"] != nil {
		t.Fatalf("single episode must not close a pending block: %+v", m["pending"])
	}

	// add: second episode closes [0,2) with inputs for inline compression.
	out = callTool(t, s, "memory_episode_add", map[string]any{"text": "Restarted the cache warmup job"})
	if out.IsError {
		t.Fatalf("add 2: %s", out.text())
	}
	m = episodeJSONMap(t, out)
	pending, _ := m["pending"].(map[string]any)
	if pending == nil || pending["start"] != float64(0) || pending["end"] != float64(2) {
		t.Fatalf("add 2 must return the just-closed pending block: %+v", m)
	}
	inputs, _ := pending["inputs"].([]any)
	if len(inputs) != 2 || inputs[0] != "Deploy on Friday to orione" {
		t.Fatalf("pending inputs: %+v", pending)
	}
	if pc, _ := m["pending_compression"].(map[string]any); pc == nil || pc["end"] != float64(2) {
		t.Fatalf("pending_compression alias missing: %+v", m)
	}

	// SQLite sync: episode rows exist without any rebuild.
	var epCount int
	if err := s.Store.DB.QueryRow(`SELECT COUNT(*) FROM episodes WHERE vault_id='personal' AND scope='default'`).Scan(&epCount); err != nil || epCount != 2 {
		t.Fatalf("synced episode rows=%d err=%v", epCount, err)
	}

	// Scope isolation inside the vault.
	out = callTool(t, s, "memory_episode_add", map[string]any{"scope": "work", "text": "workscope only fact"})
	if out.IsError {
		t.Fatalf("add work scope: %s", out.text())
	}
	workTl := episodeJSONMap(t, callTool(t, s, "memory_episode_timeline", map[string]any{"vault": "personal", "scope": "work"}))
	if workTl["total"] != float64(1) {
		t.Fatalf("work scope total: %+v", workTl)
	}

	// timeline (default scope): wrapped rendered output, pending_count, spans.
	out = callTool(t, s, "memory_episode_timeline", map[string]any{"vault": "personal", "budget": 20})
	if out.IsError {
		t.Fatalf("timeline: %s", out.text())
	}
	m = episodeJSONMap(t, out)
	if m["total"] != float64(2) || m["pending_count"] != float64(1) {
		t.Fatalf("timeline totals: %+v", m)
	}
	if np, _ := m["next_pending"].(map[string]any); np == nil || np["start"] != float64(0) || np["end"] != float64(2) {
		t.Fatalf("timeline next_pending: %+v", m["next_pending"])
	}
	rendered, _ := m["rendered"].(string)
	if !strings.Contains(rendered, "<memtwig_episodic_memory") || !strings.Contains(rendered, "Deploy on Friday to orione") || strings.Contains(rendered, "workscope only fact") {
		t.Fatalf("rendered timeline wrong:\n%s", rendered)
	}
	spans := episodeSpans(t, m)
	if len(spans) != 2 || spans[0]["text"] != "Deploy on Friday to orione" || spans[1]["text"] != "Restarted the cache warmup job" {
		t.Fatalf("timeline spans: %+v", spans)
	}
	if scopes, _ := m["scopes"].([]any); len(scopes) != 2 {
		t.Fatalf("timeline scopes must list default+work: %+v", m["scopes"])
	}

	// compress [0,2): node written, no next pending at total=2.
	out = callTool(t, s, "memory_episode_compress", map[string]any{"vault": "personal", "start": 0, "end": 2, "summary": "Friday deploy to orione plus cache warmup"})
	if out.IsError {
		t.Fatalf("compress: %s", out.text())
	}
	m = episodeJSONMap(t, out)
	node, _ := m["node"].(map[string]any)
	if node["summary"] != "Friday deploy to orione plus cache warmup" || node["mode"] != "raw" {
		t.Fatalf("compress node: %+v", node)
	}
	if m["next_pending"] != nil {
		t.Fatalf("next_pending must be null after [0,2): %+v", m["next_pending"])
	}

	// zoom returns the two leaf children.
	m = episodeJSONMap(t, callTool(t, s, "memory_episode_zoom", map[string]any{"vault": "personal", "start": 0, "end": 2}))
	spans = episodeSpans(t, m)
	if len(spans) != 2 || spans[0]["start"] != float64(0) || spans[1]["end"] != float64(2) {
		t.Fatalf("zoom children: %+v", spans)
	}

	// forget the block summary: invalidated=[0,2), block pending again.
	m = episodeJSONMap(t, callTool(t, s, "memory_episode_forget", map[string]any{"vault": "personal", "start": 0, "end": 2}))
	inv, _ := m["invalidated"].([]any)
	if len(inv) != 1 {
		t.Fatalf("forget block invalidated: %+v", m["invalidated"])
	}

	// forget leaf 0: zoom shows the forgotten marker.
	out = callTool(t, s, "memory_episode_forget", map[string]any{"vault": "personal", "start": 0, "end": 1})
	if out.IsError {
		t.Fatalf("forget leaf: %s", out.text())
	}
	m = episodeJSONMap(t, callTool(t, s, "memory_episode_zoom", map[string]any{"vault": "personal", "start": 0, "end": 1}))
	spans = episodeSpans(t, m)
	if len(spans) != 1 || spans[0]["forgotten"] != true || !strings.Contains(fmt.Sprint(spans[0]["text"]), "forgotten") {
		t.Fatalf("forgotten leaf zoom: %+v", spans)
	}
	var forgotten int
	if err := s.Store.DB.QueryRow(`SELECT COUNT(*) FROM episodes WHERE vault_id='personal' AND forgotten=1`).Scan(&forgotten); err != nil || forgotten != 1 {
		t.Fatalf("synced forgotten rows=%d err=%v", forgotten, err)
	}
	_ = direct

	// Validation errors.
	if out := callTool(t, s, "memory_episode_add", map[string]any{"vault": "personal", "text": strings.Repeat("x", 281)}); !out.IsError {
		t.Fatalf("overlong episode must fail")
	}
	if out := callTool(t, s, "memory_episode_add", map[string]any{"vault": "personal", "date": "01/12/2026", "text": "bad date episode"}); !out.IsError {
		t.Fatalf("bad date must fail")
	}
	if out := callTool(t, s, "memory_episode_compress", map[string]any{"vault": "personal", "start": 1, "end": 3, "summary": "not dyadic"}); !out.IsError {
		t.Fatalf("non-dyadic compress must fail")
	}
	if out := callTool(t, s, "memory_episode_zoom", map[string]any{"vault": "personal", "start": 0}); !out.IsError {
		t.Fatalf("zoom without end must fail")
	}
	if !strings.Contains(ServerInstructions, "memory_episode_add") || !strings.Contains(ServerInstructions, "memory_episode_timeline") {
		t.Fatal("ServerInstructions must mention the episodic tools")
	}
	_ = orgDir
}

func TestLocalEpisodeToolsVaultIsolationAndWriteGuards(t *testing.T) {
	s, direct, orgDir, _ := newEpisodeLocalServer(t)
	if _, err := episodic.Add(direct, "default", "2026-12-01", "personalsecret episode fact"); err != nil {
		t.Fatal(err)
	}
	if _, err := episodic.Add(orgDir, "default", "2026-12-01", "orgsecret episode fact"); err != nil {
		t.Fatal(err)
	}

	// Writes require direct vaults: propose and readonly vaults refuse.
	if out := callTool(t, s, "memory_episode_add", map[string]any{"vault": "org", "text": "must not land"}); !out.IsError || !strings.Contains(out.text(), "default_write") {
		t.Fatalf("propose vault add must refuse: %+v", out)
	}
	if out := callTool(t, s, "memory_episode_add", map[string]any{"vault": "archive", "text": "must not land"}); !out.IsError {
		t.Fatalf("readonly vault add must refuse: %+v", out)
	}
	if out := callTool(t, s, "memory_episode_forget", map[string]any{"vault": "org", "start": 0, "end": 1}); !out.IsError {
		t.Fatalf("propose vault forget must refuse: %+v", out)
	}

	// Reads honour explicit vaults in scope, without leaking the other vault.
	m := episodeJSONMap(t, callTool(t, s, "memory_episode_timeline", map[string]any{"vault": "personal"}))
	if !strings.Contains(fmt.Sprint(m["rendered"]), "personalsecret") || strings.Contains(fmt.Sprint(m["rendered"]), "orgsecret") {
		t.Fatalf("personal timeline leaked org episodes: %+v", m["rendered"])
	}
	m = episodeJSONMap(t, callTool(t, s, "memory_episode_timeline", map[string]any{"vault": "org"}))
	if !strings.Contains(fmt.Sprint(m["rendered"]), "orgsecret") {
		t.Fatalf("org timeline missing org episodes: %+v", m["rendered"])
	}

	// Forced scope (RBAC-style): org is not in scope at all.
	s.ForcedActiveVaults = []scope.ActiveVault{{Name: "personal", Config: s.Cfg.Vaults["personal"], FullAccess: true}}
	out := callTool(t, s, "memory_episode_timeline", map[string]any{"vault": "org"})
	if !out.IsError || !strings.Contains(out.text(), "not in current scope") {
		t.Fatalf("out-of-scope vault must be refused: %+v", out)
	}
	out = callTool(t, s, "memory_episode_add", map[string]any{"vault": "org", "text": "must not land either"})
	if !out.IsError {
		t.Fatalf("out-of-scope add must refuse: %+v", out)
	}
	// Unnamed timeline resolves to the forced personal vault only.
	m = episodeJSONMap(t, callTool(t, s, "memory_episode_timeline", map[string]any{}))
	if m["vault"] != "personal" || strings.Contains(fmt.Sprint(m["rendered"]), "orgsecret") {
		t.Fatalf("forced-scope timeline leaked: %+v", m)
	}
}

func TestLocalEpisodeToolsRBAC(t *testing.T) {
	s, direct, _, _ := newEpisodeLocalServer(t)
	for _, text := range []string{"rbac episode one", "rbac episode two"} {
		if _, err := episodic.Add(direct, "default", "2026-12-01", text); err != nil {
			t.Fatal(err)
		}
	}
	toolNames := func() map[string]bool {
		tools, _ := listTools(t, s)
		names := map[string]bool{}
		for _, tl := range tools {
			names[tl.Name] = true
		}
		return names
	}

	s.PrincipalRole = RoleReader
	names := toolNames()
	if !names["memory_episode_timeline"] || !names["memory_episode_zoom"] {
		t.Fatalf("reader must see timeline/zoom: %v", names)
	}
	if names["memory_episode_add"] || names["memory_episode_compress"] || names["memory_episode_forget"] {
		t.Fatalf("reader must not see episode writes: %v", names)
	}
	if out := callTool(t, s, "memory_episode_add", map[string]any{"vault": "personal", "text": "reader write"}); !out.IsError || !strings.Contains(out.text(), "forbidden") {
		t.Fatalf("reader add must be forbidden: %+v", out)
	}
	if out := callTool(t, s, "memory_episode_timeline", map[string]any{"vault": "personal"}); out.IsError || !strings.Contains(out.text(), "rbac episode one") {
		t.Fatalf("reader timeline must work: %+v", out)
	}

	s.PrincipalRole = RoleProposer
	names = toolNames()
	if names["memory_episode_add"] || names["memory_episode_compress"] || names["memory_episode_forget"] {
		t.Fatalf("proposer must not see episode writes: %v", names)
	}
	if out := callTool(t, s, "memory_episode_compress", map[string]any{"vault": "personal", "start": 0, "end": 2, "summary": "proposer summary"}); !out.IsError {
		t.Fatalf("proposer compress must be forbidden: %+v", out)
	}
	if out := callTool(t, s, "memory_episode_zoom", map[string]any{"vault": "personal", "start": 0, "end": 2}); out.IsError {
		t.Fatalf("proposer zoom must work: %+v", out)
	}

	s.PrincipalRole = RoleWriter
	if out := callTool(t, s, "memory_episode_compress", map[string]any{"vault": "personal", "start": 0, "end": 2, "summary": "writer summary"}); out.IsError {
		t.Fatalf("writer compress must work: %+v", out)
	}
}

// --- cloud consumer episode tool ----------------------------------------------

func cloudStructuredMap(t *testing.T, out toolOut) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(out.StructuredContent, &m); err != nil {
		t.Fatalf("structured content: %v (%s)", err, out.StructuredContent)
	}
	return m
}

func TestCloudEpisodeToolReadWriteFlow(t *testing.T) {
	s, root := newCloudServer(t, false)
	if !isCloudConsumerTool("episode") {
		t.Fatal("episode must be a cloud consumer tool")
	}
	_ = root

	out := callTool(t, s, "episode", map[string]any{"action": "add", "text": "Kayak trip planned for June"})
	if out.IsError {
		t.Fatalf("episode add 1: %s", out.text())
	}
	sc := cloudStructuredMap(t, out)
	if sc["action"] != "add" || sc["scope"] != "default" || sc["total"] != float64(1) || sc["pending_compression"] != nil {
		t.Fatalf("episode add 1 structured: %+v", sc)
	}

	out = callTool(t, s, "episode", map[string]any{"action": "add", "text": "Booked Dolomites lake houses"})
	if out.IsError {
		t.Fatalf("episode add 2: %s", out.text())
	}
	sc = cloudStructuredMap(t, out)
	pc, _ := sc["pending_compression"].(map[string]any)
	if pc == nil || pc["start"] != float64(0) || pc["end"] != float64(2) {
		t.Fatalf("episode add 2 must surface pending_compression: %+v", sc)
	}
	if inputs, _ := pc["inputs"].([]any); len(inputs) != 2 {
		t.Fatalf("pending_compression inputs: %+v", pc)
	}
	if !strings.Contains(out.text(), "Pending compression [0,2)") {
		t.Fatalf("episode add 2 text must point at inline compression: %s", out.text())
	}

	out = callTool(t, s, "episode", map[string]any{"action": "timeline", "budget": 20})
	if out.IsError {
		t.Fatalf("episode timeline: %s", out.text())
	}
	sc = cloudStructuredMap(t, out)
	if sc["total"] != float64(2) || sc["pending_count"] != float64(1) {
		t.Fatalf("episode timeline structured: %+v", sc)
	}
	if !strings.Contains(out.text(), "Kayak trip planned") {
		t.Fatalf("episode timeline text missing episode: %s", out.text())
	}

	out = callTool(t, s, "episode", map[string]any{"action": "zoom", "start": 0, "end": 2})
	if out.IsError {
		t.Fatalf("episode zoom: %s", out.text())
	}
	sc = cloudStructuredMap(t, out)
	if spans := episodeSpans(t, sc); len(spans) != 2 {
		t.Fatalf("episode zoom spans: %+v", spans)
	}

	out = callTool(t, s, "episode", map[string]any{"action": "compress", "start": 0, "end": 2, "summary": "Kayak trip and houses booked"})
	if out.IsError {
		t.Fatalf("episode compress: %s", out.text())
	}
	sc = cloudStructuredMap(t, out)
	node, _ := sc["node"].(map[string]any)
	if node["summary"] != "Kayak trip and houses booked" || sc["pending_compression"] != nil {
		t.Fatalf("episode compress structured: %+v", sc)
	}

	out = callTool(t, s, "episode", map[string]any{"action": "forget", "start": 0, "end": 2})
	if out.IsError {
		t.Fatalf("episode forget: %s", out.text())
	}
	sc = cloudStructuredMap(t, out)
	if inv, _ := sc["invalidated"].([]any); len(inv) != 1 {
		t.Fatalf("episode forget invalidated: %+v", sc)
	}

	if out := callTool(t, s, "episode", map[string]any{"action": "add", "scope": "bad scope!", "text": "x"}); !out.IsError {
		t.Fatalf("invalid scope must fail")
	}
	if out := callTool(t, s, "episode", map[string]any{"action": "bogus"}); !out.IsError {
		t.Fatalf("unknown action must fail")
	}
	if out := callTool(t, s, "episode", map[string]any{"action": "add", "text": strings.Repeat("y", 281)}); !out.IsError {
		t.Fatalf("overlong episode text must fail")
	}
}

func TestCloudEpisodeToolReadOnlySurface(t *testing.T) {
	s, root := newCloudServer(t, true)
	for i := 0; i < 2; i++ {
		if _, err := episodic.Add(root, "default", "2026-12-01", fmt.Sprintf("readonly seeded episode %d", i)); err != nil {
			t.Fatal(err)
		}
	}

	// Tool definition: only timeline/zoom actions, readOnlyHint=true.
	tools, _ := listTools(t, s)
	var epTool *listedTool
	for i := range tools {
		if tools[i].Name == "episode" {
			epTool = &tools[i]
		}
	}
	if epTool == nil {
		t.Fatalf("read-only surface must include episode: %+v", tools)
	}
	if epTool.Annotations["readOnlyHint"] != true {
		t.Fatalf("read-only episode annotations: %+v", epTool.Annotations)
	}
	r := rpc(t, s, "tools/list", map[string]any{})
	var listed struct {
		Tools []struct {
			Name        string `json:"name"`
			InputSchema struct {
				Properties map[string]struct {
					Enum []string `json:"enum"`
				} `json:"properties"`
			} `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(r.Result, &listed); err != nil {
		t.Fatal(err)
	}
	for _, tl := range listed.Tools {
		if tl.Name == "episode" {
			enum := tl.InputSchema.Properties["action"].Enum
			if len(enum) != 2 || enum[0] != "timeline" || enum[1] != "zoom" {
				t.Fatalf("read-only episode actions must be [timeline zoom], got %v", enum)
			}
		}
	}

	if out := callTool(t, s, "episode", map[string]any{"action": "add", "text": "must not land"}); !out.IsError || !strings.Contains(out.text(), "read-only") {
		t.Fatalf("read-only episode add must fail cleanly: %+v", out)
	}
	if out := callTool(t, s, "episode", map[string]any{"action": "compress", "start": 0, "end": 2, "summary": "nope"}); !out.IsError {
		t.Fatalf("read-only episode compress must fail: %+v", out)
	}
	out := callTool(t, s, "episode", map[string]any{"action": "timeline"})
	if out.IsError || !strings.Contains(out.text(), "readonly seeded episode 1") {
		t.Fatalf("read-only episode timeline must work: %+v", out)
	}
	if out := callTool(t, s, "episode", map[string]any{"action": "zoom", "start": 0, "end": 2}); out.IsError {
		t.Fatalf("read-only episode zoom must work: %+v", out)
	}
}

func TestCloudRememberEpisodeKind(t *testing.T) {
	s, root := newCloudServer(t, false)

	out := callTool(t, s, "remember", map[string]any{"content": "Planned the June kayak trip", "kind": "episode", "topic": "trips"})
	if out.IsError {
		t.Fatalf("remember episode 1: %s", out.text())
	}
	sc := cloudStructuredMap(t, out)
	items, _ := sc["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("remember items: %+v", sc)
	}
	item0, _ := items[0].(map[string]any)
	if item0["kind"] != "episode" || item0["scope"] != "trips" || item0["status"] != "saved" {
		t.Fatalf("remember episode item: %+v", item0)
	}
	st, err := episodic.LoadState(root, "trips")
	if err != nil || st.Total != 1 || st.Episodes[0].Text != "Planned the June kayak trip" {
		t.Fatalf("episodic log after remember: total=%d err=%v", st.Total, err)
	}

	// Second episode in the same scope closes [0,2): pending_compression both
	// per-item and top-level.
	out = callTool(t, s, "remember", map[string]any{
		"items": []map[string]any{
			{"content": "Booked the lake houses", "kind": "episode", "topic": "trips"},
		},
	})
	if out.IsError {
		t.Fatalf("remember episode 2: %s", out.text())
	}
	sc = cloudStructuredMap(t, out)
	items, _ = sc["items"].([]any)
	item0, _ = items[0].(map[string]any)
	pc, _ := item0["pending_compression"].(map[string]any)
	if pc == nil || pc["start"] != float64(0) || pc["end"] != float64(2) {
		t.Fatalf("remember episode pending_compression missing: %+v", item0)
	}
	if top, _ := sc["pending_compression"].(map[string]any); top == nil || top["end"] != float64(2) {
		t.Fatalf("remember top-level pending_compression missing: %+v", sc)
	}

	// Invalid scope topic falls back to the default scope.
	out = callTool(t, s, "remember", map[string]any{"content": "Default scope episode fact", "kind": "episode", "topic": "Not A Scope!"})
	if out.IsError {
		t.Fatalf("remember episode default scope: %s", out.text())
	}
	if st, err := episodic.LoadState(root, "default"); err != nil || st.Total != 1 {
		t.Fatalf("default scope log: total=%d err=%v", st.Total, err)
	}

	// Overlong episode content fails per-item without touching the log.
	out = callTool(t, s, "remember", map[string]any{"content": strings.Repeat("z", 300), "kind": "episode"})
	sc = cloudStructuredMap(t, out)
	items, _ = sc["items"].([]any)
	item0, _ = items[0].(map[string]any)
	if item0["status"] != "error" {
		t.Fatalf("overlong remember episode must error per-item: %+v", item0)
	}
	if st, _ := episodic.LoadState(root, "default"); st.Total != 1 {
		t.Fatalf("failed episode must not be appended: total=%d", st.Total)
	}
}

func TestCloudGetContextIncludesEpisodicTimeline(t *testing.T) {
	s, root := newCloudServer(t, false)
	for i := 0; i < 3; i++ {
		if _, err := episodic.Add(root, "default", "2026-12-01", fmt.Sprintf("snapshotepisode fact %d about the Turin office", i)); err != nil {
			t.Fatal(err)
		}
	}
	snap := BuildWorkingSnapshot(root, time.Now())
	if !strings.Contains(snap, "## E. Episodic timeline") || !strings.Contains(snap, "snapshotepisode fact 2") {
		t.Fatalf("working snapshot missing episodic block:\n%s", snap)
	}
	if len(snap) > MaxWorkingSnapshotBytes {
		t.Fatalf("snapshot exceeds cap: %d", len(snap))
	}
	out := callTool(t, s, "get_context", map[string]any{})
	if !strings.Contains(out.text(), "## E. Episodic timeline") || !strings.Contains(out.text(), "snapshotepisode fact 0") {
		t.Fatalf("get_context missing episodic block:\n%s", out.text())
	}

	// No episodes -> no E block.
	_, emptyRoot := newCloudServer(t, false)
	if snap := BuildWorkingSnapshot(emptyRoot, time.Now()); strings.Contains(snap, "## E. Episodic timeline") {
		t.Fatalf("empty vault must not grow an episodic block:\n%s", snap)
	}
}
