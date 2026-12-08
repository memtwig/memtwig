package cloud

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/memtwig/memtwig/internal/index"
	"github.com/memtwig/memtwig/internal/scope"
	"github.com/memtwig/memtwig/internal/search"
)

// A tenant whose index.db predates the v2 schema must be migrated by the write handle
// (EnsureTenant) before the read-only pool opens, and the read handle must then serve
// v2 search plus the atomic hot plane / CSR graph without ever writing.
func TestTenantReadHandleOnMigratedV2Index(t *testing.T) {
	root := t.TempDir()
	mgr, err := NewTenantManager(TenantManagerConfig{DataRoot: root, MaxOpen: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	const tenant = "tv2migrate"
	_, vaultDir, _, dbPath, err := mgr.tenantDirs(tenant)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(vaultDir, "projects"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vaultDir, "projects", "orione.md"), []byte("# Orione\nstatus: active\n\nIl cluster orione usa [[Zefiro]] per i backup.\n<private>ORIONEPRIVATO</private>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Legacy v1-shaped index: derived tables, no schema_version.
	legacy, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE documents(id INTEGER PRIMARY KEY, vault_id TEXT, rel_path TEXT, sha256 TEXT)`,
		`CREATE TABLE chunks(id INTEGER PRIMARY KEY, doc_id INTEGER, content TEXT)`,
		`INSERT INTO documents(vault_id, rel_path, sha256) VALUES('personal','projects/orione.md','stale')`,
	} {
		if _, err := legacy.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	_ = legacy.Close()

	ctx := context.Background()
	if err := mgr.EnsureTenant(ctx, tenant); err != nil {
		t.Fatal(err)
	}
	// First read: dirty index -> write-side refresh. Second read: clean -> mode=ro pool.
	if err := mgr.WithTenantRead(ctx, tenant, TenantOptions{}, func(*TenantContext) error { return nil }); err != nil {
		t.Fatal(err)
	}
	err = mgr.WithTenantRead(ctx, tenant, TenantOptions{}, func(tc *TenantContext) error {
		if !tc.IndexFresh {
			t.Fatal("second read must hit the clean read-only path")
		}
		if v := tc.Store.Meta("schema_version"); v != index.SchemaVersion {
			t.Fatalf("schema_version via read handle = %q, want %q", v, index.SchemaVersion)
		}
		if _, werr := tc.Store.DB.ExecContext(ctx, `DELETE FROM documents`); werr == nil {
			t.Fatal("read handle accepted a write")
		}
		hs := tc.Store.Hot(ctx)
		if hs == nil || hs.Graph == nil || hs.Graph.CSR == nil || hs.Graph.CSR.NumNodes() == 0 {
			t.Fatalf("hot plane/CSR graph not built on the read handle: %+v", hs)
		}
		res, _, qerr := search.Query(ctx, tc.Store, tc.Cfg, scope.Resolve(tc.Cfg, tc.VaultDir, ""), "cluster orione backup", search.Options{TopK: 3, NoVectors: true})
		if qerr != nil {
			return qerr
		}
		if len(res) == 0 || res[0].Path != "projects/orione.md" {
			t.Fatalf("read-handle search results: %+v", res)
		}
		for _, r := range res {
			if strings.Contains(r.Snippet, "ORIONEPRIVATO") {
				t.Fatalf("<private> text reached the tenant index: %q", r.Snippet)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
