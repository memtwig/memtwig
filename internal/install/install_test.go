package install_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/memtwig/memtwig/internal/install"
)

func TestInstallClaudeCursorCodex(t *testing.T) {
	home := t.TempDir()

	// Claude: first install writes settings.json, second install is idempotent
	r1, err := install.Install("claude", "/usr/local/bin/memtwig", home, false)
	if err != nil || !r1.Changed {
		t.Fatalf("claude install 1 failed: %+v err=%v", r1, err)
	}
	r2, err := install.Install("claude", "/usr/local/bin/memtwig", home, false)
	if err != nil || r2.Changed {
		t.Fatalf("claude install 2 should be idempotent: %+v err=%v", r2, err)
	}

	// Cursor
	rc, err := install.Install("cursor", "/usr/local/bin/memtwig", home, false)
	if err != nil || !rc.Changed {
		t.Fatalf("cursor install failed: %+v err=%v", rc, err)
	}
	rawCursor, err := os.ReadFile(filepath.Join(home, ".cursor", "mcp.json"))
	if err != nil || !strings.Contains(string(rawCursor), "memtwig") {
		t.Fatalf("cursor mcp.json missing memtwig")
	}

	// Codex
	rx, err := install.Install("codex", "/usr/local/bin/memtwig", home, false)
	if err != nil || !rx.Changed {
		t.Fatalf("codex install failed: %+v err=%v", rx, err)
	}
	rawCodex, err := os.ReadFile(filepath.Join(home, ".codex", "config.toml"))
	if err != nil || !strings.Contains(string(rawCodex), "[mcp_servers.memtwig]") {
		t.Fatalf("codex config.toml missing memtwig")
	}
}

