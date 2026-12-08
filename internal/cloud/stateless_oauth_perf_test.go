package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/mcp"
)

// --- helpers -----------------------------------------------------------------------------------

func newStatelessHandler(t *testing.T, principals map[string]Principal, mut func(*MCPHandlerConfig)) (*MCPHandler, *TenantManager) {
	t.Helper()
	tm, err := NewTenantManager(TenantManagerConfig{DataRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tm.Close() })
	cfg := MCPHandlerConfig{
		Tenants: tm,
		Auth: AuthenticatorFunc(func(r *http.Request) (Principal, error) {
			p, ok := principals[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
			if !ok {
				return Principal{}, ErrUnauthorized
			}
			return p, nil
		}),
		ProtectedResourceMetadataURL: "https://mcp.memtwig.com/.well-known/oauth-protected-resource",
		AppBaseURL:                   "https://app.memtwig.com",
	}
	if mut != nil {
		mut(&cfg)
	}
	h, err := NewMCPHandler(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return h, tm
}

func postMCP(h http.Handler, token, body string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func toolCallBody(name string, args map[string]any) string {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 7, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
	return string(b)
}

type mcpToolResult struct {
	Result struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		IsError           bool            `json:"isError"`
		StructuredContent json.RawMessage `json:"structuredContent"`
	} `json:"result"`
}

func decodeTool(t *testing.T, rec *httptest.ResponseRecorder) mcpToolResult {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d %s", rec.Code, rec.Body.String())
	}
	var out mcpToolResult
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("bad json: %s", rec.Body.String())
	}
	return out
}

func (r mcpToolResult) text() string {
	if len(r.Result.Content) == 0 {
		return ""
	}
	return r.Result.Content[0].Text
}

// --- Stateless Streamable HTTP ------------------------------------------------------------------

func TestMCPOriginValidation(t *testing.T) {
	h, _ := newStatelessHandler(t, map[string]Principal{"tok": {TenantID: "alice", UserID: "u1"}}, nil)
	ping := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	cases := []struct {
		origin string
		want   int
	}{
		{"", http.StatusOK},
		{"https://claude.ai", http.StatusOK},
		{"https://chatgpt.com", http.StatusOK},
		{"https://chat.openai.com", http.StatusOK},
		{"https://gemini.google.com", http.StatusOK},
		{"https://app.memtwig.com", http.StatusOK},
		{"https://mcp.memtwig.com", http.StatusOK},
		{"https://claude.com", http.StatusOK},
		{"http://localhost:6274", http.StatusOK},
		{"http://127.0.0.1:3000", http.StatusOK},
		{"https://evil.example", http.StatusForbidden},
		{"https://claude.ai.evil.example", http.StatusForbidden},
		{"http://claude.ai", http.StatusForbidden},
		{"null", http.StatusForbidden},
	}
	for _, c := range cases {
		hdr := map[string]string{}
		if c.origin != "" {
			hdr["Origin"] = c.origin
		}
		if rec := postMCP(h, "tok", ping, hdr); rec.Code != c.want {
			t.Fatalf("origin %q: expected %d, got %d %s", c.origin, c.want, rec.Code, rec.Body.String())
		}
	}
	// The Origin check runs before auth: a forbidden origin never reaches the authenticator.
	if rec := postMCP(h, "", ping, map[string]string{"Origin": "https://evil.example"}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 before auth, got %d", rec.Code)
	}
}

