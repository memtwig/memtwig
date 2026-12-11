package cloud

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/episodic"
)

// --- Cloud REST API ------------------------------------------------------------

func episodesPanelDo(t *testing.T, srv *CloudServer, method, path, body string, cookie *http.Cookie, origin string) *httptest.ResponseRecorder {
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
	srv.ServeHTTP(rec, req)
	return rec
}

func episodesPanelJSON(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("bad json %q: %v", rec.Body.String(), err)
	}
	return m
}

func TestCloudEpisodesRESTEndpoints(t *testing.T) {
	ctx := context.Background()
	origin := "https://staging.memtwig.com"
	srv, store, sess, _, _ := newPanelTestServer(t, 10*1024*1024, config.EmbeddingsConfig{Provider: "none"}, false, nil)

	u, tenant, err := store.CreateUserWithTenant(ctx, "episodes@example.com", "Ep", 40, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	sessRec := httptest.NewRecorder()
	if _, _, err := sess.CreateSession(ctx, sessRec, u.ID, tenant.ID); err != nil {
		t.Fatal(err)
	}
	cookie := sessRec.Result().Cookies()[0]

	// Unauthenticated -> 401.
	if rec := episodesPanelDo(t, srv, http.MethodGet, "/api/v1/episodes", "", nil, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated episodes: got %d, want 401", rec.Code)
	}

	// Empty timeline.
	rec := episodesPanelDo(t, srv, http.MethodGet, "/api/v1/episodes", "", cookie, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET episodes: %d %s", rec.Code, rec.Body.String())
	}
	m := episodesPanelJSON(t, rec)
	if m["total"] != float64(0) || m["scope"] != "default" {
		t.Fatalf("empty timeline: %+v", m)
	}
	if scopes, _ := m["scopes"].([]any); len(scopes) != 0 {
		t.Fatalf("empty scopes expected: %+v", m["scopes"])
	}

	// Cookie writes require a good Origin.
	if rec := episodesPanelDo(t, srv, http.MethodPost, "/api/v1/episodes", `{"text":"bad origin write"}`, cookie, "https://evil.example"); rec.Code != http.StatusForbidden {
		t.Fatalf("bad origin add: got %d, want 403", rec.Code)
	}

	// Add two episodes; the second closes pending [0,2).
	rec = episodesPanelDo(t, srv, http.MethodPost, "/api/v1/episodes", `{"date":"2026-12-01","text":"Panel episode one"}`, cookie, origin)
	if rec.Code != http.StatusCreated {
		t.Fatalf("add 1: %d %s", rec.Code, rec.Body.String())
	}
	m = episodesPanelJSON(t, rec)
	if ep, _ := m["episode"].(map[string]any); ep["idx"] != float64(0) || m["pending_compression"] != nil {
		t.Fatalf("add 1 payload: %+v", m)
	}
	// OnTenantMutated must have queued an embed job for the new episode chunk.
	if _, ok, jErr := store.GetActiveJob(ctx, tenant.ID, "embed"); jErr != nil || !ok {
		t.Fatalf("expected queued embed job after add (ok=%v err=%v)", ok, jErr)
	}
	if tNow, err := store.GetTenantByID(ctx, tenant.ID); err != nil || tNow.DirtySince == nil {
		t.Fatalf("tenant must be marked dirty after add: %+v err=%v", tNow, err)
	}

	rec = episodesPanelDo(t, srv, http.MethodPost, "/api/v1/episodes", `{"text":"Panel episode two"}`, cookie, origin)
	if rec.Code != http.StatusCreated {
		t.Fatalf("add 2: %d %s", rec.Code, rec.Body.String())
	}
	m = episodesPanelJSON(t, rec)
	pc, _ := m["pending_compression"].(map[string]any)
	if pc == nil || pc["start"] != float64(0) || pc["end"] != float64(2) {
		t.Fatalf("add 2 pending_compression: %+v", m)
	}

	// Timeline + zoom reads.
	rec = episodesPanelDo(t, srv, http.MethodGet, "/api/v1/episodes?scope=default&budget=20", "", cookie, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("timeline: %d %s", rec.Code, rec.Body.String())
	}
	m = episodesPanelJSON(t, rec)
	if m["total"] != float64(2) || m["pending_count"] != float64(1) {
		t.Fatalf("timeline: %+v", m)
	}
	if scopes, _ := m["scopes"].([]any); len(scopes) != 1 || scopes[0] != "default" {
		t.Fatalf("timeline scopes: %+v", m["scopes"])
	}
	rec = episodesPanelDo(t, srv, http.MethodGet, "/api/v1/episodes/zoom?start=0&end=2", "", cookie, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("zoom: %d %s", rec.Code, rec.Body.String())
	}
	m = episodesPanelJSON(t, rec)
	if spans, _ := m["spans"].([]any); len(spans) != 2 {
		t.Fatalf("zoom spans: %+v", m["spans"])
	}
	if rec := episodesPanelDo(t, srv, http.MethodGet, "/api/v1/episodes/zoom?start=0", "", cookie, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("zoom without end: got %d, want 400", rec.Code)
	}

	// Compress then forget.
	rec = episodesPanelDo(t, srv, http.MethodPost, "/api/v1/episodes/compress", `{"start":0,"end":2,"summary":"Panel episodes one and two"}`, cookie, origin)
	if rec.Code != http.StatusOK {
		t.Fatalf("compress: %d %s", rec.Code, rec.Body.String())
	}
	m = episodesPanelJSON(t, rec)
	if node, _ := m["node"].(map[string]any); node["summary"] != "Panel episodes one and two" {
		t.Fatalf("compress node: %+v", node)
	}
	rec = episodesPanelDo(t, srv, http.MethodPost, "/api/v1/episodes/forget", `{"start":0,"end":2}`, cookie, origin)
	if rec.Code != http.StatusOK {
		t.Fatalf("forget: %d %s", rec.Code, rec.Body.String())
	}
	m = episodesPanelJSON(t, rec)
	if inv, _ := m["invalidated"].([]any); len(inv) != 1 {
		t.Fatalf("forget invalidated: %+v", m["invalidated"])
	}

	// Validation errors are 400s.
	if rec := episodesPanelDo(t, srv, http.MethodPost, "/api/v1/episodes", `{"scope":"bad scope!","text":"x"}`, cookie, origin); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad scope: got %d, want 400", rec.Code)
	}
	long := strings.Repeat("x", 281)
	if rec := episodesPanelDo(t, srv, http.MethodPost, "/api/v1/episodes", `{"text":"`+long+`"}`, cookie, origin); rec.Code != http.StatusBadRequest {
		t.Fatalf("overlong text: got %d, want 400", rec.Code)
	}
	if rec := episodesPanelDo(t, srv, http.MethodPost, "/api/v1/episodes/compress", `{"start":0,"end":2}`, cookie, origin); rec.Code != http.StatusBadRequest {
		t.Fatalf("compress without summary: got %d, want 400", rec.Code)
	}

	// Read-only tenant: writes 403, reads still work.
	if err := store.UpdateTenantPlanStatus(ctx, tenant.ID, "readonly", "readonly", nil, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if rec := episodesPanelDo(t, srv, http.MethodPost, "/api/v1/episodes", `{"text":"readonly write"}`, cookie, origin); rec.Code != http.StatusForbidden {
		t.Fatalf("readonly add: got %d, want 403 (%s)", rec.Code, rec.Body.String())
	}
	if rec := episodesPanelDo(t, srv, http.MethodPost, "/api/v1/episodes/compress", `{"start":0,"end":2,"summary":"x"}`, cookie, origin); rec.Code != http.StatusForbidden {
		t.Fatalf("readonly compress: got %d, want 403", rec.Code)
	}
	if rec := episodesPanelDo(t, srv, http.MethodPost, "/api/v1/episodes/forget", `{"start":0,"end":1}`, cookie, origin); rec.Code != http.StatusForbidden {
		t.Fatalf("readonly forget: got %d, want 403", rec.Code)
	}
	if rec := episodesPanelDo(t, srv, http.MethodGet, "/api/v1/episodes", "", cookie, ""); rec.Code != http.StatusOK {
		t.Fatalf("readonly timeline: got %d, want 200", rec.Code)
	}
}

// --- Cloud /mcp HTTP classification ---------------------------------------------

func TestCloudMCPEpisodeClassificationAndMutation(t *testing.T) {
	var mutated atomic.Int32
	h, tm := newStatelessHandler(t, map[string]Principal{
		"rw": {TenantID: "alice", UserID: "u1"},
		"ro": {TenantID: "alice", UserID: "u1", ReadOnly: true, ScopeReadOnly: true},
	}, func(cfg *MCPHandlerConfig) {
		cfg.OnTenantMutated = func(_ context.Context, _ string) { mutated.Add(1) }
	})

	// Unit-level classifiers: action-aware for the consumer episode tool.
	epArgs := func(action string) map[string]any { return map[string]any{"action": action} }
	if isMutatingMCPToolFor("episode", epArgs("timeline")) || isMutatingMCPToolFor("episode", epArgs("zoom")) {
		t.Fatal("episode timeline/zoom must stay read-only")
	}
	for _, a := range []string{"add", "compress", "forget"} {
		if !isMutatingMCPToolFor("episode", epArgs(a)) {
			t.Fatalf("episode %s must be mutating", a)
		}
		if isReadOnlyMCPRequestFor("tools/call", "episode", epArgs(a)) {
			t.Fatalf("episode %s must take the write path", a)
		}
	}
	if !isWriteMCPToolFor("episode", epArgs("add")) || !isWriteMCPToolFor("episode", epArgs("compress")) || isWriteMCPToolFor("episode", epArgs("forget")) {
		t.Fatal("episode write classification wrong (forget is mutating-only)")
	}
	if !isReadOnlyMCPRequestFor("tools/call", "episode", epArgs("timeline")) {
		t.Fatal("episode timeline must take the read path")
	}
	if !isWriteMCPTool("memory_episode_add") || !isMutatingMCPTool("memory_episode_forget") || !isReadOnlyMCPRequest("tools/call", "memory_episode_timeline") {
		t.Fatal("legacy memory_episode_* classification wrong")
	}

	// Seed one episode in alice's vault.
	var vaultDir string
	if err := tm.WithTenant(context.Background(), "alice", TenantOptions{}, func(tc *TenantContext) error {
		vaultDir = tc.VaultDir
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := episodic.Add(vaultDir, "default", "2026-12-01", "cloud http episode one"); err != nil {
		t.Fatal(err)
	}

	// Read-only scope token: timeline works, writes get 403 insufficient_scope.
	rec := postMCP(h, "ro", toolCallBody("episode", map[string]any{"action": "timeline"}), nil)
	if out := decodeTool(t, rec); out.Result.IsError || !strings.Contains(out.text(), "cloud http episode one") {
		t.Fatalf("ro episode timeline: %+v", out.Result)
	}
	for _, body := range []string{
		toolCallBody("episode", map[string]any{"action": "add", "text": "ro must not write"}),
		toolCallBody("episode", map[string]any{"action": "compress", "start": 0, "end": 2, "summary": "x"}),
		toolCallBody("episode", map[string]any{"action": "forget", "start": 0, "end": 1}),
		toolCallBody("memory_episode_add", map[string]any{"text": "ro legacy must not write"}),
	} {
		rec := postMCP(h, "ro", body, nil)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Header().Get("WWW-Authenticate"), "insufficient_scope") {
			t.Fatalf("ro write must be 403 insufficient_scope, got %d %s", rec.Code, rec.Body.String())
		}
	}
	if n := mutated.Load(); n != 0 {
		t.Fatalf("read-only calls must not trigger OnTenantMutated (%d)", n)
	}

	// Write-scope token: add mutates (and notifies), compress mutates, the
	// legacy forget tool mutates.
	rec = postMCP(h, "rw", toolCallBody("episode", map[string]any{"action": "add", "text": "cloud http episode two"}), nil)
	out := decodeTool(t, rec)
	if out.Result.IsError {
		t.Fatalf("rw episode add: %s", out.text())
	}
	var sc map[string]any
	if err := json.Unmarshal(out.Result.StructuredContent, &sc); err != nil {
		t.Fatalf("episode add structured: %v", err)
	}
	if pc, _ := sc["pending_compression"].(map[string]any); pc == nil || pc["end"] != float64(2) {
		t.Fatalf("episode add must surface pending_compression: %+v", sc)
	}
	if n := mutated.Load(); n != 1 {
		t.Fatalf("episode add must call OnTenantMutated once, got %d", n)
	}

	rec = postMCP(h, "rw", toolCallBody("episode", map[string]any{"action": "compress", "start": 0, "end": 2, "summary": "two cloud http episodes"}), nil)
	if out := decodeTool(t, rec); out.Result.IsError {
		t.Fatalf("rw episode compress: %s", out.text())
	}
	if n := mutated.Load(); n != 2 {
		t.Fatalf("episode compress must call OnTenantMutated, got %d", n)
	}

	// Legacy read tool stays readable for the ro token.
	rec = postMCP(h, "ro", toolCallBody("memory_episode_timeline", map[string]any{}), nil)
	if out := decodeTool(t, rec); out.Result.IsError || !strings.Contains(out.text(), "cloud http episode one") {
		t.Fatalf("ro legacy timeline: %+v", out.Result)
	}
	if n := mutated.Load(); n != 2 {
		t.Fatalf("legacy timeline must not mutate (%d)", n)
	}

	rec = postMCP(h, "rw", toolCallBody("memory_episode_forget", map[string]any{"start": 0, "end": 2}), nil)
	if out := decodeTool(t, rec); out.Result.IsError {
		t.Fatalf("rw legacy forget: %s", out.text())
	}
	if n := mutated.Load(); n != 3 {
		t.Fatalf("legacy forget must call OnTenantMutated, got %d", n)
	}
}

// --- Curator worker episodic compression ---------------------------------------

func episodeLLMStub(t *testing.T, calls *atomic.Int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req struct {
			Messages []struct{ Content string } `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		prompt := ""
		if len(req.Messages) > 0 {
			prompt = req.Messages[len(req.Messages)-1].Content
		}
		reply := map[string]any{"verdict": "NOOP"}
		if strings.Contains(prompt, "Compress the following episodic memory inputs") {
			reply = map[string]any{"summary": "planned trips and office facts combined"}
		}
		payload, _ := json.Marshal(reply)
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]string{"content": string(payload)}}}})
	}))
}

func seedTenantEpisodes(t *testing.T, ctx context.Context, tenants *TenantManager, tenantID string, texts ...string) string {
	t.Helper()
	var vaultDir string
	if err := tenants.WithTenant(ctx, tenantID, TenantOptions{}, func(tc *TenantContext) error {
		vaultDir = tc.VaultDir
		for _, text := range texts {
			if _, err := episodic.Add(tc.VaultDir, "default", "2026-12-01", text); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return vaultDir
}

func TestWorkerCurateCompressesEpisodesWithLLM(t *testing.T) {
	ctx := context.Background()
	store := NewMemStore()
	tenants, err := NewTenantManager(TenantManagerConfig{DataRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tenants.Close() }()
	now := time.Now().UTC()
	_, tenant, err := store.CreateUserWithTenant(ctx, "epcur@example.com", "EpCur", DefaultMaxTenants, now)
	if err != nil {
		t.Fatal(err)
	}
	vaultDir := seedTenantEpisodes(t, ctx, tenants, tenant.ID,
		"Kayak trip planned for June", "Booked the Dolomites houses",
		"Turin office closes on Fridays", "Warehouse stock check passed")

	var calls atomic.Int32
	srv := episodeLLMStub(t, &calls)
	defer srv.Close()
	pool, err := NewWorkerPool(WorkerPoolConfig{Store: store, Tenants: tenants, LLM: config.LLMConfig{Provider: "openai", Endpoint: srv.URL, Model: "m"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkTenantDirty(ctx, tenant.ID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.EnqueueCurateJob(ctx, tenant.ID); err != nil {
		t.Fatal(err)
	}
	if ok, err := pool.ProcessOnce(ctx, "wrk-ep"); err != nil || !ok {
		t.Fatalf("ProcessOnce: %v %v", ok, err)
	}

	// Ready blocks are planned bottom-up under the per-run cap: [0,2) and
	// [2,4) (raw), plus [0,4) which is itself a ready raw block (size <=
	// episodic.RawMax), all compressed through the fake LLM in one run.
	st, err := episodic.LoadState(vaultDir, "default")
	if err != nil {
		t.Fatal(err)
	}
	for _, iv := range [][2]int{{0, 2}, {2, 4}, {0, 4}} {
		node, ok := st.SummaryFor(iv[0], iv[1])
		if !ok || node.Summary != "planned trips and office facts combined" {
			t.Fatalf("summary for [%d,%d) missing/wrong: %+v ok=%v", iv[0], iv[1], node, ok)
		}
	}
	if calls.Load() < 3 {
		t.Fatalf("fake LLM must be called for every ready block, got %d", calls.Load())
	}
	run, err := store.GetLatestCompletedCuratorRun(ctx, tenant.ID)
	if err != nil || !strings.Contains(run.SummaryMD, "episode") {
		t.Fatalf("curator run summary must mention episodes: %+v err=%v", run, err)
	}

	// Budget disabled (negative cap): no LLM calls, no compression.
	_, tenant2, err := store.CreateUserWithTenant(ctx, "epcur2@example.com", "EpCur2", DefaultMaxTenants, now)
	if err != nil {
		t.Fatal(err)
	}
	vaultDir2 := seedTenantEpisodes(t, ctx, tenants, tenant2.ID, "alpha fact one", "alpha fact two")
	pool2, err := NewWorkerPool(WorkerPoolConfig{Store: store, Tenants: tenants, LLM: config.LLMConfig{Provider: "openai", Endpoint: srv.URL, Model: "m"}, MaxMonthlyCurationCalls: -1})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkTenantDirty(ctx, tenant2.ID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := pool2.EnqueueCurateJob(ctx, tenant2.ID); err != nil {
		t.Fatal(err)
	}
	before := calls.Load()
	if ok, err := pool2.ProcessOnce(ctx, "wrk-ep2"); err != nil || !ok {
		t.Fatalf("ProcessOnce (budget off): %v %v", ok, err)
	}
	if calls.Load() != before {
		t.Fatalf("disabled budget must make zero LLM calls (before=%d after=%d)", before, calls.Load())
	}
	st2, err := episodic.LoadState(vaultDir2, "default")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := st2.SummaryFor(0, 2); ok {
		t.Fatal("no compression may happen with the AI budget disabled")
	}
}
