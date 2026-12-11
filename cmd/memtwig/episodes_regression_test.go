package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/episodic"
	"github.com/memtwig/memtwig/internal/scope"
)

// P0-1 (CLI): in an org cwd, a personal vault exposed only via
// always_include=["persona/**"] never wins automatic episode resolution and
// is refused when named via --vault.
func TestCLIResolveEpisodeVaultOrgSession(t *testing.T) {
	tmp := t.TempDir()
	personalDir := filepath.Join(tmp, "personal")
	orgDir := filepath.Join(tmp, "org")
	for _, d := range []string{personalDir, orgDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Default()
	cfg.Vaults["personal"] = config.VaultConfig{Path: personalDir, Kind: "personal", DefaultWrite: "direct", AlwaysInclude: []string{"persona/**"}}
	cfg.Vaults["org"] = config.VaultConfig{Path: orgDir, Kind: "org", DefaultWrite: "direct", MatchPaths: []string{orgDir + "/**"}}

	oldCwd, oldVault := cwdFlag, vaultFlag
	t.Cleanup(func() { cwdFlag, vaultFlag = oldCwd, oldVault })
	t.Setenv("MEMTWIG_VAULT", "")
	cwdFlag, vaultFlag = orgDir, ""

	av, err := episodeWriteVault(cfg, "default")
	if err != nil {
		t.Fatalf("write vault in org cwd: %v", err)
	}
	if av.Name != "org" {
		t.Fatalf("automatic write resolution picked %q, want org", av.Name)
	}
	av, err = episodeReadVault(cfg, "default")
	if err != nil || av.Name != "org" {
		t.Fatalf("read vault in org cwd: av=%+v err=%v, want org", av, err)
	}

	// The personal vault as resolved in this session must fail the check.
	var personal scope.ActiveVault
	found := false
	for _, a := range scope.Resolve(cfg, orgDir, "") {
		if a.Name == "personal" {
			personal, found = a, true
		}
	}
	if !found || episodePathAllowedCLI(personal, "default") {
		t.Fatalf("personal always_include persona/** must not allow .episodes/, found=%v av=%+v", found, personal)
	}

	// Explicit --vault personal is refused inside the org session.
	vaultFlag = "personal"
	if _, err := episodeWriteVault(cfg, "default"); err == nil || !strings.Contains(err.Error(), ".episodes") {
		t.Fatalf("explicit restricted write vault: err=%v, want .episodes refusal", err)
	}
	if _, err := episodeReadVault(cfg, "default"); err == nil || !strings.Contains(err.Error(), ".episodes") {
		t.Fatalf("explicit restricted read vault: err=%v, want .episodes refusal", err)
	}

	// Explicit --vault still activates an out-of-cwd-scope vault (legacy
	// resolvePrimaryVault semantics) when access is unrestricted.
	cwdFlag, vaultFlag = tmp, "org"
	av, err = episodeReadVault(cfg, "default")
	if err != nil || av.Name != "org" {
		t.Fatalf("explicit org from neutral cwd: av=%+v err=%v", av, err)
	}
}

// P0-2 (CLI): episode add/compress text runs the secret scanner.
func TestCLIScanEpisodeSecrets(t *testing.T) {
	cfg := config.Default()
	secret := "ghp_123456789012345678901234567890123456"
	err := scanEpisodeSecrets(cfg, "deploy token "+secret)
	if err == nil || !strings.Contains(err.Error(), "secret") {
		t.Fatalf("secret text must be rejected, err=%v", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("rejection echoed the secret: %v", err)
	}
	if err := scanEpisodeSecrets(cfg, "perfectly clean episode text"); err != nil {
		t.Fatalf("clean text rejected: %v", err)
	}
}

// End-to-end sanity that the resolved write vault is where episodes land.
func TestCLIWriteVaultLanding(t *testing.T) {
	tmp := t.TempDir()
	personalDir := filepath.Join(tmp, "personal")
	orgDir := filepath.Join(tmp, "org")
	for _, d := range []string{personalDir, orgDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Default()
	cfg.Vaults["personal"] = config.VaultConfig{Path: personalDir, Kind: "personal", DefaultWrite: "direct", AlwaysInclude: []string{"persona/**"}}
	cfg.Vaults["org"] = config.VaultConfig{Path: orgDir, Kind: "org", DefaultWrite: "direct", MatchPaths: []string{orgDir + "/**"}}
	oldCwd, oldVault := cwdFlag, vaultFlag
	t.Cleanup(func() { cwdFlag, vaultFlag = oldCwd, oldVault })
	t.Setenv("MEMTWIG_VAULT", "")
	cwdFlag, vaultFlag = orgDir, ""

	av, err := episodeWriteVault(cfg, "default")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := episodic.Add(config.ExpandHome(av.Config.Path), "default", "2026-01-01", "cli landing probe episode"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(personalDir, ".episodes", "default.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("personal vault received the CLI episode (stat err=%v)", err)
	}
	st, err := episodic.LoadState(orgDir, "default")
	if err != nil || st.Total != 1 {
		t.Fatalf("org episodes total=%d err=%v", st.Total, err)
	}
	if !utf8.ValidString(st.Episodes[0].Text) {
		t.Fatalf("invalid utf8")
	}
}