func TestMCPStatelessSessions(t *testing.T) {
	h, _ := newStatelessHandler(t, map[string]Principal{
		"alice": {TenantID: "alice", UserID: "u1"},
		"bob":   {TenantID: "bob", UserID: "u2"},
	}, nil)
	ping := `{"jsonrpc":"2.0","id":1,"method":"ping"}`

	// Unknown / pre-redeploy session ids are accepted transparently and echoed back.
	rec := postMCP(h, "alice", ping, map[string]string{HeaderSessionID: "stale-session-from-old-deploy"})
	if rec.Code != http.StatusOK || rec.Header().Get(HeaderSessionID) != "stale-session-from-old-deploy" {
		t.Fatalf("unknown session must be adopted: %d %q", rec.Code, rec.Header().Get(HeaderSessionID))
	}
	// Tools work with an unknown session (no initialize replay needed).
	if rec := postMCP(h, "alice", `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, map[string]string{HeaderSessionID: "never-seen"}); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "get_context") {
		t.Fatalf("tools/list with unknown session: %d %s", rec.Code, rec.Body.String())
	}
	// Garbage ids are ignored (not echoed).
	if rec := postMCP(h, "alice", ping, map[string]string{HeaderSessionID: strings.Repeat("x", 300)}); rec.Code != http.StatusOK || rec.Header().Get(HeaderSessionID) != "" {
		t.Fatalf("oversized session id must be dropped: %d %q", rec.Code, rec.Header().Get(HeaderSessionID))
	}

	// initialize negotiates 2026-07-28 and later calls inherit it from the session.
	init := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2026-07-28","capabilities":{"extensions":{"io.modelcontextprotocol/ui":{}}}}}`
	rec = postMCP(h, "alice", init, nil)
	sess := rec.Header().Get(HeaderSessionID)
	if rec.Code != http.StatusOK || sess == "" || rec.Header().Get(HeaderProtocolVersion) != "2026-07-28" {
		t.Fatalf("initialize: %d sess=%q ver=%q", rec.Code, sess, rec.Header().Get(HeaderProtocolVersion))
	}
	rec = postMCP(h, "alice", toolCallBody("get_context", nil), map[string]string{HeaderSessionID: sess})
	if !strings.Contains(rec.Body.String(), `"resultType":"complete"`) || rec.Header().Get(HeaderProtocolVersion) != "2026-07-28" {
		t.Fatalf("session version not applied: %s", rec.Body.String())
	}
	// The remembered UI capability turns the remember receipt into the compact UI form.
	rec = postMCP(h, "alice", toolCallBody("remember", map[string]any{"content": "Likes green tea"}), map[string]string{HeaderSessionID: sess})
	if out := decodeTool(t, rec); out.Result.IsError || strings.Contains(out.text(), "undo:") || !strings.Contains(rec.Body.String(), `"resourceUri":"ui://memtwig/receipt"`) {
		t.Fatalf("UI client receipt: %s", rec.Body.String())
	}

	// Another tenant presenting alice's id is served as itself, and the id is not echoed.
	rec = postMCP(h, "bob", ping, map[string]string{HeaderSessionID: sess})
	if rec.Code != http.StatusOK || rec.Header().Get(HeaderSessionID) == sess {
		t.Fatalf("cross-tenant session: %d %q", rec.Code, rec.Header().Get(HeaderSessionID))
	}

	// DELETE is idempotent 204: known, unknown, and missing header.
	for _, id := range []string{sess, sess, "unknown", ""} {
		req := httptest.NewRequest(http.MethodDelete, "/mcp", nil)
		req.Header.Set("Authorization", "Bearer alice")
		if id != "" {
			req.Header.Set(HeaderSessionID, id)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("DELETE %q: expected 204, got %d", id, rec.Code)
		}
	}
	// And the deleted id keeps working afterwards (re-adopted).
	if rec := postMCP(h, "alice", ping, map[string]string{HeaderSessionID: sess}); rec.Code != http.StatusOK {
		t.Fatalf("post after DELETE: %d", rec.Code)
	}
}

func TestMCPSessionMapBounded(t *testing.T) {
	h, _ := newStatelessHandler(t, map[string]Principal{"alice": {TenantID: "alice"}}, func(c *MCPHandlerConfig) { c.MaxSessions = 8 })
	for i := 0; i < 50; i++ {
		postMCP(h, "alice", `{"jsonrpc":"2.0","id":1,"method":"ping"}`, map[string]string{HeaderSessionID: fmt.Sprintf("s-%d", i)})
	}
	if n := h.SessionCount(); n > 8 {
		t.Fatalf("adopted sessions must stay bounded, got %d", n)
	}
}

// --- Scopes & read-only -------------------------------------------------------------------------

func TestMCPInsufficientScopeStepUp(t *testing.T) {
	h, _ := newStatelessHandler(t, map[string]Principal{
		"ro-scope": {TenantID: "alice", ReadOnly: true, ScopeReadOnly: true, Scopes: []string{"mcp:read"}},
		"ro-sub":   {TenantID: "alice", ReadOnly: true, Scopes: []string{"mcp:read", "mcp:write"}},
	}, nil)

	for _, tool := range []string{"remember", "forget", "memory_write", "memory_delete"} {
		rec := postMCP(h, "ro-scope", toolCallBody(tool, map[string]any{"content": "x", "id": "inbox/x.md"}), nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s with mcp:read token: expected 403, got %d", tool, rec.Code)
		}
		www := rec.Header().Get("WWW-Authenticate")
		for _, want := range []string{`error="insufficient_scope"`, `scope="mcp:read mcp:write"`, `resource_metadata="https://mcp.memtwig.com/.well-known/oauth-protected-resource"`} {
			if !strings.Contains(www, want) {
				t.Fatalf("%s: WWW-Authenticate %q missing %s", tool, www, want)
			}
		}
	}
	// Reads stay allowed and the tool list shrinks to the 3 read tools.
	if out := decodeTool(t, postMCP(h, "ro-scope", toolCallBody("search", map[string]any{"query": "x"}), nil)); out.Result.IsError {
		t.Fatalf("search with mcp:read: %s", out.text())
	}
	rec := postMCP(h, "ro-scope", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, nil)
	if strings.Contains(rec.Body.String(), `"remember"`) || !strings.Contains(rec.Body.String(), `"fetch"`) {
		t.Fatalf("read-only tools/list: %s", rec.Body.String())
	}

	// A read-only subscription with write scope gets a tool-level error, not a step-up.
	rec = postMCP(h, "ro-sub", toolCallBody("remember", map[string]any{"content": "x"}), nil)
	if out := decodeTool(t, rec); !out.Result.IsError || !strings.Contains(out.text(), "read-only") {
		t.Fatalf("read-only subscription remember: %s", rec.Body.String())
	}
}

func TestOAuthAuthenticateMarksScopeReadOnly(t *testing.T) {
	st := newTestStack(t, 10)
	ctx := context.Background()
	u, tn, _ := st.store.CreateUserWithTenant(ctx, "scope@example.com", "", 10, st.now)
	roTok, _ := st.oauth.MintAccessToken(u.ID, tn.ID, "mcp:read", "https://mcp.memtwig.com/mcp")
	rwTok, _ := st.oauth.MintAccessToken(u.ID, tn.ID, "mcp:read mcp:write", "https://mcp.memtwig.com/mcp")

	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+roTok)
	p, err := st.oauth.Authenticate(req)
	if err != nil || !p.ScopeReadOnly || !p.ReadOnly {
		t.Fatalf("mcp:read principal: %+v %v", p, err)
	}
	req.Header.Set("Authorization", "Bearer "+rwTok)
	if p, err = st.oauth.Authenticate(req); err != nil || p.ScopeReadOnly {
		t.Fatalf("mcp:write principal: %+v %v", p, err)
	}

	rec := postMCP(st.server, roTok, toolCallBody("remember", map[string]any{"content": "nope"}), nil)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Header().Get("WWW-Authenticate"), "insufficient_scope") {
		t.Fatalf("full stack step-up: %d %q", rec.Code, rec.Header().Get("WWW-Authenticate"))
	}
	rec = postMCP(st.server, rwTok, toolCallBody("remember", map[string]any{"content": "Prefers metric units", "kind": "preference"}), nil)
	if out := decodeTool(t, rec); out.Result.IsError {
		t.Fatalf("write token remember: %s", out.text())
	}
}

