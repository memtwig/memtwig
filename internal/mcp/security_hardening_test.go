package mcp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/index"
	"github.com/memtwig/memtwig/internal/lint"
	"github.com/memtwig/memtwig/internal/scope"
)

func TestSecurityHardeningBatch1(t *testing.T) {
	tmp := t.TempDir()
	vaultDir := filepath.Join(tmp, "vault")
	_ = os.MkdirAll(filepath.Join(vaultDir, "persona"), 0o755)
	_ = os.MkdirAll(filepath.Join(vaultDir, "projects"), 0o755)
	_ = os.WriteFile(filepath.Join(vaultDir, "persona", "profile.md"), []byte("# Profile\nPublic\n<private>\nSECRET_PROFILE_LINE\n</private>\n"), 0o644)
	_ = os.WriteFile(filepath.Join(vaultDir, "projects", "secret.md"), []byte("# Secret\npassword: TBD\n\n## Staging\n### Deploy\nstaging-deploy\n\n## Production\n### Deploy\nprod-deploy\n"), 0o644)
	_ = os.WriteFile(filepath.Join(vaultDir, "persona", "locked.md"), []byte("---\nproprietario: vittorio\n---\n# Locked\nbody\n"), 0o644)

	cfg := config.Default()
	cfg.Vaults = map[string]config.VaultConfig{
		"personal": {Path: vaultDir, Kind: "personal", DefaultWrite: "direct"},
	}
	st, err := index.Open(filepath.Join(tmp, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	// 1. memtwig://profile must mask <private> blocks.
	srv := &Server{Cfg: cfg, Store: st, Cwd: tmp}
	prof, err := srv.readProfileResource()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(prof, "SECRET_PROFILE_LINE") {
		t.Fatalf("memtwig://profile leaked <private> content: %s", prof)
	}

	// 2. PathGlobs bypass via "persona/../projects/secret.md" must be rejected on delete and decide.
	scopedSrv := &Server{
		Cfg:   cfg,
		Store: st,
		Cwd:   tmp,
		ForcedActiveVaults: []scope.ActiveVault{{
			Name:       "personal",
			Config:     cfg.Vaults["personal"],
			FullAccess: false,
			PathGlobs:  []string{"persona/**", "decisions/**"},
		}},
	}
	if msg, isErr := scopedSrv.callTool(context.Background(), "memory_delete", map[string]any{"vault": "personal", "path": "persona/../projects/secret.md"}); !isErr {
		t.Fatalf("expected PathGlobs traversal delete to fail, got: %s", msg)
	}
	if msg, isErr := scopedSrv.callTool(context.Background(), "memory_decide", map[string]any{"vault": "personal", "summary": "test", "note_path": "persona/../projects/secret.md"}); !isErr {
		t.Fatalf("expected PathGlobs traversal decide to fail, got: %s", msg)
	}

	// 3. memory_decide must reject dot-prefixed internal paths.
	if msg, isErr := srv.callTool(context.Background(), "memory_decide", map[string]any{"vault": "personal", "summary": "test", "note_path": ".episodes/default.jsonl"}); !isErr {
		t.Fatalf("expected dot-path decide to fail, got: %s", msg)
	}

	// 4. Owner lock via YAML proprietario: blocks memory_edit and memory_delete.
	if msg, isErr := srv.callTool(context.Background(), "memory_edit", map[string]any{"vault": "personal", "path": "persona/locked.md", "op": "str_replace", "old_str": "body", "new_str": "hacked"}); !isErr || !strings.Contains(msg, "owner-locked") {
		t.Fatalf("expected owner-locked refusal on YAML proprietario, got isErr=%v msg=%q", isErr, msg)
	}

	// 5. memory_edit scans full resulting note for secrets (catches split-prefix bypass).
	if msg, isErr := srv.callTool(context.Background(), "memory_edit", map[string]any{"vault": "personal", "path": "projects/secret.md", "op": "str_replace", "old_str": "TBD", "new_str": "SuperSecretValue123456"}); !isErr {
		t.Fatalf("expected secret rejection when str_replace completes password:, got: %s", msg)
	}

	// 6. Duplicate exact section headings must error as ambiguous on edit.
	if msg, isErr := srv.callTool(context.Background(), "memory_edit", map[string]any{"vault": "personal", "path": "projects/secret.md", "op": "replace_section", "section": "Deploy", "content": "x"}); !isErr || !strings.Contains(msg, "ambiguous") {
		t.Fatalf("expected ambiguous error on duplicate ### Deploy heading, got isErr=%v msg=%q", isErr, msg)
	}

	// 7. memory_edit is blocked for RoleReader and RoleProposer.
	for _, role := range []string{RoleReader, RoleProposer} {
		rs := &Server{Cfg: cfg, Store: st, Cwd: tmp, PrincipalRole: role}
		if rs.roleAllowsTool("memory_edit") {
			t.Errorf("role %q must not be allowed memory_edit", role)
		}
	}

	// 8. PEM secret scan catches PKCS8 / ED25519 keys.
	if findings := lint.ScanSecrets("-----BEGIN PKCS8 PRIVATE KEY-----\nabc\n-----END PKCS8 PRIVATE KEY-----", nil); len(findings) == 0 {
		t.Fatal("expected ScanSecrets to catch PKCS8 private key")
	}
}
