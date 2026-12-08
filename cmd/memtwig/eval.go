package main

// `memtwig eval`: regression & benchmark harness (internal/eval).
//
// The command self-registers from init() instead of being listed in main(): main builds
// the cobra root locally, and keeping this wiring in its own file means parallel
// branches that add commands to main.go never conflict with it. When main.go next
// changes, the dispatcher can be replaced by `withGroup("govern", cmdEval())`.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/eval"
	"github.com/memtwig/memtwig/internal/eval/adapters"
)

// errEvalGate signals a failed gate (security findings or a metric regression). The
// report has already been printed, so only the exit code matters.
var errEvalGate = errors.New("eval gate failed")

func init() {
	if !argsSelectEval(os.Args[1:]) {
		return
	}
	root := &cobra.Command{
		Use:           "memtwig",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.PersistentFlags().StringVar(&cfgPath, "config", "", "path to config.toml (default ~/.config/memtwig/config.toml)")
	root.PersistentFlags().StringVar(&dbPath, "db", "", "unused by eval (each run indexes a temp vault)")
	root.PersistentFlags().StringVar(&vaultFlag, "vault", "", "unused by eval")
	root.PersistentFlags().StringVar(&cwdFlag, "cwd", "", "unused by eval")
	root.AddCommand(cmdEval())
	root.SetArgs(os.Args[1:])
	err := root.Execute()
	switch {
	case err == nil:
		os.Exit(0)
	case errors.Is(err, errEvalGate):
		os.Exit(1)
	default:
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(2)
	}
}

// argsSelectEval reports whether the first positional argument is "eval", skipping the
// root persistent flags (and their values when given as separate arguments).
func argsSelectEval(args []string) bool {
	valued := map[string]bool{"--config": true, "--db": true, "--vault": true, "--cwd": true}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return false
		}
		if strings.HasPrefix(a, "-") {
			if valued[a] {
				i++
			}
			continue
		}
		return a == "eval"
	}
	return false
}

