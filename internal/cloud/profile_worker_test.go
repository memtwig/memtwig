package cloud

import (
	"bytes"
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

func TestWorkerCurateJob_ProfileSynthesisAndOptimisticConcurrency(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	store := NewMemStore()
	tenants, err := NewTenantManager(TenantManagerConfig{DataRoot: tmp})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tenants.Close() }()

	now := time.Now().UTC()
	user, tenant, err := store.CreateUserWithTenant(ctx, "u@example.com", "User", DefaultMaxTenants, now)
	if err != nil {
		t.Fatal(err)
	}
	tenantID := tenant.ID
	_ = user

	// Seed a user note and a profile with user-managed content + auto markers.
	initialProfile := "# My Profile\nUser-managed header.\n\n" +
		curator.ProfileAutoStartMarker + "\n- Old auto\n" + curator.ProfileAutoEndMarker + "\n\nUser footer.\n"
	if err := tenants.WithTenant(ctx, tenantID, TenantOptions{}, func(tc *TenantContext) error {
		if err := os.MkdirAll(filepath.Join(tc.VaultDir, "persona"), 0o755); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Join(tc.VaultDir, "projects"), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(tc.VaultDir, "persona", "profile.md"), []byte(initialProfile), 0o644); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(tc.VaultDir, "projects", "work.md"), []byte("# Work\nBuilding Memtwig Cloud in Go.\n"), 0o644)
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Happy path: mock LLM updates auto section and curator commits it.
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		payload, _ := json.Marshal(map[string]any{
			"changed":       true,
			"auto_markdown": "- Building Memtwig Cloud in Go",
		})
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": string(payload)}},
			},
		})
	}))
	defer llmSrv.Close()

	pool, err := NewWorkerPool(WorkerPoolConfig{
		Store:   store,
		Tenants: tenants,
		LLM: config.LLMConfig{
			Provider: "openai",
			Endpoint: llmSrv.URL,
			Model:    "test-model",
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := store.MarkTenantDirty(ctx, tenantID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.EnqueueCurateJob(ctx, tenantID); err != nil {
		t.Fatal(err)
	}
	processed, err := pool.ProcessOnce(ctx, "wrk-test")
	if err != nil || !processed {
		t.Fatalf("ProcessOnce failed: processed=%v err=%v", processed, err)
	}

	var gotProfile string
	if err := tenants.WithTenant(ctx, tenantID, TenantOptions{}, func(tc *TenantContext) error {
		b, rErr := os.ReadFile(filepath.Join(tc.VaultDir, "persona", "profile.md"))
		gotProfile = string(b)
		return rErr
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gotProfile, "User-managed header.") || !strings.Contains(gotProfile, "User footer.") {
		t.Fatalf("user-managed content outside markers was altered: %q", gotProfile)
	}
	if !strings.Contains(gotProfile, "- Building Memtwig Cloud in Go") {
		t.Fatalf("expected updated auto section, got: %q", gotProfile)
	}

	// Verify Cloud MCP initialize injects the updated profile snippet.
	handler, err := NewMCPHandler(MCPHandlerConfig{
		Tenants: tenants,
		Auth: AuthenticatorFunc(func(r *http.Request) (Principal, error) {
			return Principal{TenantID: tenantID, UserID: "usr_1"}, nil
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on initialize, got %d: %s", rec.Code, rec.Body.String())
	}
	var initResp struct {
		Result struct {
			Instructions string `json:"instructions"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &initResp); err != nil {
		t.Fatalf("unmarshal initialize response: %v", err)
	}
	if !strings.Contains(initResp.Result.Instructions, "<user_profile_data>") || !strings.Contains(initResp.Result.Instructions, "Building Memtwig Cloud in Go") {
		t.Fatalf("cloud MCP initialize missing injected profile: %s", initResp.Result.Instructions)
	}

	// 2. Optimistic concurrency: concurrent edit to persona/profile.md while LLM HTTP call runs
	// must NOT be overwritten (also proves the tenant lock is NOT held during the HTTP call).
	concurrentEdit := "# My Profile\nConcurrent user edit!\n\n" +
		curator.ProfileAutoStartMarker + "\n- User edited during LLM\n" + curator.ProfileAutoEndMarker + "\n"
	raceSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Acquiring WithTenant here succeeds ONLY because the worker released the tenant lock.
		if err := tenants.WithTenant(r.Context(), tenantID, TenantOptions{}, func(tc *TenantContext) error {
			return os.WriteFile(filepath.Join(tc.VaultDir, "persona", "profile.md"), []byte(concurrentEdit), 0o644)
		}); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		payload, _ := json.Marshal(map[string]any{
			"changed":       true,
			"auto_markdown": "- Stale LLM output that must be skipped",
		})
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": string(payload)}},
			},
		})
	}))
	defer raceSrv.Close()

	pool2, err := NewWorkerPool(WorkerPoolConfig{
		Store:   store,
		Tenants: tenants,
		LLM: config.LLMConfig{
			Provider: "openai",
			Endpoint: raceSrv.URL,
			Model:    "test-model",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkTenantDirty(ctx, tenantID, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool2.EnqueueCurateJob(ctx, tenantID); err != nil {
		t.Fatal(err)
	}
	if processed, err := pool2.ProcessOnce(ctx, "wrk-test-2"); err != nil || !processed {
		t.Fatalf("ProcessOnce (concurrency) failed: processed=%v err=%v", processed, err)
	}

	if err := tenants.WithTenant(ctx, tenantID, TenantOptions{}, func(tc *TenantContext) error {
		b, rErr := os.ReadFile(filepath.Join(tc.VaultDir, "persona", "profile.md"))
		gotProfile = string(b)
		return rErr
	}); err != nil {
		t.Fatal(err)
	}
	if gotProfile != concurrentEdit {
		t.Fatalf("concurrent user edit was overwritten!\ngot:  %q\nwant: %q", gotProfile, concurrentEdit)
	}
}
