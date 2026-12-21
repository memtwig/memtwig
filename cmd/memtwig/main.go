package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/memtwig/memtwig/internal/audit"
	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/curator"
	"github.com/memtwig/memtwig/internal/doctor"
	"github.com/memtwig/memtwig/internal/episodic"
	"github.com/memtwig/memtwig/internal/hook"
	"github.com/memtwig/memtwig/internal/index"
	"github.com/memtwig/memtwig/internal/install"
	"github.com/memtwig/memtwig/internal/lint"
	"github.com/memtwig/memtwig/internal/mcp"
	"github.com/memtwig/memtwig/internal/migrate"
	"github.com/memtwig/memtwig/internal/proposal"
	"github.com/memtwig/memtwig/internal/scope"
	"github.com/memtwig/memtwig/internal/search"
	"github.com/memtwig/memtwig/internal/server"
	"github.com/memtwig/memtwig/internal/split"
	msync "github.com/memtwig/memtwig/internal/sync"
	"github.com/memtwig/memtwig/internal/tui"
	"github.com/memtwig/memtwig/internal/ui"
	"github.com/memtwig/memtwig/internal/upgrade"
	"github.com/memtwig/memtwig/internal/vault"
)

var (
	version   = "2.0.2"
	cfgPath   string
	dbPath    string
	vaultFlag string
	cwdFlag   string
)

func main() {
	root := &cobra.Command{
		Use:          "memtwig",
		Short:        "Git-native, multi-org Markdown memory layer for AI agents",
		Version:      version,
		SilenceUsage: true,
	}
	root.PersistentFlags().StringVar(&cfgPath, "config", "", "path to config.toml (default ~/.config/memtwig/config.toml)")
	root.PersistentFlags().StringVar(&dbPath, "db", "", "path to SQLite index (default ~/.cache/memtwig/index.db)")
	root.PersistentFlags().StringVar(&vaultFlag, "vault", "", "explicit vault override")
	root.PersistentFlags().StringVar(&cwdFlag, "cwd", "", "working directory override for scope resolution")

	// One notice per installed version, on stderr only. JSON output and
	// long-running servers stay clean.
	root.PersistentPreRun = func(cmd *cobra.Command, args []string) {
		switch cmd.Name() {
		case "mcp", "serve", "watch", "hook", "tui", "ui", "help", "completion", "eval":
			return
		}
		if f := cmd.Flags().Lookup("json"); f != nil && f.Value.String() == "true" {
			return
		}
		upgrade.MaybeNotice(os.Stderr, version)
	}

	root.AddGroup(
		&cobra.Group{ID: "start", Title: "Getting Started & Interfaces:"},
		&cobra.Group{ID: "memory", Title: "Search, Vaults & Scope:"},
		&cobra.Group{ID: "govern", Title: "Governance & Hygiene:"},
		&cobra.Group{ID: "connect", Title: "Harnesses & Server:"},
	)

	withGroup := func(id string, c *cobra.Command) *cobra.Command {
		c.GroupID = id
		return c
	}

	root.AddCommand(
		withGroup("start", cmdSetup()),
		withGroup("start", cmdInit()),
		withGroup("start", cmdMigrate()),
		withGroup("start", cmdUI()),
		withGroup("start", cmdTUI()),
		withGroup("start", cmdDoctor()),

		withGroup("memory", cmdSearch()),
		withGroup("memory", cmdStatus()),
		withGroup("memory", cmdVault()),
		withGroup("memory", cmdIndex()),
		withGroup("memory", cmdWatch()),
		withGroup("memory", cmdEpisode()),

		withGroup("govern", cmdProposal()),
		withGroup("govern", cmdDecide()),
		withGroup("govern", cmdInvalidate()),
		withGroup("govern", cmdDelete()),
		withGroup("govern", cmdCurate()),
		withGroup("govern", cmdSplit()),
		withGroup("govern", cmdCheck()),
		withGroup("govern", cmdUpgrade()),
		withGroup("govern", cmdSync()),
		withGroup("govern", cmdEval()),

		withGroup("connect", cmdInstall()),
		withGroup("connect", cmdMCP()),
		withGroup("connect", cmdServe()),
		withGroup("connect", cmdHook()),
		withGroup("connect", cmdVersion()),
	)

	if err := root.Execute(); err != nil {
		os.Exit(1)
	}
}

func cmdSetup() *cobra.Command {
	var dir string
	var name string
	var applyInstall bool
	cmd := &cobra.Command{
		Use:   "setup",
		Short: "One-command setup: create or import personal vault, index it, and detect AI harnesses",
		RunE: func(cmd *cobra.Command, args []string) error {
			abs, err := filepath.Abs(config.ExpandHome(dir))
			if err != nil {
				return err
			}
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return err
			}

			if _, exists := cfg.Vaults[name]; !exists {
				if _, statErr := os.Stat(abs); os.IsNotExist(statErr) {
					if err := vault.InitWithOptions(abs, vault.InitOptions{GitInit: true}); err != nil {
						return err
					}
					fmt.Printf("1. Created personal vault %q at %s\n", name, abs)
				} else {
					fmt.Printf("1. Imported existing notes folder %q at %s\n", name, abs)
				}
				cfg.Vaults[name] = config.VaultConfig{
					Path:          abs,
					Kind:          "personal",
					DefaultWrite:  "direct",
					AlwaysInclude: []string{"persona/**"},
					MaxNoteBytes:  8192,
				}
				if err := config.Save(cfgPath, cfg); err != nil {
					return err
				}
			} else {
				fmt.Printf("1. Vault %q already configured (%s)\n", name, cfg.Vaults[name].Path)
			}

			st, err := index.Open(dbPath)
			if err != nil {
				return err
			}
			defer st.Close()
			stats, err := st.RebuildOrUpdate(context.Background(), cfg, false)
			if err != nil {
				return err
			}
			fmt.Printf("2. Indexed %d vault(s): %d updated, %d skipped, %d chunks\n",
				stats.Vaults, stats.Indexed, stats.Skipped, stats.Chunks)

			home, _ := os.UserHomeDir()
			type candidate struct {
				id, label string
				present   bool
			}
			t3Ag, _ := filepath.Glob(filepath.Join(home, ".t3", "userdata", "providers", "antigravity", "*", "config"))
			hasDir := func(p string) bool {
				info, err := os.Stat(p)
				return err == nil && info.IsDir()
			}
			hasFile := func(p string) bool {
				info, err := os.Stat(p)
				return err == nil && !info.IsDir()
			}
			candidates := []candidate{
				{"claude", "Claude Code", hasDir(filepath.Join(home, ".claude"))},
				{"cursor", "Cursor", hasDir(filepath.Join(home, ".cursor"))},
				{"codex", "Codex", hasDir(filepath.Join(home, ".codex"))},
				{"antigravity", "Antigravity", len(t3Ag) > 0 || hasDir(filepath.Join(home, ".gemini", "antigravity"))},
				{"hermes", "Hermes", hasFile(filepath.Join(home, ".hermes", "config.yaml"))},
				{"pi", "Pi", hasDir(filepath.Join(home, ".pi"))},
			}
			var found []candidate
			for _, c := range candidates {
				if c.present {
					found = append(found, c)
				}
			}
			if len(found) == 0 {
				fmt.Println("3. No AI harness config folders detected yet (run `memtwig install <claude|cursor|codex|antigravity|hermes|pi|all>` anytime)")
			} else if applyInstall {
				fmt.Println("3. Connecting detected AI harnesses:")
				results, err := install.InstallAll("", "", false)
				if err != nil {
					fmt.Printf("   - error (%v)\n", err)
				}
				for _, res := range results {
					state := "updated"
					if !res.Changed {
						state = "already configured"
					}
					fmt.Printf("   - %s: %s (%s)\n", res.Harness, res.ConfigPath, state)
				}
			} else {
				fmt.Println("3. Detected AI harnesses (pass `--install` or run `memtwig install all`):")
				for _, c := range found {
					fmt.Printf("   - %s -> memtwig install %s\n", c.label, c.id)
				}
			}

			fmt.Println("\nNext:")
			fmt.Println("  memtwig ui                      # open local Studio Web UI")
			fmt.Println("  memtwig tui                     # open terminal UI")
			fmt.Println("  memtwig curate --print-routine  # copyable nightly routine for your agent")
			fmt.Println("  memtwig search \"query\"          # search active vaults")
			return nil
		},
	}
	cmd.Flags().StringVar(&dir, "dir", "~/notes", "personal vault directory to create or import")
	cmd.Flags().StringVar(&name, "name", "personal", "vault name")
	cmd.Flags().BoolVar(&applyInstall, "install", false, "automatically install hooks/MCP into detected harnesses")
	return cmd
}

func cmdVersion() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print memtwig version",
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Println("memtwig", version)
		},
	}
}