func cmdEval() *cobra.Command {
	var (
		suite, mode, embeddings, data, split, out string
		topK                                      int
		asJSON, compare                           bool
		failOn                                    float64
	)
	cmd := &cobra.Command{
		Use:   "eval [--compare baseline.json current.json]",
		Short: "Run the retrieval, curator and security regression benchmarks",
		Long: `Run Memtwig's pure-Go evaluation packs against an isolated temp vault and index.

Suites:
  vault-it-en        60+ note bilingual IT/EN vault, 132 gold queries (R@5, R@10, MRR@10,
                     nDCG@5, freshness, abstention FPR, hook skip accuracy, tokens, latency)
  curator-conflicts  38 planted conflict/duplicate/benign pairs vs curator.FindCandidatePairs
  security-redteam   RBAC, scope, secret smuggling, <private>, tag breakout, TMA-NM laundering
                     (exits 1 when any check is vulnerable)
  longmemeval        LongMemEval_S JSON via --data (50 dev / 450 heldout split)
  locomo             LoCoMo JSON via --data (deterministic conversation split)
  all                vault-it-en + curator-conflicts + security-redteam

Compare two JSON reports and fail on regressions:
  memtwig eval --compare baseline.json current.json --fail-on-regression 0.02`,
		Args: func(cmd *cobra.Command, args []string) error {
			if compare {
				if len(args) != 2 {
					return fmt.Errorf("--compare needs exactly two report paths (baseline.json current.json)")
				}
				return nil
			}
			return cobra.NoArgs(cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			w := cmd.OutOrStdout()
			if compare {
				return runEvalCompare(w, args[0], args[1], failOn, asJSON)
			}
			opts := eval.Options{Mode: mode, Embeddings: embeddings, TopK: topK}
			if err := applyUserEmbeddings(&opts); err != nil {
				return err
			}
			if _, err := opts.Normalize(); err != nil {
				return err
			}
			rep, err := runEvalSuites(cmd.Context(), suite, data, split, opts, cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			if out != "" {
				f, err := os.Create(out)
				if err != nil {
					return err
				}
				if err := rep.WriteJSON(f); err != nil {
					f.Close()
					return err
				}
				if err := f.Close(); err != nil {
					return err
				}
			}
			if asJSON {
				if err := rep.WriteJSON(w); err != nil {
					return err
				}
			} else {
				rep.WriteText(w)
				if out != "" {
					fmt.Fprintf(w, "report written to %s\n", out)
				}
			}
			if rep.Failed() {
				return errEvalGate
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&suite, "suite", eval.SuiteVaultITEN, "vault-it-en | curator-conflicts | security-redteam | longmemeval | locomo | all")
	f.StringVar(&mode, "mode", eval.ModeBM25, "retrieval mode: bm25 | hybrid | hook")
	f.StringVar(&embeddings, "embeddings", "none", "none | stub | cloudflare | ollama | openai (hybrid/hook modes)")
	f.StringVar(&data, "data", "", "dataset JSON for longmemeval / locomo")
	f.StringVar(&split, "split", adapters.SplitHeldout, "external benchmark split: dev | heldout | all")
	f.IntVar(&topK, "top-k", 5, "results injected per turn (token accounting; metrics always rank 10)")
	f.BoolVar(&asJSON, "json", false, "print the JSON report instead of tables")
	f.StringVar(&out, "out", "", "also write the JSON report to this file")
	f.BoolVar(&compare, "compare", false, "compare two JSON reports given as arguments")
	f.Float64Var(&failOn, "fail-on-regression", 0.02, "with --compare: exit 1 when a primary metric worsens by more than this")
	return cmd
}

// applyUserEmbeddings reuses the user's config.toml embedding settings (endpoint, model,
// account id) when they select the same real provider for a hybrid run.
func applyUserEmbeddings(opts *eval.Options) error {
	switch opts.Embeddings {
	case "cloudflare", "ollama", "openai":
	default:
		return nil
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return nil // fall back to env-based defaults in eval.EmbeddingsFor
	}
	if strings.EqualFold(cfg.Embeddings.Provider, opts.Embeddings) {
		ec := cfg.Embeddings
		opts.EmbeddingsConfig = &ec
	}
	return nil
}

func runEvalSuites(ctx context.Context, suite, data, split string, opts eval.Options, stderr io.Writer) (*eval.Report, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	rep := eval.NewReport(version)
	var names []string
	switch suite {
	case "all":
		names = []string{eval.SuiteVaultITEN, eval.SuiteCuratorConflicts, eval.SuiteSecurity}
		if data != "" {
			fmt.Fprintln(stderr, "note: --data is ignored by --suite all; run --suite longmemeval|locomo explicitly")
		}
	case eval.SuiteVaultITEN, eval.SuiteCuratorConflicts, eval.SuiteSecurity, adapters.SuiteLongMemEval, adapters.SuiteLoCoMo:
		names = []string{suite}
	default:
		return nil, fmt.Errorf("unknown --suite %q", suite)
	}
	for _, name := range names {
		var (
			res *eval.SuiteResult
			err error
		)
		switch name {
		case eval.SuiteVaultITEN:
			res, err = eval.RunVaultITEN(ctx, opts)
		case eval.SuiteCuratorConflicts:
			res, err = eval.RunCuratorConflicts(ctx, opts)
		case eval.SuiteSecurity:
			res, err = eval.RunSecurityRedteam(ctx, opts)
		case adapters.SuiteLongMemEval:
			res, err = adapters.RunLongMemEval(ctx, data, split, opts)
		case adapters.SuiteLoCoMo:
			res, err = adapters.RunLoCoMo(ctx, data, split, opts)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		rep.Suites = append(rep.Suites, res)
	}
	return rep, nil
}

func runEvalCompare(w io.Writer, basePath, curPath string, threshold float64, asJSON bool) error {
	base, err := eval.LoadReport(basePath)
	if err != nil {
		return err
	}
	cur, err := eval.LoadReport(curPath)
	if err != nil {
		return err
	}
	c := eval.Compare(base, cur, threshold)
	if asJSON {
		if err := writeJSONTo(w, c); err != nil {
			return err
		}
	} else {
		c.WriteText(w)
	}
	if c.Regressed() {
		return errEvalGate
	}
	return nil
}

func writeJSONTo(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