func TestMCPToolClassifiers(t *testing.T) {
	for _, n := range []string{"remember", "memory_write", "memory_propose", "memory_decide", "memory_proposal_decide"} {
		if !isWriteMCPTool(n) || !isMutatingMCPTool(n) {
			t.Fatalf("%s must be write+mutating", n)
		}
	}
	for _, n := range []string{"forget", "memory_delete"} {
		if isWriteMCPTool(n) || !isMutatingMCPTool(n) {
			t.Fatalf("%s must be mutating only (it never grows storage)", n)
		}
	}
	for _, n := range []string{"search", "fetch", "get_context", "memory_search", "memory_read"} {
		if isWriteMCPTool(n) || isMutatingMCPTool(n) {
			t.Fatalf("%s must not be a write tool", n)
		}
		if !isReadOnlyMCPRequest("tools/call", n) {
			t.Fatalf("%s must take the read path", n)
		}
	}
	for _, n := range []string{"memory_search", "search", "get_context"} {
		if !isSearchMCPTool(n) {
			t.Fatalf("%s must pre-embed its query", n)
		}
	}
	for _, m := range []string{"initialize", "server/discover", "tools/list", "resources/list", "resources/read", "prompts/list", "prompts/get", "ping", "notifications/initialized"} {
		if !isReadOnlyMCPRequest(m, "") {
			t.Fatalf("%s must take the read path", m)
		}
	}
	for _, n := range []string{"remember", "forget", "memory_write", "unknown_tool"} {
		if isReadOnlyMCPRequest("tools/call", n) {
			t.Fatalf("%s must take the write path", n)
		}
	}
	// The cached snapshot is loaded only where it is used.
	for _, c := range []struct {
		method, tool string
		want         bool
	}{
		{"initialize", "", true}, {"server/discover", "", true}, {"resources/read", "", true},
		{"tools/call", "get_context", true}, {"tools/call", "search", false}, {"tools/call", "remember", false},
		{"tools/list", "", false},
	} {
		if got := needsTenantSnapshot(c.method, c.tool); got != c.want {
			t.Fatalf("needsTenantSnapshot(%s,%s)=%v", c.method, c.tool, got)
		}
	}
}

// --- Consumer surface end to end ----------------------------------------------------------------