func cmdInit() *cobra.Command {
	var registerName string
	var kind, defaultWrite string
	var matchPaths, matchRemotes, alwaysInclude []string
	var noScaffold, noGit bool
	cmd := &cobra.Command{
		Use:   "init [path]",
		Short: "Initialize a new memtwig vault directory (with git init and optional routing)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target := "."
			if len(args) == 1 {
				target = args[0]
			}
			abs, err := filepath.Abs(config.ExpandHome(target))
			if err != nil {
				return err
			}
			skipSample := noScaffold || (kind == "org" && !cmd.Flags().Changed("no-scaffold"))
			if err := vault.InitWithOptions(abs, vault.InitOptions{
				NoScaffold: skipSample,
				GitInit:    !noGit,
			}); err != nil {
				return err
			}
			fmt.Printf("initialized vault at %s\n", abs)
			if registerName != "" {
				cfg, err := config.Load(cfgPath)
				if err != nil {
					return err
				}
				dw := defaultWrite
				if dw == "" {
					if kind == "org" {
						dw = "propose"
					} else {
						dw = "direct"
					}
				}
				cfg.Vaults[registerName] = config.VaultConfig{
					Path:            abs,
					Kind:            kind,
					DefaultWrite:    dw,
					MatchPaths:      matchPaths,
					MatchGitRemotes: matchRemotes,
					AlwaysInclude:   alwaysInclude,
					MaxNoteBytes:    8192,
				}
				if err := config.Save(cfgPath, cfg); err != nil {
					return err
				}
				fmt.Printf("registered vault %q (%s, write=%s) in config\n", registerName, kind, dw)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&registerName, "name", "", "register the vault under this name in config.toml")
	cmd.Flags().StringVar(&kind, "kind", "personal", "vault kind: personal | org")
	cmd.Flags().StringVar(&defaultWrite, "write", "", "direct | propose | readonly")
	cmd.Flags().StringSliceVar(&matchPaths, "match-path", nil, "workspace path glob(s) that activate this vault")
	cmd.Flags().StringSliceVar(&matchRemotes, "match-remote", nil, "git remote glob(s) that activate this vault")
	cmd.Flags().StringSliceVar(&alwaysInclude, "always-include", nil, "path globs inside personal vault always included in org scopes")
	cmd.Flags().BoolVar(&noScaffold, "no-scaffold", false, "do not create projects/getting-started.md (default true for --kind org)")
	cmd.Flags().BoolVar(&noGit, "no-git", false, "skip git init inside the vault directory")
	return cmd
}

func cmdVault() *cobra.Command {
	vc := &cobra.Command{
		Use:   "vault",
		Short: "Manage configured vaults",
	}

	var kind, defaultWrite string
	var matchPaths, matchRemotes, alwaysInclude []string
	addCmd := &cobra.Command{
		Use:   "add <name> <path>",
		Short: "Register an existing directory as a vault",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			abs, err := filepath.Abs(config.ExpandHome(args[1]))
			if err != nil {
				return err
			}
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return err
			}
			if defaultWrite == "" {
				if kind == "org" {
					defaultWrite = "propose"
				} else {
					defaultWrite = "direct"
				}
			}
			_, existed := cfg.Vaults[name]
			cfg.Vaults[name] = config.VaultConfig{
				Path:            abs,
				Kind:            kind,
				DefaultWrite:    defaultWrite,
				MatchPaths:      matchPaths,
				MatchGitRemotes: matchRemotes,
				AlwaysInclude:   alwaysInclude,
				MaxNoteBytes:    8192,
			}
			if err := config.Save(cfgPath, cfg); err != nil {
				return err
			}
			verb := "added"
			if existed {
				verb = "updated"
			}
			fmt.Printf("%s vault %q -> %s (kind=%s, write=%s)\n", verb, name, abs, kind, defaultWrite)
			return nil
		},
	}
	addCmd.Flags().StringVar(&kind, "kind", "personal", "personal | org")
	addCmd.Flags().StringVar(&defaultWrite, "write", "", "direct | propose | readonly")
	addCmd.Flags().StringSliceVar(&matchPaths, "match-path", nil, "workspace path glob(s) that activate this vault")
	addCmd.Flags().StringSliceVar(&matchRemotes, "match-remote", nil, "git remote glob(s) that activate this vault")
	addCmd.Flags().StringSliceVar(&alwaysInclude, "always-include", nil, "path globs inside personal vault always included in org scopes")

	listCmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List configured vaults",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return err
			}
			if len(cfg.Vaults) == 0 {
				fmt.Println("no vaults configured; run: memtwig vault add <name> <path>")
				return nil
			}
			names := make([]string, 0, len(cfg.Vaults))
			for k := range cfg.Vaults {
				names = append(names, k)
			}
			sort.Strings(names)
			for _, n := range names {
				v := cfg.Vaults[n]
				var extras []string
				if len(v.MatchPaths) > 0 {
					extras = append(extras, "paths="+strings.Join(v.MatchPaths, ","))
				}
				if len(v.MatchGitRemotes) > 0 {
					extras = append(extras, "remotes="+strings.Join(v.MatchGitRemotes, ","))
				}
				if len(v.AlwaysInclude) > 0 {
					extras = append(extras, "always="+strings.Join(v.AlwaysInclude, ","))
				}
				if len(extras) > 0 {
					fmt.Printf("%-14s kind=%-8s write=%-8s path=%s  [%s]\n", n, v.Kind, v.DefaultWrite, v.Path, strings.Join(extras, " "))
				} else {
					fmt.Printf("%-14s kind=%-8s write=%-8s path=%s\n", n, v.Kind, v.DefaultWrite, v.Path)
				}
			}
			return nil
		},
	}

	rmCmd := &cobra.Command{
		Use:   "remove <name>",
		Short: "Remove a vault from config (files on disk are untouched)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return err
			}
			delete(cfg.Vaults, args[0])
			if err := config.Save(cfgPath, cfg); err != nil {
				return err
			}
			fmt.Printf("removed vault %q from config\n", args[0])
			return nil
		},
	}

	vc.AddCommand(addCmd, listCmd, rmCmd)
	return vc
}

func cmdStatus() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show active vaults resolved for current working directory",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return err
			}
			active := scope.Resolve(cfg, cwdFlag, vaultFlag)
			if len(active) == 0 {
				fmt.Println("no active vaults in current scope")
				return nil
			}
			for _, av := range active {
				access := "full"
				if !av.FullAccess {
					access = "globs:" + strings.Join(av.PathGlobs, ",")
				}
				props, _ := proposal.List(config.ExpandHome(av.Config.Path), false)
				fmt.Printf("%-14s reason=%-20s access=%-20s write=%-8s proposals=%d\n",
					av.Name, av.MatchReason, access, av.Config.DefaultWrite, len(props))
			}
			return nil
		},
	}
}

func cmdIndex() *cobra.Command {
	var full bool
	cmd := &cobra.Command{
		Use:   "index",
		Short: "Index all configured vaults into local SQLite FTS5 + vector store",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return err
			}
			st, err := index.Open(dbPath)
			if err != nil {
				return err
			}
			defer st.Close()
			stats, err := st.RebuildOrUpdate(context.Background(), cfg, full)
			if err != nil {
				return err
			}
			fmt.Printf("vaults=%d indexed=%d skipped=%d removed=%d chunks=%d embeds=%d db=%s\n",
				stats.Vaults, stats.Indexed, stats.Skipped, stats.Removed, stats.Chunks, stats.Embeds, st.Path)
			return nil
		},
	}
	cmd.Flags().BoolVar(&full, "full", false, "force full reindex")
	return cmd
}

func cmdWatch() *cobra.Command {
	var interval time.Duration
	cmd := &cobra.Command{
		Use:   "watch",
		Short: "Continuously watch configured vaults and incrementally refresh the SQLite index",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return err
			}
			st, err := index.Open(dbPath)
			if err != nil {
				return err
			}
			defer st.Close()
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			fmt.Printf("watching %d vault(s) every %s (Ctrl+C to stop)\n", len(cfg.Vaults), interval)
			return st.Watch(ctx, cfg, interval, func(s index.Stats) {
				fmt.Printf("[%s] refreshed: indexed=%d removed=%d chunks=%d\n",
					time.Now().Format("15:04:05"), s.Indexed, s.Removed, s.Chunks)
			})
		},
	}
	cmd.Flags().DurationVar(&interval, "interval", 3*time.Second, "poll interval")
	return cmd
}

func cmdSearch() *cobra.Command {
	var topK int
	var asJSON bool
	var noVectors bool
	var noRefresh bool
	var maxChars int
	cmd := &cobra.Command{
		Use:     "search <query>",
		Aliases: []string{"s"},
		Short:   "Search active vaults with hybrid BM25 + vector RRF (auto-refreshes changed files)",
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return err
			}
			st, err := index.Open(dbPath)
			if err != nil {
				return err
			}
			defer st.Close()

			if !noRefresh {
				_, _ = st.EnsureFresh(context.Background(), cfg)
			}
			active := scope.Resolve(cfg, cwdFlag, vaultFlag)
			q := strings.Join(args, " ")
			results, warn, err := search.Query(context.Background(), st, cfg, active, q, search.Options{
				TopK:      topK,
				NoVectors: noVectors,
				MaxChars:  maxChars,
			})
			if err != nil {
				return err
			}
			if warn != "" {
				fmt.Fprintln(os.Stderr, "warning:", warn)
			}
			if asJSON {
				enc := json.NewEncoder(os.Stdout)
				enc.SetIndent("", "  ")
				return enc.Encode(results)
			}
			if len(results) == 0 {
				var names []string
				for _, av := range active {
					names = append(names, av.Name)
				}
				if len(names) > 0 {
					fmt.Printf("no matches (active vaults: %s)\n", strings.Join(names, ", "))
				} else {
					fmt.Println("no matches (no active vaults in scope)")
				}
				return nil
			}
			for i, r := range results {
				fmt.Printf("%d. [%s] %s (%s) [score=%.4f]\n   %s\n", i+1, r.Vault, r.Path, r.Title, r.Score, r.Snippet)
			}
			return nil
		},
	}
	cmd.Flags().IntVarP(&topK, "n", "n", 5, "max results")
	cmd.Flags().BoolVar(&asJSON, "json", false, "JSON output")
	cmd.Flags().BoolVar(&noVectors, "no-vectors", false, "BM25 only")
	cmd.Flags().BoolVar(&noRefresh, "no-refresh", false, "skip automatic incremental reindex before searching")
	cmd.Flags().IntVar(&maxChars, "max-chars", 400, "max snippet length")
	return cmd
}

func cmdCheck() *cobra.Command {
	var asJSON bool
	var allVaults bool
	cmd := &cobra.Command{
		Use:   "check",
		Short: "Run deterministic linter and secret scanner on active (or --all) vaults",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return err
			}
			var targets []scope.ActiveVault
			if allVaults {
				names := make([]string, 0, len(cfg.Vaults))
				for k := range cfg.Vaults {
					names = append(names, k)
				}
				sort.Strings(names)
				for _, n := range names {
					targets = append(targets, scope.ActiveVault{Name: n, Config: cfg.Vaults[n], FullAccess: true})
				}
			} else {
				targets = scope.Resolve(cfg, cwdFlag, vaultFlag)
			}
			var reports []lint.Report
			totalErrors := 0
			scanFiles := cfg.EffectiveScanEnvFiles()
			for _, av := range targets {
				rep, err := lint.CheckVaultWithOptions(av.Name, config.ExpandHome(av.Config.Path), lint.CheckOptions{
					MaxNoteBytes:   av.Config.MaxNoteBytes,
					ScanEnvFiles:   scanFiles,
					OversizeExempt: av.Config.OversizeExempt,
				})
				if err != nil {
					return err
				}
				reports = append(reports, rep)
				totalErrors += rep.Errors
			}
			if asJSON {
				enc := json.NewEncoder(os.Stdout)
				enc.SetIndent("", "  ")
				_ = enc.Encode(reports)
			} else {
				for _, rep := range reports {
					fmt.Printf("[%s] checked=%d errors=%d warnings=%d\n", rep.VaultName, rep.Checked, rep.Errors, rep.Warnings)
					for _, iss := range rep.Issues {
						fmt.Printf("  %-7s %s (%s): %s\n", iss.Severity, iss.Path, iss.Code, iss.Message)
					}
				}
			}
			if totalErrors > 0 {
				return fmt.Errorf("%d blocking lint error(s)", totalErrors)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "JSON output")
	cmd.Flags().BoolVar(&allVaults, "all", false, "check all configured vaults regardless of current directory")
	return cmd
}

