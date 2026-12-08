package cloud_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/memtwig/memtwig/internal/cloud"
	"github.com/memtwig/memtwig/internal/mcp"
)

func TestValidateTenantID(t *testing.T) {
	valid := []string{"a", "tenant-1", "ten_01abc", "user99-prod_eu"}
	for _, id := range valid {
		if err := cloud.ValidateTenantID(id); err != nil {
			t.Fatalf("expected %q to be valid, got %v", id, err)
		}
	}
	invalid := []string{
		"",
		".",
		"..",
		"../escape",
		"a/b",
		`a\b`,
		"-leading",
		"_leading",
		"UPPER",
		"has space",
		"dot.in.name",
		strings.Repeat("a", 65),
	}
	for _, id := range invalid {
		if err := cloud.ValidateTenantID(id); !errors.Is(err, cloud.ErrInvalidTenantID) {
			t.Fatalf("expected ErrInvalidTenantID for %q, got %v", id, err)
		}
	}
}

func TestTenantIsolationAndWAL(t *testing.T) {
	mgr, err := cloud.NewTenantManager(cloud.TenantManagerConfig{
		DataRoot: t.TempDir(),
		MaxOpen:  8,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	auth := cloud.AuthenticatorFunc(func(r *http.Request) (cloud.Principal, error) {
		tid := r.Header.Get("X-Test-Tenant")
		if tid == "" {
			return cloud.Principal{}, cloud.ErrUnauthorized
		}
		return cloud.Principal{TenantID: tid, UserID: "usr_" + tid}, nil
	})
	h, err := cloud.NewMCPHandler(cloud.MCPHandlerConfig{
		Tenants: mgr,
		Auth:    auth,
		Version: "1.7.1-cloud-test",
	})
	if err != nil {
		t.Fatal(err)
	}

	callTool := func(tenant, tool string, args map[string]any) string {
		t.Helper()
		payload, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "tools/call",
			"params": map[string]any{
				"name":      tool,
				"arguments": args,
			},
		})
		req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(payload))
		req.Header.Set("X-Test-Tenant", tenant)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("tenant %s tool %s status=%d body=%s", tenant, tool, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}

	callTool("tenant-a", "memory_write", map[string]any{
		"vault":   "personal",
		"path":    "notes/secret-a.md",
		"content": "# Alpha\nUniqueTokenAlpha991\n",
	})
	callTool("tenant-b", "memory_write", map[string]any{
		"vault":   "personal",
		"path":    "notes/secret-b.md",
		"content": "# Beta\nUniqueTokenBeta772\n",
	})

	searchA := callTool("tenant-a", "memory_search", map[string]any{"query": "UniqueTokenAlpha991"})
	if !strings.Contains(searchA, "UniqueTokenAlpha991") {
		t.Fatalf("tenant-a did not find its own note: %s", searchA)
	}
	crossA := callTool("tenant-a", "memory_search", map[string]any{"query": "UniqueTokenBeta772"})
	if strings.Contains(crossA, "UniqueTokenBeta772") {
		t.Fatalf("cross-tenant leak! tenant-a saw tenant-b data: %s", crossA)
	}

	// Verify WAL mode on tenant-a SQLite database.
	err = mgr.WithTenant(context.Background(), "tenant-a", cloud.TenantOptions{}, func(tc *cloud.TenantContext) error {
		var mode string
		if err := tc.Store.DB.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil {
			return err
		}
		if strings.ToLower(mode) != "wal" {
			return fmt.Errorf("expected WAL mode, got %q", mode)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestLRUEvictionAndIdleTTL(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	clock := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		nowMu.Lock()
		now = now.Add(d)
		nowMu.Unlock()
	}

	mgr, err := cloud.NewTenantManager(cloud.TenantManagerConfig{
		DataRoot: t.TempDir(),
		MaxOpen:  2,
		IdleTTL:  5 * time.Minute,
		Now:      clock,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	ctx := context.Background()
	for _, tid := range []string{"ten-1", "ten-2", "ten-3"} {
		if err := mgr.EnsureTenant(ctx, tid); err != nil {
			t.Fatalf("EnsureTenant(%s): %v", tid, err)
		}
		advance(1 * time.Second)
	}

	if got := mgr.OpenCount(); got != 2 {
		t.Fatalf("expected OpenCount=2 after LRU eviction, got %d", got)
	}

	// Reopening evicted ten-1 must work seamlessly.
	if err := mgr.EnsureTenant(ctx, "ten-1"); err != nil {
		t.Fatalf("reopen ten-1: %v", err)
	}
	if got := mgr.OpenCount(); got != 2 {
		t.Fatalf("expected OpenCount=2 after reopen, got %d", got)
	}

	// Advance past IdleTTL and evict all idle entries.
	advance(10 * time.Minute)
	evicted := mgr.EvictIdle()
	if evicted != 2 || mgr.OpenCount() != 0 {
		t.Fatalf("expected 2 evicted and OpenCount=0, got evicted=%d open=%d", evicted, mgr.OpenCount())
	}
}

func TestConcurrentWritesPerTenant(t *testing.T) {
	mgr, err := cloud.NewTenantManager(cloud.TenantManagerConfig{
		DataRoot: t.TempDir(),
		MaxOpen:  4,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	ctx := context.Background()
	const workers = 12
	var wg sync.WaitGroup
	errCh := make(chan error, workers*2)

	for i := 0; i < workers; i++ {
		i := i
		wg.Add(2)
		// Same tenant concurrent writes (serialized by per-tenant mutex).
		go func() {
			defer wg.Done()
			err := mgr.WithTenant(ctx, "hot-tenant", cloud.TenantOptions{}, func(tc *cloud.TenantContext) error {
				rel := fmt.Sprintf("notes/n-%02d.md", i)
				abs := filepath.Join(tc.VaultDir, filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
					return err
				}
				content := fmt.Sprintf("# Note %d\nConcurrent payload %d.\n", i, i)
				if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
					return err
				}
				_, err := tc.Store.EnsureFresh(ctx, tc.Cfg)
				return err
			})
			if err != nil {
				errCh <- err
			}
		}()

		// Different tenants in parallel.
		go func() {
			defer wg.Done()
			tid := fmt.Sprintf("parallel-%02d", i%4)
			err := mgr.WithTenant(ctx, tid, cloud.TenantOptions{}, func(tc *cloud.TenantContext) error {
				abs := filepath.Join(tc.VaultDir, fmt.Sprintf("item-%d.md", i))
				if err := os.WriteFile(abs, []byte(fmt.Sprintf("# Item %d\nBody.\n", i)), 0o644); err != nil {
					return err
				}
				_, err := tc.Store.EnsureFresh(ctx, tc.Cfg)
				return err
			})
			if err != nil {
				errCh <- err
			}
		}()
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent tenant write error: %v", err)
	}

	// Verify all 12 notes exist in hot-tenant index.
	err = mgr.WithTenant(ctx, "hot-tenant", cloud.TenantOptions{}, func(tc *cloud.TenantContext) error {
		var cnt int
		if err := tc.Store.DB.QueryRow(`SELECT COUNT(*) FROM documents`).Scan(&cnt); err != nil {
			return err
		}
		if cnt != workers {
			return fmt.Errorf("expected %d indexed documents, got %d", workers, cnt)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestExportZIPAndRevertCuratorCommit(t *testing.T) {
	mgr, err := cloud.NewTenantManager(cloud.TenantManagerConfig{
		DataRoot: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	ctx := context.Background()
	const tid = "ten-zip"

	// Initial state: no curator commits yet.
	if err := mgr.EnsureTenant(ctx, tid); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.RevertLastCuratorCommit(ctx, tid); !errors.Is(err, cloud.ErrNoCuratorCommit) {
		t.Fatalf("expected ErrNoCuratorCommit, got %v", err)
	}

	// Write initial user notes and commit.
	origContent := "# Goals\n- [2026-12-01 · user] Ship MVP\n"
	err = mgr.WithTenant(ctx, tid, cloud.TenantOptions{}, func(tc *cloud.TenantContext) error {
		if err := os.MkdirAll(filepath.Join(tc.VaultDir, "projects"), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(tc.VaultDir, "projects", "goals.md"), []byte(origContent), 0o644); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(tc.VaultDir, "ignored.txt"), []byte("not markdown"), 0o644); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if sha, err := mgr.CommitTenant(ctx, tid, "user: initial note"); err != nil || sha == "" {
		t.Fatalf("CommitTenant failed: sha=%q err=%v", sha, err)
	}

	// Simulate nightly curator edit + CommitCurator.
	curatedContent := "# Goals\n- [2026-12-02 · curator] Consolidated goal\n"
	err = mgr.WithTenant(ctx, tid, cloud.TenantOptions{}, func(tc *cloud.TenantContext) error {
		if err := os.WriteFile(filepath.Join(tc.VaultDir, "projects", "goals.md"), []byte(curatedContent), 0o644); err != nil {
			return err
		}
		_, err := tc.Store.EnsureFresh(ctx, tc.Cfg)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if sha, err := mgr.CommitCurator(ctx, tid, "consolidate goals"); err != nil || sha == "" {
		t.Fatalf("CommitCurator failed: sha=%q err=%v", sha, err)
	}

	// ExportZIP must stream only .md files and exclude .git and non-markdown files.
	var zipBuf bytes.Buffer
	if err := mgr.ExportZIP(ctx, tid, &zipBuf); err != nil {
		t.Fatalf("ExportZIP failed: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(zipBuf.Bytes()), int64(zipBuf.Len()))
	if err != nil {
		t.Fatalf("invalid zip archive: %v", err)
	}
	if len(zr.File) != 1 || zr.File[0].Name != "projects/goals.md" {
		names := make([]string, len(zr.File))
		for i, f := range zr.File {
			names[i] = f.Name
		}
		t.Fatalf("unexpected zip entries: %v", names)
	}
	rc, err := zr.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	zippedBytes, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(zippedBytes) != curatedContent {
		t.Fatalf("zip content mismatch: got %q, want %q", string(zippedBytes), curatedContent)
	}

	// RevertLastCuratorCommit must restore original note content and refresh SQLite index.
	revertSHA, err := mgr.RevertLastCuratorCommit(ctx, tid)
	if err != nil || revertSHA == "" {
		t.Fatalf("RevertLastCuratorCommit failed: sha=%q err=%v", revertSHA, err)
	}
	err = mgr.WithTenant(ctx, tid, cloud.TenantOptions{}, func(tc *cloud.TenantContext) error {
		raw, err := os.ReadFile(filepath.Join(tc.VaultDir, "projects", "goals.md"))
		if err != nil {
			return err
		}
		if string(raw) != origContent {
			return fmt.Errorf("expected reverted content %q, got %q", origContent, string(raw))
		}
		var body string
		if err := tc.Store.DB.QueryRow(`SELECT content FROM chunks WHERE rel_path = 'projects/goals.md' LIMIT 1`).Scan(&body); err != nil {
			return err
		}
		if !strings.Contains(body, "Ship MVP") {
			return fmt.Errorf("index not refreshed after revert: %q", body)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestStreamableHTTPMCP(t *testing.T) {
	mgr, err := cloud.NewTenantManager(cloud.TenantManagerConfig{
		DataRoot: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	var mutatedCount atomic.Int32
	auth := cloud.AuthenticatorFunc(func(r *http.Request) (cloud.Principal, error) {
		switch r.Header.Get("Authorization") {
		case "Bearer token-alice":
			return cloud.Principal{TenantID: "alice", UserID: "u_alice"}, nil
		case "Bearer token-bob":
			return cloud.Principal{TenantID: "bob", UserID: "u_bob"}, nil
		case "Bearer token-ro":
			return cloud.Principal{TenantID: "alice", UserID: "u_alice", ReadOnly: true}, nil
		default:
			return cloud.Principal{}, cloud.ErrUnauthorized
		}
	})

	h, err := cloud.NewMCPHandler(cloud.MCPHandlerConfig{
		Tenants:                      mgr,
		Auth:                         auth,
		Version:                      "1.7.1-cloud",
		ProtectedResourceMetadataURL: "https://mcp.memtwig.com/.well-known/oauth-protected-resource",
		OnTenantMutated: func(_ context.Context, tenantID string) {
			if tenantID == "alice" {
				mutatedCount.Add(1)
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Unauthorized returns 401 + WWW-Authenticate with resource_metadata.
	req401 := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{}`))
	rec401 := httptest.NewRecorder()
	h.ServeHTTP(rec401, req401)
	if rec401.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rec401.Code)
	}
	if ww := rec401.Header().Get("WWW-Authenticate"); !strings.Contains(ww, "resource_metadata=") {
		t.Fatalf("missing resource_metadata in WWW-Authenticate: %q", ww)
	}

	// 2. POST initialize creates session and sets MCP-Protocol-Version + Mcp-Session-Id.
	initBody := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`
	reqInit := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(initBody))
	reqInit.Header.Set("Authorization", "Bearer token-alice")
	recInit := httptest.NewRecorder()
	h.ServeHTTP(recInit, reqInit)
	if recInit.Code != http.StatusOK {
		t.Fatalf("initialize status=%d body=%s", recInit.Code, recInit.Body.String())
	}
	sessID := recInit.Header().Get(cloud.HeaderSessionID)
	if sessID == "" {
		t.Fatal("expected Mcp-Session-Id header on initialize")
	}
	// A supported requested revision is echoed back (dual-era negotiation).
	if proto := recInit.Header().Get(cloud.HeaderProtocolVersion); proto != mcp.ProtocolVersionDefault {
		t.Fatalf("expected MCP-Protocol-Version %q, got %q", mcp.ProtocolVersionDefault, proto)
	}
	if strings.Contains(recInit.Body.String(), "memtwig curate") {
		t.Fatalf("cloud MCP initialize must not include CLI instructions: %s", recInit.Body.String())
	}

	// 3. Notification (no ID) returns 202 Accepted with empty body.
	reqNotif := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	reqNotif.Header.Set("Authorization", "Bearer token-alice")
	reqNotif.Header.Set(cloud.HeaderSessionID, sessID)
	recNotif := httptest.NewRecorder()
	h.ServeHTTP(recNotif, reqNotif)
	if recNotif.Code != http.StatusAccepted || recNotif.Body.Len() != 0 {
		t.Fatalf("expected 202 empty body, got status=%d body=%q", recNotif.Code, recNotif.Body.String())
	}

	// 4. Stateless sessions: the JWT is the boundary. Another tenant presenting alice's
	// session id is served as bob (never alice) and the foreign id is not echoed back.
	reqCross := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"ping"}`))
	reqCross.Header.Set("Authorization", "Bearer token-bob")
	reqCross.Header.Set(cloud.HeaderSessionID, sessID)
	recCross := httptest.NewRecorder()
	h.ServeHTTP(recCross, reqCross)
	if recCross.Code != http.StatusOK || recCross.Header().Get(cloud.HeaderSessionID) == sessID {
		t.Fatalf("expected 200 without echoing alice's session to bob, got %d sess=%q", recCross.Code, recCross.Header().Get(cloud.HeaderSessionID))
	}

	// 5. Write tool triggers OnTenantMutated.
	writeBody := `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"memory_write","arguments":{"vault":"personal","path":"notes/hello.md","content":"# Hello\nWorld\n"}}}`
	reqWrite := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(writeBody))
	reqWrite.Header.Set("Authorization", "Bearer token-alice")
	reqWrite.Header.Set(cloud.HeaderSessionID, sessID)
	recWrite := httptest.NewRecorder()
	h.ServeHTTP(recWrite, reqWrite)
	if recWrite.Code != http.StatusOK {
		t.Fatalf("memory_write status=%d body=%s", recWrite.Code, recWrite.Body.String())
	}
	if mutatedCount.Load() != 1 {
		t.Fatalf("expected OnTenantMutated count=1, got %d", mutatedCount.Load())
	}

	// 6. ReadOnly principal cannot write.
	reqRO := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(writeBody))
	reqRO.Header.Set("Authorization", "Bearer token-ro")
	recRO := httptest.NewRecorder()
	h.ServeHTTP(recRO, reqRO)
	if recRO.Code != http.StatusOK || !strings.Contains(recRO.Body.String(), `"isError":true`) {
		t.Fatalf("expected readonly write error, got status=%d body=%s", recRO.Code, recRO.Body.String())
	}

	// 7. DELETE /mcp terminates the session with 204; a later POST with the same id is
	// accepted transparently (no fatal session_not_found after redeploys or DELETE).
	reqDel := httptest.NewRequest(http.MethodDelete, "/mcp", nil)
	reqDel.Header.Set("Authorization", "Bearer token-alice")
	reqDel.Header.Set(cloud.HeaderSessionID, sessID)
	recDel := httptest.NewRecorder()
	h.ServeHTTP(recDel, reqDel)
	if recDel.Code != http.StatusNoContent {
		t.Fatalf("expected 204 on DELETE, got %d", recDel.Code)
	}

	reqAfterDel := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":4,"method":"ping"}`))
	reqAfterDel.Header.Set("Authorization", "Bearer token-alice")
	reqAfterDel.Header.Set(cloud.HeaderSessionID, sessID)
	recAfterDel := httptest.NewRecorder()
	h.ServeHTTP(recAfterDel, reqAfterDel)
	if recAfterDel.Code != http.StatusOK || recAfterDel.Header().Get(cloud.HeaderSessionID) != sessID {
		t.Fatalf("expected 200 with adopted session after delete, got %d sess=%q", recAfterDel.Code, recAfterDel.Header().Get(cloud.HeaderSessionID))
	}
}