func TestMCPConsumerSurfaceEndToEnd(t *testing.T) {
	h, _ := newStatelessHandler(t, map[string]Principal{"alice": {TenantID: "alice", Scopes: []string{"mcp:read", "mcp:write"}}}, nil)

	rec := postMCP(h, "alice", toolCallBody("remember", map[string]any{"items": []map[string]any{
		{"content": "Prefers answers in Italian", "kind": "preference", "client": "claude"},
		{"content": "Kayak trip to Lake Braies planned", "kind": "project", "title": "Kayak Trip"},
	}}), nil)
	if out := decodeTool(t, rec); out.Result.IsError || !strings.Contains(string(out.Result.StructuredContent), `"saved":2`) {
		t.Fatalf("remember: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"_meta":{"ui":{"resourceUri":"ui://memtwig/receipt"}}`) {
		t.Fatalf("remember must link the receipt UI: %s", rec.Body.String())
	}

	// The write marked the index dirty: the next read refreshes it and finds the new note.
	rec = postMCP(h, "alice", toolCallBody("search", map[string]any{"query": "kayak braies"}), nil)
	if out := decodeTool(t, rec); !strings.Contains(string(out.Result.StructuredContent), `"id":"projects/kayak-trip.md"`) ||
		!strings.Contains(string(out.Result.StructuredContent), `"url":"https://app.memtwig.com/n/projects/kayak-trip.md"`) {
		t.Fatalf("search after remember: %s", rec.Body.String())
	}
	// The cached snapshot was invalidated by the write.
	rec = postMCP(h, "alice", toolCallBody("get_context", nil), nil)
	if out := decodeTool(t, rec); !strings.Contains(out.text(), "Prefers answers in Italian") || !strings.Contains(out.text(), "Kayak Trip") {
		t.Fatalf("get_context after remember: %s", out.text())
	}
	rec = postMCP(h, "alice", toolCallBody("fetch", map[string]any{"id": "projects/kayak-trip.md", "mode": "outline"}), nil)
	if out := decodeTool(t, rec); out.Result.IsError || !strings.Contains(out.text(), "Kayak Trip") {
		t.Fatalf("fetch outline: %s", out.text())
	}
	rec = postMCP(h, "alice", toolCallBody("forget", map[string]any{"id": "projects/kayak-trip.md"}), nil)
	if out := decodeTool(t, rec); out.Result.IsError {
		t.Fatalf("forget: %s", out.text())
	}
	rec = postMCP(h, "alice", toolCallBody("search", map[string]any{"query": "kayak braies"}), nil)
	if out := decodeTool(t, rec); strings.Contains(string(out.Result.StructuredContent), `"id":"projects/kayak-trip.md"`) {
		t.Fatalf("forgotten note still searchable: %s", out.Result.StructuredContent)
	}

	// server/discover, prompts and UI resources over HTTP.
	rec = postMCP(h, "alice", `{"jsonrpc":"2.0","id":1,"method":"server/discover"}`, nil)
	if !strings.Contains(rec.Body.String(), `"ttlMs":300000`) || !strings.Contains(rec.Body.String(), `"cacheScope":"private"`) || !strings.Contains(rec.Body.String(), "get_context") {
		t.Fatalf("server/discover: %s", rec.Body.String())
	}
	rec = postMCP(h, "alice", `{"jsonrpc":"2.0","id":1,"method":"prompts/list"}`, nil)
	if !strings.Contains(rec.Body.String(), "catch_me_up") {
		t.Fatalf("prompts/list: %s", rec.Body.String())
	}
	rec = postMCP(h, "alice", `{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"ui://memtwig/explorer"}}`, nil)
	if !strings.Contains(rec.Body.String(), `text/html;profile=mcp-app`) {
		t.Fatalf("resources/read explorer: %s", rec.Body.String())
	}
}

// --- Split read/write tenant pool --------------------------------------------------------------

func TestTenantPoolSplitReadWriteAndPragmas(t *testing.T) {
	tm, err := NewTenantManager(TenantManagerConfig{DataRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer tm.Close()
	ctx := context.Background()

	var writeStorePtr, readStorePtr any
	if err := tm.WithTenant(ctx, "alice", TenantOptions{}, func(tc *TenantContext) error {
		writeStorePtr = tc.Store
		var sync, busy int
		var jm string
		_ = tc.Store.DB.QueryRow(`PRAGMA synchronous`).Scan(&sync)
		_ = tc.Store.DB.QueryRow(`PRAGMA busy_timeout`).Scan(&busy)
		_ = tc.Store.DB.QueryRow(`PRAGMA journal_mode`).Scan(&jm)
		if sync != 1 || busy != 5000 || jm != "wal" {
			return fmt.Errorf("write pragmas: synchronous=%d busy=%d journal=%s", sync, busy, jm)
		}
		if tc.Store.DB.Stats().MaxOpenConnections != 1 {
			return fmt.Errorf("write pool must be single-connection")
		}
		return os.WriteFile(filepath.Join(tc.VaultDir, "note.md"), []byte("# Note\nlemur facts\n"), 0o644)
	}); err != nil {
		t.Fatal(err)
	}

	// First read after a write refreshes the index exclusively, then reads are shared.
	if err := tm.WithTenantRead(ctx, "alice", TenantOptions{}, func(tc *TenantContext) error {
		if !tc.IndexFresh {
			return errors.New("slow path must refresh the index")
		}
		var n int
		return tc.Store.DB.QueryRow(`SELECT COUNT(*) FROM documents WHERE rel_path = 'note.md'`).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	if err := tm.WithTenantRead(ctx, "alice", TenantOptions{}, func(tc *TenantContext) error {
		readStorePtr = tc.Store
		if !tc.IndexFresh {
			return errors.New("clean read must be marked fresh")
		}
		var qo, cache int
		_ = tc.Store.DB.QueryRow(`PRAGMA query_only`).Scan(&qo)
		_ = tc.Store.DB.QueryRow(`PRAGMA cache_size`).Scan(&cache)
		if qo != 1 || cache != -1000 {
			return fmt.Errorf("read pragmas: query_only=%d cache_size=%d", qo, cache)
		}
		if tc.Store.DB.Stats().MaxOpenConnections != tenantReadMaxConns {
			return fmt.Errorf("read pool size %d", tc.Store.DB.Stats().MaxOpenConnections)
		}
		if _, err := tc.Store.DB.Exec(`DELETE FROM documents`); err == nil {
			return errors.New("read handle must refuse writes")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if writeStorePtr == readStorePtr {
		t.Fatal("clean reads must use the dedicated read-only handle")
	}
}

func TestWithTenantReadIsShared(t *testing.T) {
	tm, err := NewTenantManager(TenantManagerConfig{DataRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer tm.Close()
	ctx := context.Background()
	if err := tm.EnsureTenant(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
	// Warm: clear the dirty flag.
	_ = tm.WithTenantRead(ctx, "alice", TenantOptions{}, func(*TenantContext) error { return nil })

	// Two readers rendezvous inside their critical sections: impossible with an exclusive lock.
	var wg sync.WaitGroup
	arrived := make(chan struct{}, 2)
	release := make(chan struct{})
	var inside atomic.Int32
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = tm.WithTenantRead(ctx, "alice", TenantOptions{}, func(*TenantContext) error {
				inside.Add(1)
				arrived <- struct{}{}
				<-release
				return nil
			})
		}()
	}
	deadline := time.After(3 * time.Second)
	for i := 0; i < 2; i++ {
		select {
		case <-arrived:
		case <-deadline:
			close(release)
			t.Fatalf("readers are serialized (only %d inside)", inside.Load())
		}
	}

	// A writer waits for the readers to leave.
	wrote := make(chan struct{})
	go func() {
		_ = tm.WithTenant(ctx, "alice", TenantOptions{}, func(*TenantContext) error { return nil })
		close(wrote)
	}()
	select {
	case <-wrote:
		t.Fatal("writer must not run while readers hold the lock")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	wg.Wait()
	select {
	case <-wrote:
	case <-time.After(3 * time.Second):
		t.Fatal("writer never ran")
	}
}

func TestTenantSnapshotCacheInvalidation(t *testing.T) {
	tm, err := NewTenantManager(TenantManagerConfig{DataRoot: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer tm.Close()
	ctx := context.Background()
	var vaultDir string
	_ = tm.WithTenant(ctx, "alice", TenantOptions{}, func(tc *TenantContext) error {
		vaultDir = tc.VaultDir
		_ = os.MkdirAll(filepath.Join(vaultDir, "persona"), 0o755)
		return os.WriteFile(filepath.Join(vaultDir, "persona", "profile.md"), []byte("# Profile\nFIRSTVERSION\n"), 0o644)
	})
	snap := func() (s, p string) {
		_ = tm.WithTenantRead(ctx, "alice", TenantOptions{}, func(tc *TenantContext) error {
			s, p = tc.WorkingSnapshot(), tc.ProfileSnippet()
			return nil
		})
		return
	}
	if s, p := snap(); !strings.Contains(s, "FIRSTVERSION") || !strings.Contains(p, "FIRSTVERSION") {
		t.Fatalf("initial snapshot/profile: %q %q", s, p)
	}
	// Out-of-band edit: the cache still serves the old snapshot (no vault walk per read)...
	_ = os.WriteFile(filepath.Join(vaultDir, "persona", "profile.md"), []byte("# Profile\nSECONDVERSION\n"), 0o644)
	if s, _ := snap(); !strings.Contains(s, "FIRSTVERSION") {
		t.Fatalf("snapshot must be cached between writes: %q", s)
	}
	// ...until an exclusive section (write/import/curate) or MarkTenantDirty invalidates it.
	tm.MarkTenantDirty("alice")
	if s, p := snap(); !strings.Contains(s, "SECONDVERSION") || !strings.Contains(p, "SECONDVERSION") {
		t.Fatalf("MarkTenantDirty must invalidate: %q %q", s, p)
	}
	_ = os.WriteFile(filepath.Join(vaultDir, "persona", "profile.md"), []byte("# Profile\nTHIRDVERSION\n"), 0o644)
	_ = tm.WithTenant(ctx, "alice", TenantOptions{}, func(*TenantContext) error { return nil })
	if s, _ := snap(); !strings.Contains(s, "THIRDVERSION") {
		t.Fatalf("WithTenant must invalidate: %q", s)
	}
}

func TestEvictTruncatesWALAndPrunesLocks(t *testing.T) {
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	nowFn := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	tm, err := NewTenantManager(TenantManagerConfig{DataRoot: t.TempDir(), IdleTTL: time.Minute, Now: nowFn})
	if err != nil {
		t.Fatal(err)
	}
	defer tm.Close()
	ctx := context.Background()
	var dbPath string
	_ = tm.WithTenant(ctx, "alice", TenantOptions{}, func(tc *TenantContext) error {
		dbPath = tc.DBPath
		for i := 0; i < 40; i++ {
			_ = os.WriteFile(filepath.Join(tc.VaultDir, fmt.Sprintf("n%02d.md", i)), []byte(fmt.Sprintf("# N%d\n%s\n", i, strings.Repeat("walrus ", 200))), 0o644)
		}
		_, err := tc.Store.EnsureFresh(ctx, tc.Cfg)
		return err
	})
	if fi, err := os.Stat(dbPath + "-wal"); err != nil || fi.Size() == 0 {
		t.Fatalf("expected a non-empty WAL while open: %v", err)
	}
	if tm.LockCount() != 1 {
		t.Fatalf("expected 1 lock entry, got %d", tm.LockCount())
	}
	mu.Lock()
	now = now.Add(2 * time.Minute)
	mu.Unlock()
	if n := tm.EvictIdle(); n != 1 {
		t.Fatalf("expected 1 eviction, got %d", n)
	}
	if fi, err := os.Stat(dbPath + "-wal"); err == nil && fi.Size() != 0 {
		t.Fatalf("WAL must be truncated on evict, got %d bytes", fi.Size())
	}
	if tm.LockCount() != 0 || tm.OpenCount() != 0 {
		t.Fatalf("idle lock/pool entries must be pruned: locks=%d open=%d", tm.LockCount(), tm.OpenCount())
	}
	// The tenant reopens cleanly and still finds its data.
	if err := tm.WithTenantRead(ctx, "alice", TenantOptions{}, func(tc *TenantContext) error {
		var n int
		if err := tc.Store.DB.QueryRow(`SELECT COUNT(*) FROM documents`).Scan(&n); err != nil || n != 40 {
			return fmt.Errorf("documents after reopen: %d %v", n, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// --- Query embedding cache -----------------------------------------------------------------------

func TestQueryEmbedCacheLRUAndTTL(t *testing.T) {
	now := time.Unix(0, 0)
	c := newQueryEmbedCache(2, 15*time.Minute, func() time.Time { return now })
	cfg := config.EmbeddingsConfig{Provider: "openai", Model: "m"}
	ka, kb, kc := embedCacheKey(cfg, "Alpha  Query"), embedCacheKey(cfg, "b"), embedCacheKey(cfg, "c")
	if ka != embedCacheKey(cfg, "  alpha query ") {
		t.Fatal("queries must be normalized (case + whitespace)")
	}
	if ka == embedCacheKey(config.EmbeddingsConfig{Provider: "openai", Model: "other"}, "alpha query") {
		t.Fatal("cache key must include the model")
	}
	c.put(ka, []float32{1})
	c.put(kb, []float32{2})
	_, _ = c.get(ka) // a becomes most recent
	c.put(kc, []float32{3})
	if _, ok := c.get(kb); ok {
		t.Fatal("LRU must evict the least recently used entry")
	}
	if _, ok := c.get(ka); !ok {
		t.Fatal("recently used entry evicted")
	}
	now = now.Add(16 * time.Minute)
	if _, ok := c.get(ka); ok {
		t.Fatal("entries must expire after the TTL")
	}
	if defaultEmbedCacheSize != 4096 || defaultEmbedCacheTTL != 15*time.Minute {
		t.Fatalf("cache defaults: %d %s", defaultEmbedCacheSize, defaultEmbedCacheTTL)
	}
}

func TestEmbedQuerySpeculativeTimeoutAndCache(t *testing.T) {
	var calls atomic.Int32
	slow := make(chan struct{})
	h, _ := newStatelessHandler(t, map[string]Principal{"a": {TenantID: "alice"}}, func(c *MCPHandlerConfig) {
		c.QueryEmbedTimeout = 20 * time.Millisecond
		c.QueryEmbedder = func(ctx context.Context, _ config.EmbeddingsConfig, text string) ([]float32, error) {
			calls.Add(1)
			if text == "slow query" {
				<-slow
			}
			if text == "broken" {
				return nil, errors.New("provider down")
			}
			return []float32{0.1, 0.2}, nil
		}
	})
	cfg := config.EmbeddingsConfig{Provider: "openai", Model: "m"}
	ctx := context.Background()

	start := time.Now()
	vec, failed := h.embedQuery(ctx, "alice", cfg, "slow query")
	if !failed || vec != nil || time.Since(start) > time.Second {
		t.Fatalf("slow provider must fall back to BM25 quickly: failed=%v took=%s", failed, time.Since(start))
	}
	close(slow) // provider answers late: the background call warms the cache
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, ok := h.embedCache.get(embedCacheKey(cfg, "slow query")); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("late embedding never cached")
		}
		time.Sleep(5 * time.Millisecond)
	}
	before := calls.Load()
	if vec, failed := h.embedQuery(ctx, "alice", cfg, "  SLOW   query "); failed || len(vec) != 2 || calls.Load() != before {
		t.Fatalf("normalized repeat must hit the cache: failed=%v calls=%d->%d", failed, before, calls.Load())
	}
	if _, failed := h.embedQuery(ctx, "alice", cfg, "broken"); !failed {
		t.Fatal("provider errors must report failure")
	}
	if _, ok := h.embedCache.get(embedCacheKey(cfg, "broken")); ok {
		t.Fatal("failures must not be cached")
	}

	// Concurrent identical queries share one provider call.
	calls.Store(0)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); h.embedQuery(ctx, "alice", cfg, "shared query") }()
	}
	wg.Wait()
	if n := calls.Load(); n != 1 {
		t.Fatalf("expected 1 provider call for concurrent identical queries, got %d", n)
	}
}

// --- OAuth 2.1 resilience -----------------------------------------------------------------------

func TestOAuthDefaultsAndDiscoveryAliases(t *testing.T) {
	if DefaultAccessTokenTTL != 60*time.Minute || DefaultRefreshTokenTTL != 90*24*time.Hour || DefaultRefreshGrace != 30*time.Second {
		t.Fatalf("token defaults: access=%s refresh=%s grace=%s", DefaultAccessTokenTTL, DefaultRefreshTokenTTL, DefaultRefreshGrace)
	}
	st := newTestStack(t, 10)
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		st.server.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}
	as := get("/.well-known/oauth-authorization-server")
	oidc := get("/.well-known/openid-configuration")
	if as.Code != http.StatusOK || oidc.Code != http.StatusOK || as.Body.String() != oidc.Body.String() {
		t.Fatalf("openid-configuration must alias AS metadata: %d %d", as.Code, oidc.Code)
	}
	var meta map[string]any
	_ = json.Unmarshal(as.Body.Bytes(), &meta)
	if meta["authorization_response_iss_parameter_supported"] != true {
		t.Fatalf("RFC 9207 flag missing: %v", meta)
	}
}

func TestOAuthDualAudienceDuringMigration(t *testing.T) {
	st := newTestStack(t, 10)
	oa, err := NewOAuthServer(OAuthConfig{
		Store:                  st.store,
		Sessions:               st.sessions,
		RateLimiter:            st.rl,
		Issuer:                 "https://mcp.memtwig.com",
		ResourceURL:            "https://mcp.memtwig.com/mcp",
		AdditionalResourceURLs: []string{"https://app.memtwig.com/mcp/"},
		Now:                    func() time.Time { return st.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, aud := range []string{"https://mcp.memtwig.com/mcp", "https://app.memtwig.com/mcp"} {
		tok, _ := oa.MintAccessToken("u", "t", "mcp:read", aud)
		if _, err := oa.VerifyAccessToken(tok); err != nil {
			t.Fatalf("aud %s must be accepted: %v", aud, err)
		}
	}
	tok, _ := oa.MintAccessToken("u", "t", "mcp:read", "https://evil.example/mcp")
	if _, err := oa.VerifyAccessToken(tok); err == nil {
		t.Fatal("foreign audience must be rejected")
	}
	// The default stack (no aliases) keeps rejecting the app.memtwig.com audience.
	tok, _ = st.oauth.MintAccessToken("u", "t", "mcp:read", "https://app.memtwig.com/mcp")
	if _, err := st.oauth.VerifyAccessToken(tok); err == nil {
		t.Fatal("aliases must be opt-in")
	}
}

func TestOAuthRefreshIdempotentReplayInGraceWindow(t *testing.T) {
	st := newTestStack(t, 10)
	ctx := context.Background()
	u, tn, _ := st.store.CreateUserWithTenant(ctx, "refresh@example.com", "", 10, st.now)
	rt1 := randomToken(32)
	if err := st.store.CreateOAuthRefreshToken(ctx, OAuthRefreshToken{
		TokenHash: hashToken(rt1), FamilyID: "fam_test", ClientID: "client_1", UserID: u.ID, TenantID: tn.ID,
		Scope: "mcp:read mcp:write", Resource: "https://mcp.memtwig.com/mcp",
		ExpiresAt: st.now.Add(DefaultRefreshTokenTTL), CreatedAt: st.now,
	}); err != nil {
		t.Fatal(err)
	}
	type tokResp struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int    `json:"expires_in"`
		Error        string `json:"error"`
	}
	refresh := func(rt string) (int, tokResp) {
		form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {rt}, "client_id": {"client_1"}}
		req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		st.server.ServeHTTP(rec, req)
		var out tokResp
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	code, first := refresh(rt1)
	if code != http.StatusOK || first.RefreshToken == "" || first.ExpiresIn != 3600 {
		t.Fatalf("first refresh: %d %+v", code, first)
	}
	// A concurrent/retried refresh with rt1 inside 30s gets the identical pair.
	st.now = st.now.Add(29 * time.Second)
	code, replay := refresh(rt1)
	if code != http.StatusOK || replay.AccessToken != first.AccessToken || replay.RefreshToken != first.RefreshToken {
		t.Fatalf("grace replay must be idempotent: %d %+v vs %+v", code, replay, first)
	}
	// A different client cannot use the replay cache.
	form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {rt1}, "client_id": {"other"}}
	req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	st.server.ServeHTTP(rec, req)
	if rec.Code == http.StatusOK {
		t.Fatalf("replay must be bound to the client: %s", rec.Body.String())
	}
	// The rotated token keeps working (family not revoked inside the window).
	code, second := refresh(first.RefreshToken)
	if code != http.StatusOK || second.RefreshToken == first.RefreshToken {
		t.Fatalf("rt2 rotation: %d %+v", code, second)
	}

	// Outside the grace window, reuse of an old token revokes the whole family.
	st.now = st.now.Add(31 * time.Second)
	code, reuse := refresh(rt1)
	if code != http.StatusBadRequest || reuse.Error != "invalid_grant" {
		t.Fatalf("reuse after grace: %d %+v", code, reuse)
	}
	if code, _ := refresh(second.RefreshToken); code != http.StatusBadRequest {
		t.Fatalf("family must be revoked after reuse, got %d", code)
	}
}

// --- Latency ------------------------------------------------------------------------------------

// TestCloudReadPathLatency checks the warm read path (cached snapshot, clean index, shared lock)
// stays well under the 80ms p95 budget on a realistic small vault.
func TestCloudReadPathLatency(t *testing.T) {
	if testing.Short() {
		t.Skip("latency check")
	}
	h, tm := newStatelessHandler(t, map[string]Principal{"a": {TenantID: "alice"}}, nil)
	ctx := context.Background()
	_ = tm.WithTenant(ctx, "alice", TenantOptions{}, func(tc *TenantContext) error {
		for i := 0; i < 200; i++ {
			dir := []string{"projects", "people", "notes", "decisions"}[i%4]
			_ = os.MkdirAll(filepath.Join(tc.VaultDir, dir), 0o755)
			body := fmt.Sprintf("# Note %d\nstatus: active\n\nTopic %d about kayaks, budgets and roadmap item %d.\n", i, i%17, i)
			_ = os.WriteFile(filepath.Join(tc.VaultDir, dir, fmt.Sprintf("n%03d.md", i)), []byte(body), 0o644)
		}
		return nil
	})
	// Warm-up: refresh index + snapshot once.
	postMCP(h, "a", toolCallBody("get_context", nil), nil)

	measure := func(body string) time.Duration {
		var d []time.Duration
		for i := 0; i < 30; i++ {
			start := time.Now()
			rec := postMCP(h, "a", body, nil)
			d = append(d, time.Since(start))
			if rec.Code != http.StatusOK {
				t.Fatalf("%d %s", rec.Code, rec.Body.String())
			}
		}
		sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
		return d[len(d)*95/100]
	}
	for name, body := range map[string]string{
		"search":      toolCallBody("search", map[string]any{"query": "kayaks roadmap"}),
		"get_context": toolCallBody("get_context", map[string]any{"focus": "budgets"}),
		"fetch":       toolCallBody("fetch", map[string]any{"id": "notes/n002.md"}),
	} {
		if p95 := measure(body); p95 > 80*time.Millisecond {
			t.Fatalf("%s p95 %s exceeds 80ms", name, p95)
		} else {
			t.Logf("%s p95 = %s", name, p95)
		}
	}
	_ = mcp.ProtocolVersionLatest
}