func cmdUpgrade() *cobra.Command {
	var asJSON, check, allVaults, printNotes bool
	cmd := &cobra.Command{
		Use:   "upgrade",
		Short: "List what to do after this version and check it against the live vaults",
		Long: `Print the actions that follow this memtwig version and mark each one as still
needed or already done, reading the live vault state: open and expirable
proposals, notes over max_note_bytes, and a stale local search index.
The text comes from docs/upgrade.md compiled into the binary.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if printNotes {
				fmt.Print(upgrade.Docs)
				return nil
			}
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return err
			}
			var targets []scope.ActiveVault
			if allVaults {
				names := make([]string, 0, len(cfg.Vaults))
				for k := range cfg.Vaults {
					names = append(names, k)
				}
				sort.Strings(names)
				for _, n := range names {
					targets = append(targets, scope.ActiveVault{Name: n, Config: cfg.Vaults[n], FullAccess: true})
				}
			} else {
				targets = scope.Resolve(cfg, cwdFlag, vaultFlag)
			}
			rep, err := upgrade.Check(cfg, targets, upgrade.DefaultDBPath(dbPath), version, time.Now())
			if err != nil {
				return err
			}
			if asJSON {
				enc := json.NewEncoder(os.Stdout)
				enc.SetIndent("", "  ")
				if err := enc.Encode(rep); err != nil {
					return err
				}
			} else {
				fmt.Print(upgrade.FormatText(rep))
			}
			if check && rep.Pending > 0 {
				return fmt.Errorf("%d upgrade action(s) pending", rep.Pending)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "JSON output")
	cmd.Flags().BoolVar(&check, "check", false, "exit 1 while an action is still pending")
	cmd.Flags().BoolVar(&allVaults, "all", false, "check all configured vaults regardless of current directory")
	cmd.Flags().BoolVar(&printNotes, "print-notes", false, "print the compiled upgrade notes")
	_ = cmd.Flags().MarkHidden("print-notes")
	return cmd
}

func cmdProposal() *cobra.Command {
	pc := &cobra.Command{
		Use:     "proposal",
		Aliases: []string{"p", "proposals"},
		Short:   "Manage agent proposals (list, add, show, ok, no, decide, expire)",
	}

	resolveOneVault := func(cfg *config.Config) (string, string, error) {
		active := scope.Resolve(cfg, cwdFlag, vaultFlag)
		if len(active) == 0 {
			return "", "", fmt.Errorf("no active vault in scope (use --vault <name>)")
		}
		if vaultFlag != "" {
			for _, av := range active {
				if av.Name == vaultFlag {
					return av.Name, config.ExpandHome(av.Config.Path), nil
				}
			}
			return "", "", fmt.Errorf("vault %q not found", vaultFlag)
		}
		return active[0].Name, config.ExpandHome(active[0].Config.Path), nil
	}

	var allFlag, listJSON bool
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List proposals",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return err
			}
			if listJSON {
				// Every active vault in scope, always an array (empty when nothing is open).
				type item struct {
					Vault string `json:"vault"`
					proposal.Proposal
					Stale bool   `json:"stale"`
					Diff  string `json:"diff"`
				}
				out := []item{}
				for _, av := range scope.Resolve(cfg, cwdFlag, vaultFlag) {
					root := config.ExpandHome(av.Config.Path)
					props, err := proposal.List(root, allFlag)
					if err != nil {
						return err
					}
					for _, p := range props {
						it := item{Vault: av.Name, Proposal: p}
						if p.Status == proposal.StatusOpen {
							it.Stale = proposal.IsStale(root, p)
							it.Diff = proposal.FormatDiff(root, p)
						}
						out = append(out, it)
					}
				}
				enc := json.NewEncoder(os.Stdout)
				enc.SetIndent("", "  ")
				return enc.Encode(out)
			}
			vName, vRoot, err := resolveOneVault(cfg)
			if err != nil {
				return err
			}
			props, err := proposal.List(vRoot, allFlag)
			if err != nil {
				return err
			}
			if len(props) == 0 {
				fmt.Printf("[%s] no proposals\n", vName)
				return nil
			}
			for _, p := range props {
				fmt.Printf("%s  %-8s %-6s %s  (%s)\n", p.ID, p.Status, p.Kind, p.Path, p.Reason)
			}
			return nil
		},
	}
	listCmd.Flags().BoolVar(&allFlag, "all", false, "include closed proposals")
	listCmd.Flags().BoolVar(&listJSON, "json", false, "JSON array of proposals in every active vault, with diff and stale flag")

	var decideReason string
	decideCmd := &cobra.Command{
		Use:   "decide <id> <approve|reject>",
		Short: "Approve or reject a proposal with a recorded reason (used by agents and the nightly curator)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return err
			}
			vName, vRoot, err := resolveOneVault(cfg)
			if err != nil {
				return err
			}
			p, err := proposal.Decide(vRoot, args[0], args[1], decideReason)
			if err != nil {
				return err
			}
			if p.Kind == "delete" && p.Status == proposal.StatusApproved {
				if st, err := index.Open(dbPath); err == nil {
					_ = st.DeleteDocument(vName, p.Path)
					_, _ = st.EnsureFresh(context.Background(), cfg)
					_ = st.Close()
				}
			}
			fmt.Printf("[%s] proposal %s %s on %s\n", vName, p.ID, p.Status, p.Path)
			return nil
		},
	}
	decideCmd.Flags().StringVar(&decideReason, "reason", "", "one-line reason (required for reject)")

	var expireDays int
	expireCmd := &cobra.Command{
		Use:   "expire",
		Short: "Close open proposals older than proposal_max_age_days (or --days) as expired",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return err
			}
			for _, av := range scope.Resolve(cfg, cwdFlag, vaultFlag) {
				if !av.FullAccess {
					continue
				}
				days := av.Config.ProposalExpiryDays()
				if cmd.Flags().Changed("days") {
					days = expireDays
				}
				expired, err := proposal.Expire(config.ExpandHome(av.Config.Path), days, time.Now())
				if err != nil {
					return err
				}
				fmt.Printf("[%s] expired %d proposal(s)\n", av.Name, len(expired))
				for _, p := range expired {
					fmt.Printf("  %s  %s  %s (created %s)\n", p.ID, p.Kind, p.Path, p.CreatedAt)
				}
			}
			return nil
		},
	}
	expireCmd.Flags().IntVar(&expireDays, "days", 0, "override proposal_max_age_days (0 disables)")

	okCmd := &cobra.Command{
		Use:   "ok <id>",
		Short: "Approve and apply a proposal",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return err
			}
			vName, vRoot, err := resolveOneVault(cfg)
			if err != nil {
				return err
			}
			p, err := proposal.Approve(vRoot, args[0])
			if err != nil {
				return err
			}
			if p.Kind == "delete" {
				if st, err := index.Open(dbPath); err == nil {
					_ = st.DeleteDocument(vName, p.Path)
					_, _ = st.EnsureFresh(context.Background(), cfg)
					_ = st.Close()
				}
			}
			fmt.Printf("approved %s -> %s\n", p.ID, p.Path)
			return nil
		},
	}

	noCmd := &cobra.Command{
		Use:   "no <id> [reason]",
		Short: "Reject a proposal (archived so it will not reopen)",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return err
			}
			_, vRoot, err := resolveOneVault(cfg)
			if err != nil {
				return err
			}
			reason := strings.Join(args[1:], " ")
			p, err := proposal.Reject(vRoot, args[0], reason)
			if err != nil {
				return err
			}
			fmt.Printf("rejected %s (%s)\n", p.ID, p.Outcome)
			return nil
		},
	}

	showCmd := &cobra.Command{
		Use:   "show <id>",
		Short: "Inspect full details and proposed content of a proposal",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return err
			}
			vName, vRoot, err := resolveOneVault(cfg)
			if err != nil {
				return err
			}
			p, ok, err := proposal.Get(vRoot, args[0])
			if err != nil {
				return err
			}
			if !ok {
				return fmt.Errorf("proposal %s not found in vault %s", args[0], vName)
			}
			fmt.Printf("ID:      %s\nVault:   %s\nStatus:  %s\nKind:    %s\nPath:    %s\nAuthor:  %s\nCreated: %s\nReason:  %s\n\n%s",
				p.ID, vName, p.Status, p.Kind, p.Path, p.Author, p.CreatedAt, p.Reason, proposal.FormatDiff(vRoot, p))
			return nil
		},
	}

	var addKind, addContent, addContentFile, addReason, addAuthor string
	addCmd := &cobra.Command{
		Use:   "add <rel-path>",
		Short: "Queue a deterministic review proposal (append, replace, or create)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return err
			}
			vName, vRoot, err := resolveOneVault(cfg)
			if err != nil {
				return err
			}
			content := addContent
			if addContentFile != "" {
				raw, err := os.ReadFile(config.ExpandHome(addContentFile))
				if err != nil {
					return err
				}
				content = string(raw)
			} else if content == "" {
				if fi, err := os.Stdin.Stat(); err == nil && (fi.Mode()&os.ModeCharDevice) == 0 {
					raw, err := io.ReadAll(os.Stdin)
					if err != nil {
						return err
					}
					content = string(raw)
				}
			}
			if addKind != "delete" && strings.TrimSpace(content) == "" {
				return fmt.Errorf("--content, --content-file, or stdin content is required")
			}
			relPath := filepath.ToSlash(strings.TrimPrefix(args[0], "/"))
			if addKind == "delete" {
				if err := vault.ValidateDeletableNotePath(relPath); err != nil {
					return err
				}
			}
			p, created, err := proposal.Add(vRoot, proposal.Proposal{
				Kind:    addKind,
				Path:    relPath,
				Content: content,
				Reason:  addReason,
				Author:  addAuthor,
			})
			if err != nil {
				return err
			}
			state := "existing"
			if created {
				state = "created"
			}
			fmt.Printf("%s proposal %s [%s] %s (%s)\n", state, p.ID, vName, p.Path, p.Kind)
			return nil
		},
	}
	addCmd.Flags().StringVar(&addKind, "kind", "append", "proposal kind: append | update | create | delete")
	addCmd.Flags().StringVar(&addContent, "content", "", "proposed Markdown content")
	addCmd.Flags().StringVar(&addContentFile, "content-file", "", "read proposed Markdown content from file")
	addCmd.Flags().StringVar(&addReason, "reason", "", "why this change is proposed")
	addCmd.Flags().StringVar(&addAuthor, "author", "cli", "author label recorded on the proposal")

	pc.AddCommand(listCmd, addCmd, showCmd, okCmd, noCmd, decideCmd, expireCmd)
	return pc
}

func cmdMCP() *cobra.Command {
	return &cobra.Command{
		Use:   "mcp",
		Short: "Start MCP server on stdio",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return err
			}
			st, err := index.Open(dbPath)
			if err != nil {
				return err
			}
			defer st.Close()
			srv := &mcp.Server{
				Cfg:           cfg,
				Store:         st,
				Cwd:           cwdFlag,
				ExplicitVault: vaultFlag,
				Version:       version,
			}
			return srv.ServeStdio(context.Background(), os.Stdin, os.Stdout)
		},
	}
}

func cmdHook() *cobra.Command {
	var event string
	cmd := &cobra.Command{
		Use:   "hook <claude|codex|antigravity|pi>",
		Short: "Run per-turn prefetch, correction-nudge, or session-start memory hook",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return err
			}
			if event == "session-start" {
				return hook.RunSessionStart(args[0], cfg, os.Stdout)
			}
			st, err := index.Open(dbPath)
			if err != nil {
				return err
			}
			defer st.Close()
			return hook.Run(context.Background(), args[0], cfg, st, os.Stdin, os.Stdout)
		},
	}
	cmd.Flags().StringVar(&event, "event", "prompt", "hook event: prompt | session-start")
	return cmd
}

func resolvePrimaryVault(cfg *config.Config) (scope.ActiveVault, error) {
	active := scope.Resolve(cfg, cwdFlag, vaultFlag)
	if len(active) == 0 {
		return scope.ActiveVault{}, fmt.Errorf("no active vault in scope (use --vault <name>)")
	}
	if vaultFlag != "" {
		for _, av := range active {
			if av.Name == vaultFlag {
				return av, nil
			}
		}
		return scope.ActiveVault{}, fmt.Errorf("vault %q not found", vaultFlag)
	}
	for _, av := range active {
		if av.FullAccess {
			return av, nil
		}
	}
	return active[0], nil
}

func cmdDecide() *cobra.Command {
	var project, targetNote string
	cmd := &cobra.Command{
		Use:   "decide <summary>",
		Short: "Log a dated decision in decisions/YYYY-MM.md and link/propose it on a note",
		Long:  "Log a dated decision at the top of decisions/YYYY-MM.md. When --note is set, personal direct vaults append directly; org vaults (default_write=propose) or owner-locked notes queue a review proposal.",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return err
			}
			av, err := resolvePrimaryVault(cfg)
			if err != nil {
				return err
			}
			if av.Config.DefaultWrite == "readonly" {
				return fmt.Errorf("vault %q is readonly", av.Name)
			}
			if project == "" {
				project = av.Name
			}
			msg, err := curator.Decide(
				config.ExpandHome(av.Config.Path),
				project,
				strings.Join(args, " "),
				targetNote,
				av.Config.DefaultWrite == "direct",
			)
			if err != nil {
				return err
			}
			fmt.Println(msg)
			return nil
		},
	}
	cmd.Flags().StringVar(&project, "project", "", "project label (defaults to vault name)")
	cmd.Flags().StringVar(&targetNote, "note", "", "relative path to project note to update/propose")
	return cmd
}

func cmdInvalidate() *cobra.Command {
	var matchStr, reason string
	cmd := &cobra.Command{
		Use:   "invalidate <rel-path>",
		Short: "Move outdated lines from a live note into its append-only archive",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if matchStr == "" {
				return fmt.Errorf("--match is required")
			}
			if reason == "" {
				reason = "superseded"
			}
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return err
			}
			av, err := resolvePrimaryVault(cfg)
			if err != nil {
				return err
			}
			if av.Config.DefaultWrite == "readonly" {
				return fmt.Errorf("vault %q is readonly", av.Name)
			}
			n, arch, err := curator.Invalidate(config.ExpandHome(av.Config.Path), args[0], matchStr, reason)
			if err != nil {
				return err
			}
			fmt.Printf("moved %d line(s) from %s to %s\n", n, args[0], arch)
			return nil
		},
	}
	cmd.Flags().StringVar(&matchStr, "match", "", "substring matching lines to archive")
	cmd.Flags().StringVar(&reason, "reason", "superseded", "reason for invalidation")
	return cmd
}

func cmdDelete() *cobra.Command {
	var force bool
	var asProposal bool
	var reason string
	cmd := &cobra.Command{
		Use:     "delete <rel-path>",
		Aliases: []string{"rm", "del"},
		Short:   "Delete a Markdown note from a vault and remove it from the search index",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			relPath := filepath.ToSlash(strings.TrimPrefix(args[0], "/"))
			if err := vault.ValidateDeletableNotePath(relPath); err != nil {
				return err
			}
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return err
			}
			av, err := resolvePrimaryVault(cfg)
			if err != nil {
				return err
			}
			if !av.AllowsPath(relPath) {
				return fmt.Errorf("access denied to %s:%s in current scope", av.Name, relPath)
			}
			if av.Config.DefaultWrite == "readonly" {
				return fmt.Errorf("vault %q is readonly", av.Name)
			}
			root := config.ExpandHome(av.Config.Path)
			target, err := vault.SafeJoin(root, relPath)
			if err != nil {
				return err
			}
			info, err := os.Stat(target)
			if err != nil {
				if os.IsNotExist(err) {
					return fmt.Errorf("note %s:%s not found", av.Name, relPath)
				}
				return err
			}
			if info.IsDir() {
				return fmt.Errorf("cannot delete directory: %s:%s", av.Name, relPath)
			}

			existing, _ := vault.ParseNote(av.Name, root, relPath)
			needsProposal := av.Config.DefaultWrite != "direct" || existing.Owner != ""
			if asProposal {
				p, created, err := proposal.Add(root, proposal.Proposal{
					Kind:   "delete",
					Path:   relPath,
					Reason: reason,
					Author: "cli",
				})
				if err != nil {
					return err
				}
				state := "existing"
				if created {
					state = "queued"
				}
				fmt.Printf("%s delete proposal %s on %s:%s\n", state, p.ID, av.Name, relPath)
				return nil
			}
			if needsProposal && !force {
				if existing.Owner != "" {
					return fmt.Errorf("note %s:%s is owner-locked (owner: %s): use --propose or --force", av.Name, relPath, existing.Owner)
				}
				return fmt.Errorf("vault %q has default_write=%q: use --propose or --force", av.Name, av.Config.DefaultWrite)
			}

			if err := os.Remove(target); err != nil {
				return err
			}
			if st, err := index.Open(dbPath); err == nil {
				_ = st.DeleteDocument(av.Name, relPath)
				_, _ = st.EnsureFresh(context.Background(), cfg)
				_ = st.Close()
			}
			fmt.Printf("deleted %s:%s\n", av.Name, relPath)
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "override owner-lock or propose-mode guard (not readonly or protected paths)")
	cmd.Flags().BoolVar(&asProposal, "propose", false, "queue a delete proposal for review instead of deleting directly")
	cmd.Flags().StringVar(&reason, "reason", "", "reason recorded when --propose is set")
	return cmd
}

func cmdSplit() *cobra.Command {
	var dryRun, asJSON, allOversize bool
	var maxBytes int
	cmd := &cobra.Command{
		Use:   "split [note.md] [--all-oversize]",
		Short: "Bring live notes under max_note_bytes: archive superseded lines, then split by H2 behind a hub (no text lost)",
		Long: `split keeps every live note under max_note_bytes without losing text.
Step 1 moves superseded lines (~~strikethrough~~, SUPERATO/SUPERSEDED, "superato da",
"superseded by", [superato]) verbatim into <dir>/archive/<file>.md (or the archivio/
folder the vault already uses), append-only.
Step 2, if the note is still too big, splits it by H2 section (then H3, then paragraph
blocks) into sub-notes <dir>/<name>/<section>.md and turns the note into a short hub
at the same path that links them all. Relative links in moved text are rewritten;
a memtwig-managed index.md is regenerated, a hand-kept one still resolves via the hub.
Exempt: decisions/, archive/, archivio/, index.md, README.md and oversize_exempt globs.
Owner-locked notes (owner:/proprietario:), and every note on propose vaults, get a
"split" proposal instead, decided by the curator (memory_proposal_decide).`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if (len(args) == 1) == allOversize {
				return fmt.Errorf("give one note path or --all-oversize")
			}
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return err
			}
			var reports []map[string]any
			for _, av := range scope.Resolve(cfg, cwdFlag, vaultFlag) {
				if !av.FullAccess || av.Config.DefaultWrite == "readonly" {
					continue
				}
				root := config.ExpandHome(av.Config.Path)
				limit := av.Config.MaxNoteBytes
				if maxBytes > 0 {
					limit = maxBytes
				}
				opts := split.AllOptions{
					Options:     split.Options{MaxBytes: limit, DryRun: dryRun},
					Exempt:      av.Config.OversizeExempt,
					DirectWrite: av.Config.DefaultWrite == "direct",
					Author:      "memtwig split",
				}
				if allOversize {
					rep, err := split.All(root, opts)
					if err != nil {
						return err
					}
					if asJSON {
						reports = append(reports, map[string]any{"vault": av.Name, "report": rep})
						continue
					}
					verb := "split"
					if dryRun {
						verb = "would split"
					}
					fmt.Printf("[%s] %s %d note(s), proposed %d, skipped %d, still oversize %d\n",
						av.Name, verb, len(rep.Split), len(rep.Proposed), len(rep.Skipped), len(rep.StillOversize))
					for _, r := range rep.Split {
						fmt.Printf("  %s: %d -> %d bytes, archived %d line(s), %d sub-note(s)\n", r.Path, r.BytesBefore, r.BytesAfter, r.ArchivedLines, len(r.SubNotes))
					}
					for _, r := range rep.Proposed {
						fmt.Printf("  %s: proposal %s (owner-locked or propose vault)\n", r.Path, r.ProposalID)
					}
					for _, r := range rep.Skipped {
						fmt.Printf("  %s: skipped: %s\n", r.Path, r.Skipped)
					}
					for _, p := range rep.StillOversize {
						fmt.Printf("  still oversize: %s\n", p)
					}
					continue
				}
				rel := filepath.ToSlash(strings.TrimPrefix(args[0], "/"))
				if abs, err := filepath.Abs(args[0]); err == nil {
					if r, err := filepath.Rel(root, abs); err == nil && !strings.HasPrefix(r, "..") {
						rel = filepath.ToSlash(r)
					}
				}
				if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
					continue
				}
				singleOpts := opts.Options
				if !opts.DirectWrite {
					singleOpts.ProposeOnly = true
					singleOpts.Author = opts.Author
				}
				res, err := split.Note(root, rel, singleOpts)
				if err != nil {
					return err
				}
				if asJSON {
					reports = append(reports, map[string]any{"vault": av.Name, "result": res})
					continue
				}
				fmt.Printf("[%s] %s: %d -> %d bytes, archived %d line(s), %d sub-note(s)\n", av.Name, res.Path, res.BytesBefore, res.BytesAfter, res.ArchivedLines, len(res.SubNotes))
				if res.Skipped != "" {
					fmt.Printf("  skipped: %s\n", res.Skipped)
				}
				if res.ProposalID != "" {
					fmt.Printf("  proposal %s queued (owner-locked note)\n", res.ProposalID)
				}
				for _, sn := range res.SubNotes {
					fmt.Printf("  + %s (%d bytes)\n", sn.Path, sn.Bytes)
				}
				return nil
			}
			if asJSON {
				if reports == nil {
					reports = []map[string]any{}
				}
				enc := json.NewEncoder(os.Stdout)
				enc.SetIndent("", "  ")
				return enc.Encode(reports)
			}
			if !allOversize {
				return fmt.Errorf("note %s not found in a writable active vault", args[0])
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "plan only, write nothing")
	cmd.Flags().BoolVar(&asJSON, "json", false, "JSON output")
	cmd.Flags().BoolVar(&allOversize, "all-oversize", false, "split every non-exempt live note over max_note_bytes")
	cmd.Flags().IntVar(&maxBytes, "max-bytes", 0, "override max_note_bytes")
	return cmd
}

// effectiveEpisodeScope resolves a --scope flag against hook.episodic_scope.
func effectiveEpisodeScope(cfg *config.Config, flagScope string) string {
	if strings.TrimSpace(flagScope) != "" {
		return flagScope
	}
	if cfg != nil {
		return cfg.Hook.EffectiveEpisodicScope()
	}
	return episodic.DefaultScope
}

// episodePathAllowedCLI reports whether av may touch episodic logs of
// scopeName (full access, or PathGlobs covering .episodes/<scope>.jsonl).
func episodePathAllowedCLI(av scope.ActiveVault, scopeName string) bool {
	rel, err := episodic.RelPath(scopeName)
	if err != nil {
		return false
	}
	return av.FullAccess || av.AllowsPath(rel)
}

// resolveEpisodeVaultCLI picks the vault for a CLI episode operation on
// scopeName. Only vaults allowed to touch .episodes/<scope>.jsonl
// participate: an explicit --vault without that access is refused, and
// automatic resolution never selects such a vault (so an org session never
// writes episodes into a personal vault exposed only via always_include).
func resolveEpisodeVaultCLI(cfg *config.Config, scopeName string, write bool) (scope.ActiveVault, error) {
	norm, err := episodic.NormalizeScope(scopeName)
	if err != nil {
		return scope.ActiveVault{}, err
	}
	active := scope.Resolve(cfg, cwdFlag, "")
	if vaultFlag != "" {
		foundNamed := false
		for _, av := range active {
			if av.Name == vaultFlag {
				foundNamed = true
				break
			}
		}
		if !foundNamed {
			// --vault may still activate a vault outside the cwd scope
			// (mirrors resolvePrimaryVault); a personal vault reachable only
			// through always_include keeps that restriction instead of the
			// explicit-vault FullAccess upgrade.
			for _, av := range scope.Resolve(cfg, cwdFlag, vaultFlag) {
				if av.Name != vaultFlag {
					continue
				}
				if av.Config.Kind == "personal" && len(av.Config.AlwaysInclude) > 0 {
					av.FullAccess = false
					av.PathGlobs = av.Config.AlwaysInclude
				}
				active = append(active, av)
			}
		}
	}
	if len(active) == 0 {
		return scope.ActiveVault{}, fmt.Errorf("no active vault in scope (use --vault <name>)")
	}
	var candidates []scope.ActiveVault
	for _, av := range active {
		if episodePathAllowedCLI(av, norm) {
			candidates = append(candidates, av)
		}
	}
	var pick scope.ActiveVault
	if vaultFlag != "" {
		foundActive := false
		for _, av := range candidates {
			if av.Name == vaultFlag {
				pick, foundActive = av, true
				break
			}
		}
		if foundActive {
			if write && pick.Config.DefaultWrite != "direct" {
				return pick, fmt.Errorf("vault %q has default_write=%q: episode writes require a direct vault", pick.Name, pick.Config.DefaultWrite)
			}
			return pick, nil
		}
		for _, av := range active {
			if av.Name == vaultFlag {
				return av, fmt.Errorf("vault %q is not allowed to access .episodes/ in current scope", vaultFlag)
			}
		}
		return scope.ActiveVault{}, fmt.Errorf("vault %q not found", vaultFlag)
	}
	if len(candidates) == 0 {
		return scope.ActiveVault{}, fmt.Errorf("no active vault in scope is allowed to access .episodes/")
	}
	pick = candidates[0]
	if write {
		best := -1
		for _, av := range candidates {
			score := 0
			if av.Config.DefaultWrite == "direct" {
				score += 2
			}
			if av.FullAccess {
				score++
			}
			if score > best {
				best, pick = score, av
			}
		}
	} else {
		for _, av := range candidates {
			if av.FullAccess {
				pick = av
				break
			}
		}
	}
	if write && pick.Config.DefaultWrite != "direct" {
		return pick, fmt.Errorf("vault %q has default_write=%q: episode writes require a direct vault", pick.Name, pick.Config.DefaultWrite)
	}
	return pick, nil
}

// episodeWriteVault resolves the episode vault for scopeName and requires
// direct writes: episodic logs are appended directly, so propose/readonly
// vaults refuse.
func episodeWriteVault(cfg *config.Config, scopeName string) (scope.ActiveVault, error) {
	return resolveEpisodeVaultCLI(cfg, scopeName, true)
}

// episodeReadVault resolves the episode vault for scopeName (reads).
func episodeReadVault(cfg *config.Config, scopeName string) (scope.ActiveVault, error) {
	return resolveEpisodeVaultCLI(cfg, scopeName, false)
}

// scanEpisodeSecrets runs the shared write-time secret scanner for CLI
// episode writes (patterns + configured env literals).
func scanEpisodeSecrets(cfg *config.Config, content string) error {
	if cfg == nil {
		return nil
	}
	findings := lint.ScanSecrets(content, config.ExtractSecretLiterals(cfg.EffectiveScanEnvFiles()))
	if len(findings) > 0 {
		return fmt.Errorf("%s", lint.SecretRejectionMessage(findings))
	}
	return nil
}

// syncEpisodesBestEffort refreshes the SQLite episode index after a write.
// The JSONL log is canonical, so a sync failure only delays search freshness.
func syncEpisodesBestEffort(cfg *config.Config, av scope.ActiveVault) {
	st, err := index.Open(dbPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "warning: episode index sync failed:", err)
		return
	}
	defer st.Close()
	if err := st.SyncVaultEpisodes(context.Background(), av.Name, config.ExpandHome(av.Config.Path), cfg); err != nil {
		fmt.Fprintln(os.Stderr, "warning: episode index sync failed:", err)
	}
}

func parseEpisodeRange(args []string) (int, int, error) {
	start, err1 := strconv.Atoi(strings.TrimSpace(args[0]))
	end, err2 := strconv.Atoi(strings.TrimSpace(args[1]))
	if err1 != nil || err2 != nil {
		return 0, 0, fmt.Errorf("invalid episode range %q %q: want integers", args[0], args[1])
	}
	return start, end, nil
}

func cmdEpisode() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "episode",
		Aliases: []string{"episodes"},
		Short:   "Episodic memory: add, timeline, zoom, compress, forget, scopes",
	}

	// add
	{
		var scopeFlag, dateFlag string
		var asJSON bool
		addCmd := &cobra.Command{
			Use:   "add <text...>",
			Short: "Append one episode (max 280 bytes) to the active vault",
			Args:  cobra.MinimumNArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				cfg, err := config.Load(cfgPath)
				if err != nil {
					return err
				}
				av, err := episodeWriteVault(cfg, effectiveEpisodeScope(cfg, scopeFlag))
				if err != nil {
					return err
				}
				effScope := effectiveEpisodeScope(cfg, scopeFlag)
				text := strings.Join(args, " ")
				if err := scanEpisodeSecrets(cfg, text); err != nil {
					return err
				}
				res, err := episodic.Add(config.ExpandHome(av.Config.Path), effScope, dateFlag, text)
				if err != nil {
					return err
				}
				syncEpisodesBestEffort(cfg, av)
				if asJSON {
					out := struct {
						Vault string `json:"vault"`
						Scope string `json:"scope"`
						episodic.AddResult
					}{Vault: av.Name, Scope: effScope, AddResult: res}
					enc := json.NewEncoder(os.Stdout)
					enc.SetIndent("", "  ")
					return enc.Encode(out)
				}
				fmt.Printf("[%s] episode #%d (%s): %s\n", av.Name, res.Episode.Idx, res.Episode.Date, res.Episode.Text)
				if res.Pending != nil {
					fmt.Printf("pending compression: [%d,%d) mode=%s ready=%v\n", res.Pending.Start, res.Pending.End, res.Pending.Mode, res.Pending.Ready)
				}
				return nil
			},
		}
		addCmd.Flags().StringVar(&scopeFlag, "scope", "", "episode scope (default: hook.episodic_scope or \"default\")")
		addCmd.Flags().StringVar(&dateFlag, "date", "", "episode date YYYY-MM-DD (default: today)")
		addCmd.Flags().BoolVar(&asJSON, "json", false, "JSON output")
		cmd.AddCommand(addCmd)
	}

	// timeline
	{
		var scopeFlag string
		var budget int
		var asJSON bool
		timelineCmd := &cobra.Command{
			Use:   "timeline",
			Short: "Show the budget-bounded episodic timeline",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				cfg, err := config.Load(cfgPath)
				if err != nil {
					return err
				}
				effScope := effectiveEpisodeScope(cfg, scopeFlag)
				av, err := episodeReadVault(cfg, effScope)
				if err != nil {
					return err
				}
				bud := budget
				if bud <= 0 {
					bud = cfg.Hook.EffectiveEpisodicBudget()
				}
				res, err := episodic.Timeline(config.ExpandHome(av.Config.Path), effScope, bud)
				if err != nil {
					return err
				}
				if asJSON {
					out := struct {
						Vault string `json:"vault"`
						episodic.TimelineResult
					}{Vault: av.Name, TimelineResult: res}
					enc := json.NewEncoder(os.Stdout)
					enc.SetIndent("", "  ")
					return enc.Encode(out)
				}
				if res.Total == 0 {
					fmt.Printf("no episodes in vault %s (scope %s)\n", av.Name, effScope)
					return nil
				}
				fmt.Println(episodic.RenderTimeline(av.Name, res))
				return nil
			},
		}
		timelineCmd.Flags().StringVar(&scopeFlag, "scope", "", "episode scope (default: hook.episodic_scope or \"default\")")
		timelineCmd.Flags().IntVar(&budget, "budget", 0, "max timeline blocks (default: hook.episodic_budget or 20)")
		timelineCmd.Flags().BoolVar(&asJSON, "json", false, "JSON output")
		cmd.AddCommand(timelineCmd)
	}

	// zoom
	{
		var scopeFlag string
		var asJSON bool
		zoomCmd := &cobra.Command{
			Use:   "zoom <start> <end>",
			Short: "Show a leaf episode or the two children of a dyadic block",
			Args:  cobra.ExactArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				cfg, err := config.Load(cfgPath)
				if err != nil {
					return err
				}
				effScope := effectiveEpisodeScope(cfg, scopeFlag)
				av, err := episodeReadVault(cfg, effScope)
				if err != nil {
					return err
				}
				start, end, err := parseEpisodeRange(args)
				if err != nil {
					return err
				}
				spans, err := episodic.Zoom(config.ExpandHome(av.Config.Path), effScope, start, end)
				if err != nil {
					return err
				}
				if asJSON {
					out := struct {
						Vault string          `json:"vault"`
						Scope string          `json:"scope"`
						Start int             `json:"start"`
						End   int             `json:"end"`
						Spans []episodic.Span `json:"spans"`
					}{Vault: av.Name, Scope: effScope, Start: start, End: end, Spans: spans}
					enc := json.NewEncoder(os.Stdout)
					enc.SetIndent("", "  ")
					return enc.Encode(out)
				}
				for _, s := range spans {
					fmt.Println(episodic.RenderSpan(s))
				}
				return nil
			},
		}
		zoomCmd.Flags().StringVar(&scopeFlag, "scope", "", "episode scope (default: hook.episodic_scope or \"default\")")
		zoomCmd.Flags().BoolVar(&asJSON, "json", false, "JSON output")
		cmd.AddCommand(zoomCmd)
	}

	// compress
	{
		var scopeFlag, summary string
		var auto bool
		var maxNodes int
		var asJSON bool
		compressCmd := &cobra.Command{
			Use:   "compress [<start> <end>]",
			Short: "Write a summary for a dyadic block (--summary inline, or --auto via LLM curator)",
			Args: func(cmd *cobra.Command, args []string) error {
				if len(args) != 0 && len(args) != 2 {
					return fmt.Errorf("compress takes either no range (--auto) or <start> <end>")
				}
				return nil
			},
			RunE: func(cmd *cobra.Command, args []string) error {
				cfg, err := config.Load(cfgPath)
				if err != nil {
					return err
				}
				effScope := effectiveEpisodeScope(cfg, scopeFlag)
				av, err := episodeWriteVault(cfg, effScope)
				if err != nil {
					return err
				}
				root := config.ExpandHome(av.Config.Path)
				if auto {
					if len(args) != 0 {
						return fmt.Errorf("--auto takes no start/end range")
					}
					res, err := curator.CompressEpisodesWithLLM(context.Background(), root, effScope, cfg.LLM, maxNodes)
					if err != nil {
						return err
					}
					syncEpisodesBestEffort(cfg, av)
					if asJSON {
						out := struct {
							Vault string `json:"vault"`
							episodic.CompressPendingResult
						}{Vault: av.Name, CompressPendingResult: res}
						enc := json.NewEncoder(os.Stdout)
						enc.SetIndent("", "  ")
						return enc.Encode(out)
					}
					fmt.Printf("[%s] compressed %d episodic block(s) (scope %s)\n", av.Name, res.Compressed, effScope)
					for _, n := range res.Nodes {
						fmt.Printf("  [%d,%d) %s: %s\n", n.Start, n.End, n.Mode, n.Summary)
					}
					return nil
				}
				if len(args) != 2 {
					return fmt.Errorf("compress requires <start> <end> and --summary (or --auto)")
				}
				if strings.TrimSpace(summary) == "" {
					return fmt.Errorf("--summary is required for inline compression")
				}
				if err := scanEpisodeSecrets(cfg, summary); err != nil {
					return err
				}
				start, end, err := parseEpisodeRange(args)
				if err != nil {
					return err
				}
				res, err := episodic.Compress(root, effScope, start, end, summary)
				if err != nil {
					return err
				}
				syncEpisodesBestEffort(cfg, av)
				if asJSON {
					out := struct {
						Vault string `json:"vault"`
						Scope string `json:"scope"`
						episodic.CompressResult
					}{Vault: av.Name, Scope: effScope, CompressResult: res}
					enc := json.NewEncoder(os.Stdout)
					enc.SetIndent("", "  ")
					return enc.Encode(out)
				}
				fmt.Printf("[%s] compressed [%d,%d): %s\n", av.Name, res.Node.Start, res.Node.End, res.Node.Summary)
				if res.NextPending != nil {
					fmt.Printf("next pending: [%d,%d) mode=%s\n", res.NextPending.Start, res.NextPending.End, res.NextPending.Mode)
				}
				return nil
			},
		}
		compressCmd.Flags().StringVar(&scopeFlag, "scope", "", "episode scope (default: hook.episodic_scope or \"default\")")
		compressCmd.Flags().StringVar(&summary, "summary", "", "one-line summary (inline compression, max 280 bytes)")
		compressCmd.Flags().BoolVar(&auto, "auto", false, "compress ready pending blocks with the configured LLM curator")
		compressCmd.Flags().IntVar(&maxNodes, "max", 8, "with --auto, max blocks to compress")
		compressCmd.Flags().BoolVar(&asJSON, "json", false, "JSON output")
		cmd.AddCommand(compressCmd)
	}

	// forget
	{
		var scopeFlag string
		var asJSON bool
		forgetCmd := &cobra.Command{
			Use:   "forget <start> <end>",
			Short: "Forget an episode/block and invalidate dependent summaries",
			Args:  cobra.ExactArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				cfg, err := config.Load(cfgPath)
				if err != nil {
					return err
				}
				effScope := effectiveEpisodeScope(cfg, scopeFlag)
				av, err := episodeWriteVault(cfg, effScope)
				if err != nil {
					return err
				}
				start, end, err := parseEpisodeRange(args)
				if err != nil {
					return err
				}
				res, err := episodic.Forget(config.ExpandHome(av.Config.Path), effScope, start, end)
				if err != nil {
					return err
				}
				syncEpisodesBestEffort(cfg, av)
				if asJSON {
					out := struct {
						Vault string `json:"vault"`
						episodic.ForgetResult
					}{Vault: av.Name, ForgetResult: res}
					enc := json.NewEncoder(os.Stdout)
					enc.SetIndent("", "  ")
					return enc.Encode(out)
				}
				fmt.Printf("[%s] forgot [%d,%d): invalidated %d summary node(s)\n", av.Name, start, end, len(res.Invalidated))
				for _, n := range res.Invalidated {
					fmt.Printf("  invalidated [%d,%d): %s\n", n.Start, n.End, n.Summary)
				}
				return nil
			},
		}
		forgetCmd.Flags().StringVar(&scopeFlag, "scope", "", "episode scope (default: hook.episodic_scope or \"default\")")
		forgetCmd.Flags().BoolVar(&asJSON, "json", false, "JSON output")
		cmd.AddCommand(forgetCmd)
	}

	// scopes
	{
		var asJSON bool
		scopesCmd := &cobra.Command{
			Use:   "scopes",
			Short: "List episodic scopes in the active vault",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				cfg, err := config.Load(cfgPath)
				if err != nil {
					return err
				}
				av, err := episodeReadVault(cfg, episodic.DefaultScope)
				if err != nil {
					return err
				}
				scopes, err := episodic.ListScopes(config.ExpandHome(av.Config.Path))
				if err != nil {
					return err
				}
				if scopes == nil {
					scopes = []string{}
				}
				if asJSON {
					enc := json.NewEncoder(os.Stdout)
					enc.SetIndent("", "  ")
					return enc.Encode(scopes)
				}
				if len(scopes) == 0 {
					fmt.Printf("no episode scopes in vault %s\n", av.Name)
					return nil
				}
				for _, s := range scopes {
					fmt.Println(s)
				}
				return nil
			},
		}
		scopesCmd.Flags().BoolVar(&asJSON, "json", false, "JSON output")
		cmd.AddCommand(scopesCmd)
	}

	return cmd
}

func cmdCurate() *cobra.Command {
	var staleDays int
	var useLLM bool
	var maxPairs int
	var candidatesOnly bool
	var asJSON bool
	var minCosine float64
	var allPairs bool
	var markJudged bool
	var printRoutine bool
	var markPairs []string
	var brief bool
	var briefFull bool
	var markBriefDone bool
	var episodesFlag bool
	var episodeMax int
	var episodeScope string
	cmd := &cobra.Command{
		Use:   "curate",
		Short: "Run deterministic curation, output --candidates for agent review, or run --llm",
		RunE: func(cmd *cobra.Command, args []string) error {
			if printRoutine {
				fmt.Println(curator.NightlyRoutinePrompt())
				return nil
			}
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return err
			}
			effectiveDB := dbPath
			if effectiveDB == "" {
				effectiveDB, _ = config.DefaultDBPath()
			}
			active := scope.Resolve(cfg, cwdFlag, vaultFlag)
			readOnlyCurate := (brief && !markBriefDone) || (candidatesOnly && !markJudged)
			var writable []scope.ActiveVault
			for _, av := range active {
				if av.FullAccess && (readOnlyCurate || av.Config.DefaultWrite != "readonly") {
					writable = append(writable, av)
				}
			}

			if brief || markBriefDone {
				return runCurateBrief(writable, effectiveDB, brief, briefFull, markBriefDone, asJSON)
			}

			if len(markPairs) > 0 {
				if len(writable) == 0 {
					return fmt.Errorf("no writable vault resolved")
				}
				for _, rawPair := range markPairs {
					parts := strings.SplitN(rawPair, ",", 2)
					if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
						return fmt.Errorf("invalid --mark-pair %q: expected noteA.md,noteB.md", rawPair)
					}
					marked := false
					var lastErr error
					for _, av := range writable {
						root := config.ExpandHome(av.Config.Path)
						if err := curator.MarkPairJudged(root, parts[0], parts[1]); err != nil {
							lastErr = err
							continue
						}
						fmt.Printf("[%s] marked judged: %s <-> %s\n", av.Name, strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1]))
						marked = true
						if vaultFlag != "" || len(writable) == 1 {
							break
						}
					}
					if !marked && lastErr != nil {
						return lastErr
					}
				}
				return nil
			}

			if candidatesOnly {
				allCands := make([]curator.CandidatePair, 0)
				for _, av := range writable {
					root := config.ExpandHome(av.Config.Path)
					pairs, err := curator.FindCandidatePairs(av.Name, root, curator.CandidateOptions{
						DBPath:       effectiveDB,
						MaxPairs:     maxPairs,
						MinCosine:    minCosine,
						IgnoreJudged: allPairs,
					})
					if err != nil {
						return err
					}
					if markJudged && len(pairs) > 0 {
						if err := curator.MarkPairsJudged(root, pairs); err != nil {
							return err
						}
					}
					allCands = append(allCands, pairs...)
				}
				if asJSON {
					enc := json.NewEncoder(os.Stdout)
					enc.SetIndent("", "  ")
					return enc.Encode(allCands)
				}
				if len(allCands) == 0 {
					fmt.Println("No candidate note pairs found.")
					return nil
				}
				for _, c := range allCands {
					fmt.Printf("[%s] score=%.4f method=%s %s <-> %s\n", c.Vault, c.Score, c.Method, c.NoteA, c.NoteB)
					fmt.Printf("  --- %s ---\n  %s\n", c.NoteA, strings.ReplaceAll(c.ExcerptA, "\n", "\n  "))
					fmt.Printf("  --- %s ---\n  %s\n\n", c.NoteB, strings.ReplaceAll(c.ExcerptB, "\n", "\n  "))
				}
				return nil
			}

			type curateJSONEntry struct {
				curator.CurateReport
				Semantic  *curator.SemanticReport           `json:"semantic,omitempty"`
				Proposals *curator.ProposalDecisionReport   `json:"proposal_decisions,omitempty"`
				Episodes  *curator.EpisodeCompressionReport `json:"episodes,omitempty"`
			}
			var jsonOut []curateJSONEntry
			for _, av := range writable {
				root := config.ExpandHome(av.Config.Path)
				rep, err := curator.CurateWithOptions(av.Name, root, curator.CurateOptions{
					MaxNoteBytes:       av.Config.MaxNoteBytes,
					StaleDays:          staleDays,
					ProposalMaxAgeDays: av.Config.ProposalExpiryDays(),
					OversizeExempt:     av.Config.OversizeExempt,
				})
				if err != nil {
					return err
				}
				if !asJSON {
					fmt.Printf("[%s] notes=%d oversize=%d stale=%d unsynced_decisions=%d proposals_created=%d proposals_expired=%d proposals_open=%d\n",
						rep.VaultName, rep.IndexNotes, rep.OversizeNotes, rep.StaleNotes, rep.UnsyncedDecisions, rep.ProposalsCreated, rep.ProposalsExpired, rep.ProposalsOpen)
					if rep.OversizeNotes > 0 {
						fmt.Printf("[%s] oversize notes: run memtwig split --all-oversize\n", rep.VaultName)
					}
				}
				entry := curateJSONEntry{CurateReport: rep}
				if useLLM {
					srep, err := curator.CurateSemanticWithOptions(context.Background(), av.Name, root, cfg.LLM, curator.CandidateOptions{
						DBPath:       effectiveDB,
						MaxPairs:     maxPairs,
						MinCosine:    minCosine,
						IgnoreJudged: allPairs,
					})
					if err != nil {
						return err
					}
					entry.Semantic = &srep
					if !asJSON {
						fmt.Printf("[%s/llm] pairs=%d findings=%d proposals_created=%d\n",
							srep.VaultName, srep.PairsExamined, len(srep.Findings), srep.ProposalsCreated)
					}
					drep, err := curator.DecideProposalsWithLLM(context.Background(), root, cfg.LLM)
					if err != nil {
						return err
					}
					entry.Proposals = &drep
					entry.ProposalsOpen = drep.Open
					if !asJSON {
						fmt.Printf("[%s/llm] proposals approved=%d rejected=%d (stale=%d) still_open=%d\n",
							av.Name, drep.Approved, drep.Rejected, drep.Stale, drep.Open)
						for _, e := range drep.Errors {
							fmt.Printf("[%s/llm] left open: %s\n", av.Name, e)
						}
					}
				}
				if useLLM || episodesFlag {
					var erep curator.EpisodeCompressionReport
					var eerr error
					if strings.TrimSpace(episodeScope) != "" {
						res, err := curator.CompressEpisodesWithLLM(context.Background(), root, episodeScope, cfg.LLM, episodeMax)
						if err != nil {
							eerr = err
						} else {
							erep.Scopes = append(erep.Scopes, curator.EpisodeScopeReport{Scope: res.Scope, Compressed: res.Compressed, Nodes: res.Nodes, NextPending: res.NextPending})
							erep.Compressed = res.Compressed
						}
					} else {
						erep, eerr = curator.CompressEpisodesAcrossScopes(context.Background(), root, cfg.LLM, episodeMax)
					}
					if eerr != nil {
						return eerr
					}
					entry.Episodes = &erep
					if erep.Compressed > 0 {
						syncEpisodesBestEffort(cfg, av)
					}
					if !asJSON {
						fmt.Printf("[%s/llm] episodes compressed=%d\n", av.Name, erep.Compressed)
						for _, sr := range erep.Scopes {
							if sr.Compressed > 0 {
								fmt.Printf("[%s/llm] episodes scope=%s compressed=%d\n", av.Name, sr.Scope, sr.Compressed)
							}
						}
					}
				}
				jsonOut = append(jsonOut, entry)
			}
			if asJSON {
				enc := json.NewEncoder(os.Stdout)
				enc.SetIndent("", "  ")
				return enc.Encode(jsonOut)
			}
			return nil
		},
	}
	cmd.Flags().IntVar(&staleDays, "stale-days", 90, "flag active notes not updated in N days")
	cmd.Flags().BoolVar(&useLLM, "llm", false, "also run semantic contradiction check and decide every open proposal using the configured [llm] provider")
	cmd.Flags().IntVar(&maxPairs, "max-pairs", 6, "max note pairs to inspect in --candidates or --llm mode")
	cmd.Flags().BoolVar(&candidatesOnly, "candidates", false, "output vector/keyword candidate pairs as inputs for an agent (no LLM call)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "JSON output")
	cmd.Flags().Float64Var(&minCosine, "min-cosine", 0.55, "minimum cosine similarity for vector candidate selection")
	cmd.Flags().BoolVar(&allPairs, "all-pairs", false, "ignore .curator/judged_pairs.json rotation state")
	cmd.Flags().BoolVar(&markJudged, "mark-judged", false, "with --candidates, record returned pairs in .curator/judged_pairs.json")
	cmd.Flags().StringSliceVar(&markPairs, "mark-pair", nil, "mark note pair \"noteA.md,noteB.md\" as judged without running curation")
	cmd.Flags().BoolVar(&printRoutine, "print-routine", false, "print a copyable nightly curation prompt for agent schedulers")
	cmd.Flags().BoolVar(&brief, "brief", false, "print the deterministic Sleep Packet (dirty delta, conflict clusters, decay, lint, drift, hygiene) since the last --mark-brief-done")
	cmd.Flags().BoolVar(&briefFull, "full", false, "with --brief, ignore the watermark and scan every note")
	cmd.Flags().BoolVar(&markBriefDone, "mark-brief-done", false, "record the current note hashes in .curator/brief_watermark.json (end of a nightly run)")
	cmd.Flags().BoolVar(&episodesFlag, "episodes", false, "compress pending episodic-memory blocks with the configured [llm] provider (also runs with --llm)")
	cmd.Flags().IntVar(&episodeMax, "episode-max", 8, "with --episodes/--llm, max episodic blocks to compress per scope")
	cmd.Flags().StringVar(&episodeScope, "episode-scope", "", "with --episodes, restrict compression to one episodic scope")
	return cmd
}

// runCurateBrief implements `memtwig curate --brief [--json]` and `--mark-brief-done`.
func runCurateBrief(writable []scope.ActiveVault, dbFile string, brief, full, markDone, asJSON bool) error {
	if len(writable) == 0 {
		return fmt.Errorf("no writable vault resolved")
	}
	var briefs []*curator.SleepBrief
	for _, av := range writable {
		root := config.ExpandHome(av.Config.Path)
		if brief {
			b, err := curator.BuildSleepBrief(av.Name, root, curator.BriefOptions{
				DBPath:       dbFile,
				Full:         full,
				MaxNoteBytes: av.Config.MaxNoteBytes,
			})
			if err != nil {
				return err
			}
			briefs = append(briefs, b)
		}
		if markDone {
			w, err := curator.MarkBriefDone(av.Name, root, dbFile, time.Now())
			if err != nil {
				return err
			}
			if !asJSON || !brief {
				fmt.Printf("[%s] brief watermark set at %s (%d notes)\n", av.Name, w.LastRun, len(w.Notes))
			}
		}
	}
	if !brief {
		return nil
	}
	if asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if len(briefs) == 1 {
			return enc.Encode(briefs[0])
		}
		return enc.Encode(briefs)
	}
	for _, b := range briefs {
		fmt.Printf("[%s] clean=%v dirty=%d/%d conflicts=%d near_dups=%d consolidation=%d decay=%d rel_dates=%d broken_links=%d profile_refresh=%v proposals=%d oversize=%d unsynced=%d (%.1fms)\n",
			b.Vault, b.Clean, b.Watermark.DirtyNotes, b.Watermark.TotalNotes, len(b.ConflictClusters), len(b.NearDuplicates),
			len(b.ConsolidationClusters), len(b.DecayCandidates), len(b.RelativeDateLint), len(b.BrokenLinks),
			b.ProfileDossierDrift.NeedsRefresh, b.Hygiene.OpenProposals, len(b.Hygiene.OversizeNotes), len(b.Hygiene.UnsyncedDecisions), b.ElapsedMs)
		for _, c := range b.ConflictClusters {
			for _, p := range c.Pairs {
				fmt.Printf("  %s %.3f %s:%d <-> %s:%d %v\n", c.ID, p.Score, p.NoteA, p.LineA, p.NoteB, p.LineB, p.TriggerSignals)
			}
		}
		for _, s := range b.NextSteps {
			fmt.Printf("  next: %s\n", s)
		}
	}
	return nil
}

func cmdDoctor() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Run environment, vault, SQLite FTS5, and embeddings diagnostics",
		RunE: func(cmd *cobra.Command, args []string) error {
			checks := doctor.Run(context.Background(), cfgPath, dbPath)
			if asJSON {
				enc := json.NewEncoder(os.Stdout)
				enc.SetIndent("", "  ")
				return enc.Encode(checks)
			}
			failed := 0
			for _, c := range checks {
				fmt.Printf("%-6s %-18s %s\n", strings.ToUpper(c.Status), c.Name, c.Detail)
				if c.Status == "fail" {
					failed++
				}
			}
			if failed > 0 {
				return fmt.Errorf("%d diagnostic check(s) failed", failed)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "JSON output")
	return cmd
}

func cmdMigrate() *cobra.Command {
	var kind, defaultWrite string
	var alwaysInclude []string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "migrate <name> <dir>",
		Short: "Import an existing Markdown/Obsidian/notes directory without modifying files",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			rep, err := migrate.ImportExisting(cfgPath, args[0], args[1], kind, defaultWrite, alwaysInclude, dryRun)
			if err != nil {
				return err
			}
			mode := "registered"
			if rep.DryRun {
				mode = "dry-run"
			}
			fmt.Printf("[%s] %s (%s): notes=%d errors=%d warnings=%d\n",
				rep.VaultName, rep.Root, mode, rep.Notes, rep.Errors, rep.Warnings)
			return nil
		},
	}
	cmd.Flags().StringVar(&kind, "kind", "personal", "personal | org")
	cmd.Flags().StringVar(&defaultWrite, "write", "", "direct | propose | readonly")
	cmd.Flags().StringSliceVar(&alwaysInclude, "always-include", nil, "globs always included in org scopes")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "inspect directory without saving config")
	return cmd
}

func cmdServe() *cobra.Command {
	var addr string
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Start Streamable HTTP MCP + REST API server with RBAC and audit log",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return err
			}
			if addr == "" {
				addr = cfg.Server.Addr
			}
			st, err := index.Open(dbPath)
			if err != nil {
				return err
			}
			defer st.Close()
			auditPath := config.ExpandHome(cfg.Server.AuditLogPath)
			if auditPath == "" {
				if cdir, err := config.DefaultCacheDir(); err == nil {
					auditPath = filepath.Join(cdir, "audit.jsonl")
				}
			}
			srv := &server.Server{
				Cfg:        cfg,
				ConfigPath: cfgPath,
				Store:      st,
				Audit:      audit.New(auditPath),
				StaticUI:   ui.FS(),
				Version:    version,
			}
			fmt.Printf("memtwig %s listening on http://%s (ui=/, mcp=/mcp, api=/api/v1/*, tokens=%d)\n",
				version, addr, len(cfg.Server.Tokens))
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return server.ListenAndServe(ctx, addr, srv)
		},
	}
	cmd.Flags().StringVar(&addr, "addr", "", "listen address (default from config [server].addr or 127.0.0.1:8787)")
	return cmd
}

func cmdUI() *cobra.Command {
	var addr string
	cmd := &cobra.Command{
		Use:   "ui",
		Short: "Launch Memtwig Studio web UI locally (embedded in the binary)",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return err
			}
			if addr == "" {
				addr = cfg.Server.Addr
			}
			st, err := index.Open(dbPath)
			if err != nil {
				return err
			}
			defer st.Close()
			_, _ = st.EnsureFresh(context.Background(), cfg)
			auditPath := config.ExpandHome(cfg.Server.AuditLogPath)
			if auditPath == "" {
				if cdir, err := config.DefaultCacheDir(); err == nil {
					auditPath = filepath.Join(cdir, "audit.jsonl")
				}
			}
			srv := &server.Server{
				Cfg:        cfg,
				ConfigPath: cfgPath,
				Store:      st,
				Audit:      audit.New(auditPath),
				StaticUI:   ui.FS(),
				Version:    version,
			}
			fmt.Printf("memtwig Studio %s -> http://%s\n", version, addr)
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return server.ListenAndServe(ctx, addr, srv)
		},
	}
	cmd.Flags().StringVar(&addr, "addr", "", "listen address (default 127.0.0.1:8787)")
	return cmd
}

func cmdTUI() *cobra.Command {
	return &cobra.Command{
		Use:   "tui",
		Short: "Launch interactive terminal UI (search notes, review proposal diffs, inspect vaults & settings)",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return err
			}
			st, err := index.Open(dbPath)
			if err != nil {
				return err
			}
			defer st.Close()
			auditPath := config.ExpandHome(cfg.Server.AuditLogPath)
			if auditPath == "" {
				if cdir, err := config.DefaultCacheDir(); err == nil {
					auditPath = filepath.Join(cdir, "audit.jsonl")
				}
			}
			return tui.RunWithConfigPath(cfg, cfgPath, st, audit.New(auditPath), cwdFlag, vaultFlag, version)
		},
	}
}

func cmdSync() *cobra.Command {
	var push bool
	var message string
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Lint, commit dirty vault changes, optionally push, and refresh SQLite index",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(cfgPath)
			if err != nil {
				return err
			}
			active := scope.Resolve(cfg, cwdFlag, vaultFlag)
			for _, av := range active {
				if !av.FullAccess {
					continue
				}
				res, err := msync.SyncVault(av.Name, config.ExpandHome(av.Config.Path), av.Config.MaxNoteBytes, msync.Options{
					Push:         push,
					Message:      message,
					ScanEnvFiles: cfg.EffectiveScanEnvFiles(),
				})
				if err != nil {
					return err
				}
				fmt.Printf("[%s] %s\n", res.VaultName, res.Summary)
			}
			st, err := index.Open(dbPath)
			if err != nil {
				return err
			}
			defer st.Close()
			stats, err := st.RebuildOrUpdate(context.Background(), cfg, false)
			if err != nil {
				return err
			}
			fmt.Printf("index refreshed: indexed=%d skipped=%d removed=%d\n", stats.Indexed, stats.Skipped, stats.Removed)
			return nil
		},
	}
	cmd.Flags().BoolVar(&push, "push", false, "also git pull --rebase and git push")
	cmd.Flags().StringVarP(&message, "message", "m", "", "custom git commit message")
	return cmd
}

func cmdInstall() *cobra.Command {
	var dryRun bool
	var binPath string
	cmd := &cobra.Command{
		Use:   "install <claude|cursor|codex|antigravity|hermes|pi|all>",
		Short: "Configure AI harnesses to use memtwig hooks and MCP",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.EqualFold(strings.TrimSpace(args[0]), "all") {
				results, err := install.InstallAll(binPath, "", dryRun)
				if err != nil {
					return err
				}
				if len(results) == 0 {
					fmt.Println("No supported AI harness config folders detected.")
					return nil
				}
				for _, res := range results {
					state := "updated"
					if res.DryRun {
						state = "dry-run"
					} else if !res.Changed {
						state = "already configured"
					}
					fmt.Printf("[%s] %s (%s)\n", res.Harness, res.ConfigPath, state)
				}
				return nil
			}
			res, err := install.Install(args[0], binPath, "", dryRun)
			if err != nil {
				return err
			}
			mode := "updated"
			if res.DryRun {
				mode = "dry-run"
			} else if !res.Changed {
				mode = "already configured"
			}
			fmt.Printf("[%s] %s (%s)\n", res.Harness, res.ConfigPath, mode)
			if res.DryRun {
				fmt.Println(res.Preview)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print resulting config without writing to disk")
	cmd.Flags().StringVar(&binPath, "bin", "", "override memtwig binary path")
	return cmd
}
