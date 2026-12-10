package cloud

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/curator"
)

func seedVaultFiles(t *testing.T, ctx context.Context, tm *TenantManager, tenantID string, files map[string]string) {
	t.Helper()
	if err := tm.WithTenant(ctx, tenantID, TenantOptions{}, func(tc *TenantContext) error {
		for rel, content := range files {
			abs := filepath.Join(tc.VaultDir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func readVaultFileCI(t *testing.T, ctx context.Context, tm *TenantManager, tenantID, rel string) string {
	t.Helper()
	var out string
	_ = tm.WithTenant(ctx, tenantID, TenantOptions{}, func(tc *TenantContext) error {
		b, err := os.ReadFile(filepath.Join(tc.VaultDir, filepath.FromSlash(rel)))
		if err == nil {
			out = string(b)
		}
		return nil
	})
	return out
}

type curatorRunsResp struct {
	Runs []struct {
		ID           string   `json:"id"`
		Status       string   `json:"status"`
		CommitSHA    string   `json:"commit_sha"`
		SummaryMD    string   `json:"summary_md"`
		FilesTouched []string `json:"files_touched"`
	} `json:"runs"`
	ActiveJob *struct {
		Status    string `json:"status"`
		CreatedAt string `json:"created_at"`
	} `json:"active_job"`
}

func getCuratorRuns(t *testing.T, srv *CloudServer, cookie *http.Cookie) curatorRunsResp {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/curator/runs", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /curator/runs: %d %s", rec.Code, rec.Body.String())
	}
	var resp curatorRunsResp
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		// active_job:null must also decode; if typed decode failed, surface raw.
		t.Fatalf("unmarshal curator runs: %v (%s)", err, rec.Body.String())
	}
	if resp.Runs == nil {
		resp.Runs = []struct {
			ID           string   `json:"id"`
			Status       string   `json:"status"`
			CommitSHA    string   `json:"commit_sha"`
			SummaryMD    string   `json:"summary_md"`
			FilesTouched []string `json:"files_touched"`
		}{}
	}
	return resp
}

// Manual POST /curator/run on a clean (non-dirty) tenant: enqueues, shows
// active_job, executes, records a completed run with files_touched.
func TestManualCuratorRunOnCleanTenantVisibleAndEnriched(t *testing.T) {
	ctx := context.Background()
	origin := "https://staging.memtwig.com"
	srv, store, sess, tm, workers := newPanelTestServer(t, 10*1024*1024, config.EmbeddingsConfig{Provider: "none"}, true, nil)

	u, tenant, err := store.CreateUserWithTenant(ctx, "clean@example.com", "Clean", 40, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	sessRec := httptest.NewRecorder()
	if _, _, err := sess.CreateSession(ctx, sessRec, u.ID, tenant.ID); err != nil {
		t.Fatal(err)
	}
	cookie := sessRec.Result().Cookies()[0]

	oversize := "---\nstatus: active\nupdated: 2026-12-01\n---\n# Diario\n\n## Storia\n" +
		strings.Repeat("- [2026-01-01 · log] voce di diario lunga per superare il limite di dimensione della nota.\n", 120)
	seedVaultFiles(t, ctx, tm, tenant.ID, map[string]string{
		"projects/diario.md": oversize,
		"projects/alpha.md":  "---\nstatus: active\nupdated: 2026-12-01\n---\n# Alpha\n\nPublic fact.\n",
	})
	// Clean tenant: files seeded directly, nobody marked it dirty.
	if got, _ := store.GetTenantByID(ctx, tenant.ID); got.DirtySince != nil {
		t.Fatalf("precondition: tenant must start clean, dirty_since=%v", got.DirtySince)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/curator/run", nil)
	req.Header.Set("Origin", origin)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST /curator/run on clean tenant: got %d (%s), want 202", rec.Code, rec.Body.String())
	}
	if got, _ := store.GetTenantByID(ctx, tenant.ID); got.DirtySince == nil {
		t.Fatal("handleCuratorRun must mark the tenant dirty before enqueueing")
	}

	before := getCuratorRuns(t, srv, cookie)
	if before.ActiveJob == nil || before.ActiveJob.Status != "queued" {
		t.Fatalf("active_job before processing = %+v, want queued job", before.ActiveJob)
	}
	if _, err := time.Parse(time.RFC3339, before.ActiveJob.CreatedAt); err != nil {
		t.Fatalf("active_job.created_at not RFC3339: %q (%v)", before.ActiveJob.CreatedAt, err)
	}

	for i := 0; i < 5; i++ {
		if ok, err := workers.ProcessOnce(ctx, "wrk-manual"); err != nil {
			t.Fatalf("ProcessOnce: %v", err)
		} else if !ok {
			break
		}
	}

	after := getCuratorRuns(t, srv, cookie)
	if after.ActiveJob != nil {
		t.Fatalf("active_job after processing = %+v, want null", after.ActiveJob)
	}
	if len(after.Runs) == 0 {
		t.Fatal("no CuratorRun recorded for manual run on clean tenant")
	}
	latest := after.Runs[0]
	if latest.Status != "completed" {
		t.Fatalf("run status = %q, want completed (summary %q)", latest.Status, latest.SummaryMD)
	}
	if latest.CommitSHA == "" {
		t.Fatalf("run with an oversize split must carry a commit sha: %+v", latest)
	}
	foundBig := false
	for _, f := range latest.FilesTouched {
		if f == "projects/diario.md" {
			foundBig = true
		}
	}
	if !foundBig {
		t.Fatalf("files_touched = %v, want projects/diario.md from diff-tree", latest.FilesTouched)
	}
	if latest.FilesTouched == nil {
		t.Fatal("files_touched must be [] not null")
	}
}

// A curate job that lands with DirtySince == nil still executes and finalizes
// a completed run with a clear no-changes summary.
func TestRunCurateJobWithoutDirtyRecordsCompletedRun(t *testing.T) {
	ctx := context.Background()
	store := NewMemStore()
	tm, err := NewTenantManager(TenantManagerConfig{DataRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tm.Close() }()
	now := time.Now().UTC()
	_, tenant, err := store.CreateUserWithTenant(ctx, "nodirty@example.com", "ND", DefaultMaxTenants, now)
	if err != nil {
		t.Fatal(err)
	}
	seedVaultFiles(t, ctx, tm, tenant.ID, map[string]string{
		"projects/alpha.md": "---\nstatus: active\nupdated: 2026-12-01\n---\n# Alpha\n\nNothing to change.\n",
	})
	pool, err := NewWorkerPool(WorkerPoolConfig{Store: store, Tenants: tm})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.EnqueueCurateJob(ctx, tenant.ID); err != nil {
		t.Fatal(err)
	}
	if ok, err := pool.ProcessOnce(ctx, "wrk-nodirty"); !ok || err != nil {
		t.Fatalf("ProcessOnce ok=%v err=%v", ok, err)
	}
	runs, err := store.ListCuratorRuns(ctx, tenant.ID, 10)
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs = %+v err=%v, want exactly one recorded run", runs, err)
	}
	run := runs[0]
	if run.Status != "completed" {
		t.Fatalf("run status = %q, want completed", run.Status)
	}
	if !strings.HasPrefix(run.SummaryMD, "No changes needed; vault is up to date.") {
		t.Fatalf("summary = %q, want no-changes summary", run.SummaryMD)
	}
	if !strings.Contains(run.SummaryMD, "Indexed 1 notes") {
		t.Fatalf("summary = %q, want indexed note count", run.SummaryMD)
	}
}

// Store-level active job lookup (memstore; pgstore shares the ordering contract).
func TestGetActiveJobQueuedThenCompleted(t *testing.T) {
	ctx := context.Background()
	store := NewMemStore()
	now := time.Now().UTC()
	_, tenant, err := store.CreateUserWithTenant(ctx, "aj@example.com", "AJ", DefaultMaxTenants, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.GetActiveJob(ctx, tenant.ID, "curate"); ok || err != nil {
		t.Fatalf("empty store: ok=%v err=%v", ok, err)
	}
	pool, err := NewWorkerPool(WorkerPoolConfig{Store: store, Tenants: mustTenantManager(t)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.EnqueueCurateJob(ctx, tenant.ID); err != nil {
		t.Fatal(err)
	}
	job, ok, err := store.GetActiveJob(ctx, tenant.ID, "curate")
	if !ok || err != nil || job.Status != "queued" || job.Kind != "curate" {
		t.Fatalf("active job = %+v ok=%v err=%v", job, ok, err)
	}
}

func mustTenantManager(t *testing.T) *TenantManager {
	t.Helper()
	tm, err := NewTenantManager(TenantManagerConfig{DataRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tm.Close() })
	return tm
}

func TestIsPrivatePathTable(t *testing.T) {
	cases := map[string]bool{
		"private/secret-diary.md":                true,
		"private/sub/bar.md":                     true,
		"Private/secret.md":                      true,
		"PRIVATE/sub/bar.md":                     true,
		"private":                                true,
		"private.md":                             false,
		"projects/private/x.md":                  false, // only the TOP segment counts
		"projects/alpha.md":                      false,
		"personal:private/x.md":                  true,
		"/n/private/x.md":                        true,
		"https://app.memtwig.com/n/Private/x.md": true,
		"x/../../private/y.md":                   true,
		"":                                       false,
		"notes/readme.md":                        false,
	}
	for in, want := range cases {
		if got := isPrivatePath(in); got != want {
			t.Errorf("isPrivatePath(%q) = %v, want %v", in, got, want)
		}
	}
}

// Worker defense-in-depth filters: private pairs/profile sections never reach an LLM.
func TestWorkerPrivateFilters(t *testing.T) {
	pairs := []curator.CandidatePair{
		{NoteA: "projects/a.md", NoteB: "projects/b.md"},
		{NoteA: "private/secret.md", NoteB: "projects/b.md"},
		{NoteA: "projects/a.md", NoteB: "Private/case.md"},
	}
	got := filterPrivateCandidatePairs(append([]curator.CandidatePair(nil), pairs...))
	if len(got) != 1 || got[0].NoteA != "projects/a.md" {
		t.Fatalf("filtered pairs = %+v", got)
	}
	ctxIn := "=== projects/a.md ===\npublic fact\n\n=== private/secret.md ===\nSECRETTOKEN\n\n=== projects/b.md ===\nother\n"
	out := filterPrivateProfileContext(ctxIn)
	if strings.Contains(out, "SECRETTOKEN") || strings.Contains(out, "private/secret.md") {
		t.Fatalf("private profile section leaked:\n%s", out)
	}
	if !strings.Contains(out, "public fact") {
		t.Fatalf("public profile section lost:\n%s", out)
	}
	ev := filterPrivateHubEvidence([]curator.HubEvidence{
		{Source: "projects/a.md", Text: "ok"},
		{Source: "private/secret.md", Text: "SECRETTOKEN"},
	})
	if len(ev) != 1 {
		t.Fatalf("evidence = %+v", ev)
	}
}

// --- private/: Studio-visible, AI/MCP/curator-invisible ---------------------

const (
	privToken  = "zebrafennelsecret99"
	privCase   = "casevariantsecret77"
	publicTok  = "publiczebrafennel42"
	privOrigin = "https://mcp.memtwig.com"
)

func seedPrivateStack(t *testing.T, st *testStack, ctx context.Context, tenantID string) {
	t.Helper()
	seedVaultFiles(t, ctx, st.tenants, tenantID, map[string]string{
		"projects/public.md":      "---\nstatus: active\nupdated: 2026-12-01\n---\n# Public\n\n" + publicTok + " is a public fact.\n",
		"private/secret-diary.md": "---\nstatus: active\nupdated: 2026-12-01\n---\n# Secret Diary\n\n" + privToken + " diary entry.\n",
		"Private/case-diary.md":   "---\nstatus: active\nupdated: 2026-12-01\n---\n# Case Diary\n\n" + privCase + " entry.\n",
		"persona/profile.md":      "# Profile\n\nHuman text.\n",
	})
}

func panelDo(t *testing.T, st *testStack, cookie *http.Cookie, method, path, body, origin string) *httptest.ResponseRecorder {
	t.Helper()
	var rdr *strings.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	} else {
		rdr = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, rdr)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	rec := httptest.NewRecorder()
	st.server.ServeHTTP(rec, req)
	return rec
}

func TestPrivateNotesStudioVisibleButHiddenFromMCPAndCurator(t *testing.T) {
	ctx := context.Background()
	st := newTestStack(t, 10)
	cookie := st.signInViaMagicLink(t, "priv@example.com")
	u, err := st.store.GetUserByEmail(ctx, "priv@example.com")
	if err != nil {
		t.Fatal(err)
	}
	tenant, err := st.store.GetTenantByOwner(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	seedPrivateStack(t, st, ctx, tenant.ID)

	// --- Studio (owner) surface ---
	rec := panelDo(t, st, cookie, http.MethodGet, "/api/v1/notes", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET notes: %d %s", rec.Code, rec.Body.String())
	}
	var notesResp struct {
		Notes []struct {
			Path        string `json:"path"`
			InAIContext bool   `json:"in_ai_context"`
		} `json:"notes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &notesResp); err != nil {
		t.Fatal(err)
	}
	byPath := map[string]bool{}
	byPathSeen := map[string]bool{}
	for _, n := range notesResp.Notes {
		byPath[n.Path] = n.InAIContext
		byPathSeen[n.Path] = true
	}
	if !byPathSeen["private/secret-diary.md"] || byPath["private/secret-diary.md"] {
		t.Fatalf("private note in Studio list = %+v, want present with in_ai_context=false", byPath)
	}
	if !byPathSeen["Private/case-diary.md"] || byPath["Private/case-diary.md"] {
		t.Fatalf("case-variant private note = %+v, want present with in_ai_context=false", byPath)
	}
	if !byPathSeen["projects/public.md"] || !byPath["projects/public.md"] {
		t.Fatalf("public note = %+v, want present with in_ai_context=true", byPath)
	}

	rec = panelDo(t, st, cookie, http.MethodGet, "/api/v1/note?path=private/secret-diary.md", "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), privToken) || !strings.Contains(rec.Body.String(), `"in_ai_context":false`) {
		t.Fatalf("GET private note: %d %s", rec.Code, rec.Body.String())
	}

	// Studio search finds private notes (index supplement).
	rec = panelDo(t, st, cookie, http.MethodGet, "/api/v1/search?q="+privToken, "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "private/secret-diary.md") {
		t.Fatalf("Studio search must find private note: %d %s", rec.Code, rec.Body.String())
	}
	// Studio graph includes the private node, flagged out of AI context.
	rec = panelDo(t, st, cookie, http.MethodGet, "/api/v1/graph", "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "private/secret-diary.md") || !strings.Contains(rec.Body.String(), `"in_ai_context":false`) {
		t.Fatalf("Studio graph private node: %d %s", rec.Code, rec.Body.String())
	}

	// Move into a not-yet-existing private subfolder (parent auto-created), then back.
	rec = panelDo(t, st, cookie, http.MethodPost, "/api/v1/note/move", `{"from":"private/secret-diary.md","to":"private/sub/moved-diary.md"}`, privOrigin)
	if rec.Code != http.StatusOK {
		t.Fatalf("move into private/sub: %d %s", rec.Code, rec.Body.String())
	}
	rec = panelDo(t, st, cookie, http.MethodGet, "/api/v1/note?path=private/sub/moved-diary.md", "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), privToken) {
		t.Fatalf("moved private note GET: %d %s", rec.Code, rec.Body.String())
	}
	rec = panelDo(t, st, cookie, http.MethodGet, "/api/v1/note?path=private/secret-diary.md", "", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("old private path after move: %d %s", rec.Code, rec.Body.String())
	}
	rec = panelDo(t, st, cookie, http.MethodPost, "/api/v1/note/move", `{"from":"private/sub/moved-diary.md","to":"private/secret-diary.md"}`, privOrigin)
	if rec.Code != http.StatusOK {
		t.Fatalf("move back: %d %s", rec.Code, rec.Body.String())
	}

	// --- Cloud MCP surface ---
	tok, err := st.oauth.MintAccessToken(u.ID, tenant.ID, "mcp:read mcp:write", privOrigin+"/mcp")
	if err != nil {
		t.Fatal(err)
	}
	mcpCall := func(id int, name string, args map[string]any) (text string, isErr bool, raw string) {
		t.Helper()
		payload, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": id, "method": "tools/call",
			"params": map[string]any{"name": name, "arguments": args},
		})
		req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(string(payload)))
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		st.server.ServeHTTP(rec, req)
		raw = rec.Body.String()
		if rec.Code != http.StatusOK {
			t.Fatalf("MCP %s http %d: %s", name, rec.Code, raw)
		}
		var resp struct {
			Result struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
				IsError bool `json:"isError"`
			} `json:"result"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("MCP %s unmarshal: %v (%s)", name, err, raw)
		}
		if len(resp.Result.Content) > 0 {
			text = resp.Result.Content[0].Text
		}
		return text, resp.Result.IsError, raw
	}

	for _, tc := range []struct{ name, q string }{{"search", privToken}, {"memory_search", privToken}, {"search", privCase}, {"memory_search", privCase}} {
		_, isErr, raw := mcpCall(1, tc.name, map[string]any{"query": tc.q})
		if isErr {
			t.Fatalf("MCP %s(%s) unexpectedly errored: %s", tc.name, tc.q, raw)
		}
		// The cloud search tool echoes the query in its no-match text, so assert
		// on leaked paths/titles/snippets rather than the query token itself.
		if strings.Contains(raw, "secret-diary") || strings.Contains(raw, "case-diary") || strings.Contains(raw, "Secret Diary") || strings.Contains(raw, "Case Diary") || strings.Contains(raw, "diary entry") {
			t.Fatalf("MCP %s leaked private note for query %s: %s", tc.name, tc.q, raw)
		}
		if tc.name == "memory_search" && (strings.Contains(raw, privToken) || strings.Contains(raw, privCase)) {
			t.Fatalf("MCP memory_search leaked private snippet for %s: %s", tc.q, raw)
		}
	}

	// get_context: neither snapshot nor focus hits may contain private material.
	for i, args := range []map[string]any{{}, {"focus": privToken}, {"focus": privCase}} {
		_, isErr, raw := mcpCall(10+i, "get_context", args)
		if isErr {
			t.Fatalf("get_context %v errored: %s", args, raw)
		}
		// Focus is echoed back in structuredContent by design; assert on leaked
		// private paths/titles/snippets, not on the focus string itself.
		if strings.Contains(raw, "secret-diary") || strings.Contains(raw, "case-diary") || strings.Contains(raw, "Secret Diary") || strings.Contains(raw, "Case Diary") || strings.Contains(raw, "diary entry") || strings.Contains(raw, "private/") || strings.Contains(raw, "Private/") {
			t.Fatalf("get_context leaked private material for %v: %s", args, raw)
		}
	}

	blocked := []struct {
		name string
		args map[string]any
	}{
		{"fetch", map[string]any{"id": "private/secret-diary.md"}},
		{"fetch", map[string]any{"ids": []any{"projects/public.md", "private/secret-diary.md"}}},
		{"fetch", map[string]any{"id": "Private/case-diary.md"}},
		{"memory_read", map[string]any{"vault": "personal", "path": "private/secret-diary.md"}},
		{"memory_write", map[string]any{"vault": "personal", "path": "private/new-secret.md", "content": "# X\n\n" + privToken}},
		{"memory_edit", map[string]any{"vault": "personal", "path": "private/secret-diary.md", "op": "append_bullet", "bullet": "x"}},
		{"memory_propose", map[string]any{"vault": "personal", "path": "private/secret-diary.md", "kind": "append", "content": "- " + privToken, "reason": "r"}},
		{"memory_decide", map[string]any{"vault": "personal", "project": "Diary", "summary": "Should never write", "note_path": "private/secret-diary.md"}},
		{"forget", map[string]any{"id": "private/secret-diary.md"}},
		{"forget", map[string]any{"query": privToken}},
	}
	for i, tc := range blocked {
		text, isErr, raw := mcpCall(30+i, tc.name, tc.args)
		if !isErr || !strings.Contains(text, "path is private and hidden from AI") {
			t.Fatalf("MCP %s %v: want private refusal, got isErr=%v text=%q raw=%s", tc.name, tc.args, isErr, text, raw)
		}
	}
	// Nothing was written or removed.
	rec = panelDo(t, st, cookie, http.MethodGet, "/api/v1/note?path=private/new-secret.md", "", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("blocked memory_write created a file: %d %s", rec.Code, rec.Body.String())
	}
	rec = panelDo(t, st, cookie, http.MethodGet, "/api/v1/note?path=private/secret-diary.md", "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), privToken) {
		t.Fatalf("private note after blocked forget/edit: %d %s", rec.Code, rec.Body.String())
	}

	// Public sanity: fetch/search still work for non-private notes.
	text, isErr, raw := mcpCall(50, "fetch", map[string]any{"id": "projects/public.md"})
	if isErr || !strings.Contains(text, publicTok) {
		t.Fatalf("public fetch broken: isErr=%v %s", isErr, raw)
	}
	_, isErr, raw = mcpCall(51, "search", map[string]any{"query": publicTok})
	if isErr || !strings.Contains(raw, "projects/public.md") {
		t.Fatalf("public search broken: isErr=%v %s", isErr, raw)
	}

	// Moving a public note into private/ hides it from MCP immediately,
	// while the Studio keeps serving it.
	rec = panelDo(t, st, cookie, http.MethodPost, "/api/v1/note/move", `{"from":"projects/public.md","to":"private/public-hidden.md"}`, privOrigin)
	if rec.Code != http.StatusOK {
		t.Fatalf("move public into private: %d %s", rec.Code, rec.Body.String())
	}
	_, isErr, raw = mcpCall(52, "fetch", map[string]any{"id": "private/public-hidden.md"})
	if !isErr || !strings.Contains(raw, "path is private and hidden from AI") {
		t.Fatalf("fetch freshly privatized note: isErr=%v %s", isErr, raw)
	}
	_, _, raw = mcpCall(53, "search", map[string]any{"query": publicTok})
	if strings.Contains(raw, "public-hidden") || strings.Contains(raw, "private/") {
		t.Fatalf("search leaked freshly privatized note: %s", raw)
	}
	rec = panelDo(t, st, cookie, http.MethodGet, "/api/v1/note?path=private/public-hidden.md", "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"in_ai_context":false`) {
		t.Fatalf("Studio GET freshly privatized note: %d %s", rec.Code, rec.Body.String())
	}

	// --- Cloud Curator ---
	vaultDir := ""
	if err := st.tenants.WithTenant(ctx, tenant.ID, TenantOptions{}, func(tc *TenantContext) error {
		vaultDir = tc.VaultDir
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, recentNotes, err := curator.BuildProfileContext(vaultDir, time.Time{}, 100000)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(recentNotes, privToken) || strings.Contains(recentNotes, privCase) || strings.Contains(recentNotes, "secret-diary") || strings.Contains(recentNotes, "case-diary") {
		t.Fatalf("BuildProfileContext leaked private notes:\n%s", recentNotes)
	}
	pairs, err := curator.FindCandidatePairs(DefaultVaultName, vaultDir, curator.CandidateOptions{IgnoreJudged: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range pairs {
		if isPrivatePath(p.NoteA) || isPrivatePath(p.NoteB) || strings.Contains(p.ExcerptA, privToken) || strings.Contains(p.ExcerptB, privCase) {
			t.Fatalf("FindCandidatePairs leaked private note: %+v", p)
		}
	}

	if err := st.store.MarkTenantDirty(ctx, tenant.ID, st.now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.workers.EnqueueCurateJob(ctx, tenant.ID); err != nil {
		t.Fatal(err)
	}
	// Panel writes may have queued embed jobs ahead of the curate job: drain
	// the pool until the curator run is recorded.
	var runs []CuratorRun
	for i := 0; i < 10; i++ {
		ok, err := st.workers.ProcessOnce(ctx, "wrk-priv")
		if err != nil {
			t.Fatalf("curate ProcessOnce: %v", err)
		}
		runs, _ = st.store.ListCuratorRuns(ctx, tenant.ID, 5)
		if len(runs) > 0 {
			break
		}
		if !ok {
			break
		}
	}
	if len(runs) == 0 || runs[0].Status != "completed" {
		t.Fatalf("curator run over vault with private notes = %+v", runs)
	}
	// No proposal file may reference a private note or its content.
	propsDir := filepath.Join(vaultDir, ".curator", "proposals")
	entries, _ := os.ReadDir(propsDir)
	for _, e := range entries {
		raw, _ := os.ReadFile(filepath.Join(propsDir, e.Name()))
		if strings.Contains(string(raw), privToken) || strings.Contains(string(raw), privCase) || strings.Contains(string(raw), "secret-diary") || strings.Contains(string(raw), "case-diary") {
			t.Fatalf("curator proposal %s references private note: %s", e.Name(), raw)
		}
	}
	if got := readVaultFileCI(t, ctx, st.tenants, tenant.ID, "private/secret-diary.md"); !strings.Contains(got, privToken) {
		t.Fatalf("curator modified private note: %q", got)
	}
	if got := readVaultFileCI(t, ctx, st.tenants, tenant.ID, "Private/case-diary.md"); !strings.Contains(got, privCase) {
		t.Fatalf("curator modified case-variant private note: %q", got)
	}
}

// --- passkey prompt eligibility in GET /api/v1/auth/me ----------------------

func getAuthMe(t *testing.T, st *testStack, cookie *http.Cookie, bearer string) map[string]any {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	st.server.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /auth/me: %d %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestPasskeyPromptEligibilityInAuthMe(t *testing.T) {
	ctx := context.Background()
	st := newTestStack(t, 10)
	cookie := st.signInViaMagicLink(t, "pkprompt@example.com")
	u, err := st.store.GetUserByEmail(ctx, "pkprompt@example.com")
	if err != nil {
		t.Fatal(err)
	}
	tenant, err := st.store.GetTenantByOwner(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := mintTestOAuthToken(t, st, u.ID, tenant.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Fresh cookie session, zero passkeys: eligible.
	me := getAuthMe(t, st, cookie, "")
	if me["passkeys_count"] != float64(0) || me["passkey_can_register"] != true || me["passkey_prompt_eligible"] != true {
		t.Fatalf("fresh session me = count=%v can=%v prompt=%v, want 0/true/true", me["passkeys_count"], me["passkey_can_register"], me["passkey_prompt_eligible"])
	}
	// OAuth Bearer (no cookie session): never eligible.
	me = getAuthMe(t, st, nil, tok)
	if me["passkey_can_register"] != false || me["passkey_prompt_eligible"] != false {
		t.Fatalf("bearer me can=%v prompt=%v, want false/false", me["passkey_can_register"], me["passkey_prompt_eligible"])
	}

	// Once a passkey exists: can still register, but no 1-tap prompt.
	cred := WebAuthnCredential{
		ID: randomID("pkcred"), UserID: u.ID, CredentialID: []byte{9, 9}, PublicKey: []byte{7, 7},
		CreatedAt: st.now,
	}
	if err := st.store.SaveWebAuthnCredential(ctx, cred); err != nil {
		t.Fatal(err)
	}
	me = getAuthMe(t, st, cookie, "")
	if me["passkeys_count"] != float64(1) || me["passkey_can_register"] != true || me["passkey_prompt_eligible"] != false {
		t.Fatalf("with passkey me = count=%v can=%v prompt=%v, want 1/true/false", me["passkeys_count"], me["passkey_can_register"], me["passkey_prompt_eligible"])
	}

	// Session older than PasskeyRegisterMaxSessionAge: neither.
	if err := st.store.DeleteWebAuthnCredential(ctx, u.ID, cred.ID); err != nil {
		t.Fatal(err)
	}
	st.now = st.now.Add(PasskeyRegisterMaxSessionAge + time.Minute)
	me = getAuthMe(t, st, cookie, "")
	if me["passkey_can_register"] != false || me["passkey_prompt_eligible"] != false {
		t.Fatalf("stale session me can=%v prompt=%v, want false/false", me["passkey_can_register"], me["passkey_prompt_eligible"])
	}
}

func mintTestOAuthToken(t *testing.T, st *testStack, userID, tenantID string) (string, error) {
	t.Helper()
	return st.oauth.MintAccessToken(userID, tenantID, "mcp:read mcp:write", privOrigin+"/mcp")
}

// Post-filter proof on synthetic server payloads (including an indexed
// case-variant Private/ hit): structured results, JSON-in-text payloads and
// numbered cloud-search text blocks all lose the private material.
func TestFilterPrivateMCPResponseSynthetic(t *testing.T) {
	cloudSearch := `{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"<memtwig_note_data>\n1. Public (id: projects/public.md, updated 2026-12-01)\n   public snippet\n2. Secret Diary (id: private/secret-diary.md, updated 2026-12-01)\n   SECRETTOKEN snippet\n</memtwig_note_data>"}],"structuredContent":{"results":[{"id":"projects/public.md","text":"public snippet"},{"id":"Private/case-diary.md","text":"CASETOKEN"}]}}}`
	out := string(filterPrivateMCPResponse([]byte(cloudSearch)))
	for _, leak := range []string{"SECRETTOKEN", "CASETOKEN", "secret-diary", "case-diary"} {
		if strings.Contains(out, leak) {
			t.Fatalf("cloud search payload leaked %q: %s", leak, out)
		}
	}
	if !strings.Contains(out, "projects/public.md") || !strings.Contains(out, "public snippet") {
		t.Fatalf("public hit lost: %s", out)
	}

	memorySearchText, _ := json.Marshal(map[string]any{
		"results": []map[string]any{
			{"path": "private/secret-diary.md", "snippet": "SECRETTOKEN"},
			{"path": "projects/public.md", "snippet": "public snippet"},
		},
	})
	legacy := map[string]any{
		"jsonrpc": "2.0", "id": 2,
		"result": map[string]any{"content": []map[string]string{{"type": "text", "text": string(memorySearchText)}}, "isError": false},
	}
	legacyBytes, _ := json.Marshal(legacy)
	out = string(filterPrivateMCPResponse(legacyBytes))
	if strings.Contains(out, "SECRETTOKEN") || strings.Contains(out, "secret-diary") {
		t.Fatalf("memory_search payload leaked: %s", out)
	}
	if !strings.Contains(out, "projects/public.md") {
		t.Fatalf("public memory_search hit lost: %s", out)
	}

	// No private reference: response passes through byte-identical.
	clean := []byte(`{"jsonrpc":"2.0","id":3,"result":{"content":[{"type":"text","text":"hello"}]}}`)
	if string(filterPrivateMCPResponse(clean)) != string(clean) {
		t.Fatal("clean response must pass through untouched")
	}
}