func TestInstallAntigravityHermesAndAll(t *testing.T) {
	home := t.TempDir()

	// Seed Antigravity T3 config with existing impeccable + firecrawl
	agCfg := filepath.Join(home, ".t3", "userdata", "providers", "antigravity", "prof1", "config")
	if err := os.MkdirAll(agCfg, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agCfg, "hooks.json"), []byte(`{"impeccable":{"Stop":[]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agCfg, "mcp_config.json"), []byte(`{"mcpServers":{"firecrawl":{"command":"fc","args":["mcp"]}}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Seed Hermes config with comments
	hermesDir := filepath.Join(home, ".hermes")
	if err := os.MkdirAll(hermesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hermesDir, "config.yaml"), []byte("# top comment\nmcp_servers:\n  firecrawl:\n    command: fc\n    enabled: true\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Install Antigravity
	ra, err := install.Install("antigravity", "/usr/local/bin/memtwig", home, false)
	if err != nil || !ra.Changed {
		t.Fatalf("antigravity install failed: %+v err=%v", ra, err)
	}
	hooksRaw, _ := os.ReadFile(filepath.Join(agCfg, "hooks.json"))
	mcpRaw, _ := os.ReadFile(filepath.Join(agCfg, "mcp_config.json"))
	if !strings.Contains(string(hooksRaw), "impeccable") || !strings.Contains(string(hooksRaw), "session-start") || !strings.Contains(string(hooksRaw), "PreInvocation") {
		t.Fatalf("unexpected antigravity hooks.json: %s", string(hooksRaw))
	}
	if !strings.Contains(string(mcpRaw), "firecrawl") || !strings.Contains(string(mcpRaw), "memtwig") {
		t.Fatalf("unexpected antigravity mcp_config.json: %s", string(mcpRaw))
	}
	// Idempotent
	ra2, err := install.Install("antigravity", "/usr/local/bin/memtwig", home, false)
	if err != nil || ra2.Changed {
		t.Fatalf("antigravity install should be idempotent: %+v err=%v", ra2, err)
	}

	// Install Hermes (comment-preserving)
	rh, err := install.Install("hermes", "/usr/local/bin/memtwig", home, false)
	if err != nil || !rh.Changed {
		t.Fatalf("hermes install failed: %+v err=%v", rh, err)
	}
	hermesRaw, _ := os.ReadFile(filepath.Join(hermesDir, "config.yaml"))
	if !strings.Contains(string(hermesRaw), "# top comment") || !strings.Contains(string(hermesRaw), "memtwig:") || !strings.Contains(string(hermesRaw), "firecrawl:") {
		t.Fatalf("unexpected hermes config.yaml: %s", string(hermesRaw))
	}
	rh2, err := install.Install("hermes", "/usr/local/bin/memtwig", home, false)
	if err != nil || rh2.Changed {
		t.Fatalf("hermes install should be idempotent: %+v err=%v", rh2, err)
	}

	// InstallAll covers existing targets idempotently + detects newly added Codex
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	results, err := install.InstallAll("/usr/local/bin/memtwig", home, false)
	if err != nil || len(results) != 3 {
		t.Fatalf("expected 3 results from InstallAll (codex, antigravity, hermes), got %+v err=%v", results, err)
	}
}

func TestInstallPi(t *testing.T) {
	home := t.TempDir()
	mcpPath := filepath.Join(home, ".pi", "agent", "mcp.json")
	extPath := filepath.Join(home, ".pi", "agent", "extensions", "memtwig.ts")

	// Dry run writes nothing.
	rd, err := install.Install("pi", "/usr/local/bin/memtwig", home, true)
	if err != nil || !rd.Changed || !rd.DryRun {
		t.Fatalf("pi dry-run failed: %+v err=%v", rd, err)
	}
	if _, err := os.Stat(mcpPath); !os.IsNotExist(err) {
		t.Fatalf("dry-run must not write %s", mcpPath)
	}

	// First install writes mcp.json (keeping other servers) and the extension.
	if err := os.MkdirAll(filepath.Dir(mcpPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mcpPath, []byte(`{"mcpServers":{"other":{"command":"x","args":["mcp"]}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	r1, err := install.Install("pi", "/usr/local/bin/memtwig", home, false)
	if err != nil || !r1.Changed {
		t.Fatalf("pi install 1 failed: %+v err=%v", r1, err)
	}
	mcpRaw, err := os.ReadFile(mcpPath)
	if err != nil {
		t.Fatal(err)
	}
	var mcp struct {
		Servers map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(mcpRaw, &mcp); err != nil {
		t.Fatalf("invalid mcp.json %s: %v", string(mcpRaw), err)
	}
	if _, ok := mcp.Servers["other"]; !ok {
		t.Fatalf("existing server lost: %s", string(mcpRaw))
	}
	got := mcp.Servers["memtwig"]
	if got.Command != "/usr/local/bin/memtwig" || len(got.Args) != 1 || got.Args[0] != "mcp" {
		t.Fatalf("unexpected memtwig mcp entry: %+v (%s)", got, string(mcpRaw))
	}
	extRaw, err := os.ReadFile(extPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"memtwig:managed-extension", `const MEMTWIG_BIN = "/usr/local/bin/memtwig";`, `"hook", "pi"`, "session-start", "before_agent_start", "additionalContext"} {
		if !strings.Contains(string(extRaw), want) {
			t.Fatalf("extension missing %q:\n%s", want, string(extRaw))
		}
	}
	if strings.Contains(string(extRaw), "__MEMTWIG_BIN__") {
		t.Fatalf("extension still contains the binary placeholder")
	}

	// Second install is idempotent.
	r2, err := install.Install("pi", "/usr/local/bin/memtwig", home, false)
	if err != nil || r2.Changed {
		t.Fatalf("pi install 2 should be idempotent: %+v err=%v", r2, err)
	}

	// A new binary path refreshes both the managed extension and our MCP entry.
	r3, err := install.Install("pi", "/opt/memtwig", home, false)
	if err != nil || !r3.Changed {
		t.Fatalf("pi install with new bin should update: %+v err=%v", r3, err)
	}
	mcpRaw, _ = os.ReadFile(mcpPath)
	extRaw, _ = os.ReadFile(extPath)
	if !strings.Contains(string(mcpRaw), "/opt/memtwig") || !strings.Contains(string(extRaw), `const MEMTWIG_BIN = "/opt/memtwig";`) {
		t.Fatalf("new bin path not applied:\n%s\n%s", string(mcpRaw), string(extRaw))
	}

	// A hand-written extension (no marker) and a custom MCP wrapper are left alone.
	custom := "// mine\n"
	if err := os.WriteFile(extPath, []byte(custom), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mcpPath, []byte(`{"mcpServers":{"memtwig":{"command":"/usr/local/bin/my-wrapper","args":["mcp"]}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	r4, err := install.Install("pi", "/opt/memtwig", home, false)
	if err != nil || r4.Changed {
		t.Fatalf("pi install must not touch unmanaged config: %+v err=%v", r4, err)
	}
	extRaw, _ = os.ReadFile(extPath)
	mcpRaw, _ = os.ReadFile(mcpPath)
	if string(extRaw) != custom || !strings.Contains(string(mcpRaw), "my-wrapper") {
		t.Fatalf("unmanaged config was modified:\n%s\n%s", string(extRaw), string(mcpRaw))
	}
}

func TestInstallAllDetectsPi(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".pi", "agent"), 0o755); err != nil {
		t.Fatal(err)
	}
	results, err := install.InstallAll("/usr/local/bin/memtwig", home, false)
	if err != nil || len(results) != 1 || results[0].Harness != "pi" || !results[0].Changed {
		t.Fatalf("expected InstallAll to connect pi, got %+v err=%v", results, err)
	}
}
