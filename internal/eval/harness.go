package eval

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/embed"
	"github.com/memtwig/memtwig/internal/hook"
	"github.com/memtwig/memtwig/internal/index"
	"github.com/memtwig/memtwig/internal/scope"
	"github.com/memtwig/memtwig/internal/search"
)

// Retrieval modes.
const (
	ModeBM25   = "bm25"
	ModeHybrid = "hybrid"
	ModeHook   = "hook"
)

// Options configures a harness / suite run.
type Options struct {
	Mode       string // bm25 | hybrid | hook
	Embeddings string // none | stub | cloudflare | ollama | openai
	TopK       int    // results injected per turn (token accounting); metrics always look at 10
	// EmbeddingsConfig, when non-nil, overrides the provider config derived from Embeddings
	// (e.g. the user's own config.toml for a real hybrid run).
	EmbeddingsConfig *config.EmbeddingsConfig
}

// Normalize fills defaults and validates the option values.
func (o Options) Normalize() (Options, error) {
	if o.Mode == "" {
		o.Mode = ModeBM25
	}
	if o.Embeddings == "" {
		o.Embeddings = "none"
	}
	if o.TopK <= 0 {
		o.TopK = 5
	}
	switch o.Mode {
	case ModeBM25, ModeHybrid, ModeHook:
	default:
		return o, fmt.Errorf("unknown --mode %q (want bm25|hybrid|hook)", o.Mode)
	}
	switch o.Embeddings {
	case "none", "stub", "cloudflare", "ollama", "openai":
	default:
		return o, fmt.Errorf("unknown --embeddings %q (want none|stub|cloudflare|ollama|openai)", o.Embeddings)
	}
	return o, nil
}

// EmbeddingsFor maps an --embeddings value to a provider config with sane offline defaults.
// Real providers read their keys from the usual environment variables.
func EmbeddingsFor(name string) config.EmbeddingsConfig {
	ec := config.Default().Embeddings
	switch name {
	case "stub":
		ec.Provider = "stub"
		ec.Model = "stub"
		ec.Dimensions = embed.StubDimensions
		ec.CosineThreshold = embed.StubCosineThreshold
	case "cloudflare":
		ec.Provider = "cloudflare"
		ec.Model = "@cf/baai/bge-m3"
		ec.Endpoint = os.Getenv("MEMTWIG_EVAL_EMBED_ENDPOINT")
		ec.AccountID = firstEnv("MEMTWIG_EVAL_CF_ACCOUNT_ID", "CLOUDFLARE_ACCOUNT_ID")
		ec.TimeoutMS = 15000
	case "ollama":
		ec.Provider = "ollama"
		if ep := os.Getenv("MEMTWIG_EVAL_EMBED_ENDPOINT"); ep != "" {
			ec.Endpoint = ep
		}
		ec.TimeoutMS = 15000
	case "openai":
		ec.Provider = "openai"
		ec.Model = "text-embedding-3-small"
		ec.Endpoint = os.Getenv("MEMTWIG_EVAL_EMBED_ENDPOINT")
		ec.Dimensions = 1536
		ec.TimeoutMS = 15000
	default:
		ec.Provider = "none"
	}
	return ec
}

func firstEnv(keys ...string) string {
	for _, k := range keys {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return ""
}

// Harness is an isolated temp vault + SQLite index wired to the real memtwig search/hook code.
type Harness struct {
	Opts      Options
	VaultName string
	VaultRoot string
	DBPath    string
	Cfg       *config.Config
	Store     *index.Store
	Active    []scope.ActiveVault
	Stats     index.Stats
	tmpDir    string
	restore   func()
}

// HarnessVaultName is the vault id used for fixture vaults.
const HarnessVaultName = "eval"

// NewHarness creates a temp dir, lets populate write the Markdown vault into
// <tmp>/vault, and indexes it into a fresh SQLite DB. Fixtures are always copied, so
// hooks and the curator never touch committed files.
func NewHarness(ctx context.Context, opts Options, populate func(vaultDir string) error) (*Harness, error) {
	opts, err := opts.Normalize()
	if err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp("", "memtwig-eval-*")
	if err != nil {
		return nil, err
	}
	vaultRoot := filepath.Join(tmp, "vault")
	h := &Harness{Opts: opts, VaultName: HarnessVaultName, VaultRoot: vaultRoot, tmpDir: tmp}
	if err := os.MkdirAll(vaultRoot, 0o755); err != nil {
		h.Close()
		return nil, err
	}
	if populate != nil {
		if err := populate(vaultRoot); err != nil {
			h.Close()
			return nil, fmt.Errorf("populate vault: %w", err)
		}
	}
	h.DBPath = filepath.Join(tmp, "index.db")

	cfg := config.Default()
	cfg.Identity.InjectOnSessionStart = false
	cfg.Identity.SoulFile = ""
	cfg.Retrieval.DefaultTopK = opts.TopK
	switch {
	case opts.EmbeddingsConfig != nil:
		cfg.Embeddings = *opts.EmbeddingsConfig
	case opts.Mode == ModeBM25:
		cfg.Embeddings = EmbeddingsFor("none")
	default:
		cfg.Embeddings = EmbeddingsFor(opts.Embeddings)
	}
	cfg.Vaults[h.VaultName] = config.VaultConfig{Path: vaultRoot, Kind: "personal", DefaultWrite: "direct"}
	h.Cfg = cfg

	// Pin scope resolution to the eval vault regardless of the caller's environment
	// (scope.Resolve honours MEMTWIG_VAULT; the hook also writes its dedup cache).
	h.restore = setEnv(map[string]string{
		"MEMTWIG_VAULT":     h.VaultName,
		"MEMTWIG_CACHE_DIR": filepath.Join(tmp, "cache"),
	})

	st, err := index.Open(h.DBPath)
	if err != nil {
		h.Close()
		return nil, err
	}
	h.Store = st
	stats, err := st.RebuildOrUpdate(ctx, cfg, true)
	if err != nil {
		h.Close()
		return nil, fmt.Errorf("index fixture vault: %w", err)
	}
	h.Stats = stats
	h.Active = []scope.ActiveVault{{Name: h.VaultName, Config: cfg.Vaults[h.VaultName], FullAccess: true, MatchReason: "eval"}}
	return h, nil
}

// Close releases the index and removes the temp dir.
func (h *Harness) Close() {
	if h == nil {
		return
	}
	if h.Store != nil {
		_ = h.Store.Close()
		h.Store = nil
	}
	if h.restore != nil {
		h.restore()
		h.restore = nil
	}
	if h.tmpDir != "" {
		_ = os.RemoveAll(h.tmpDir)
		h.tmpDir = ""
	}
}

// TempDir returns the harness scratch dir (removed on Close).
func (h *Harness) TempDir() string { return h.tmpDir }

// Retrieval is one query's outcome.
type Retrieval struct {
	Paths    []string // ranked unique note paths (up to 10 for bm25/hybrid, top_k for hook)
	Injected string   // the text an agent would receive for this turn ("" when skipped)
	Skipped  bool     // gate decided not to inject anything
	Latency  time.Duration
	Warning  string
}

// metricsDepth is how many results we pull for R@10/MRR@10.
const metricsDepth = 10

// Retrieve runs one query through the configured mode. gate=true applies the hook's
// courtesy/empty-term gate (search.Options.RequireGate) in bm25/hybrid mode.
func (h *Harness) Retrieve(ctx context.Context, query string, gate bool) (Retrieval, error) {
	if h.Opts.Mode == ModeHook {
		return h.retrieveHook(ctx, query)
	}
	start := time.Now()
	results, warn, err := search.Query(ctx, h.Store, h.Cfg, h.Active, query, search.Options{
		TopK:        metricsDepth,
		NoVectors:   h.Opts.Mode == ModeBM25,
		MaxChars:    h.Cfg.Retrieval.MaxSnippetChars,
		RequireGate: gate,
	})
	lat := time.Since(start)
	if err != nil {
		return Retrieval{}, err
	}
	r := Retrieval{Latency: lat, Warning: warn}
	for _, res := range results {
		r.Paths = append(r.Paths, res.Path)
	}
	if len(results) == 0 {
		r.Skipped = true
		return r, nil
	}
	n := h.Opts.TopK
	if n > len(results) {
		n = len(results)
	}
	r.Injected = formatInjected(results[:n])
	return r, nil
}

// formatInjected mirrors the block hook.Run writes, so token accounting matches production.
func formatInjected(results []search.Result) string {
	var sb strings.Builder
	sb.WriteString("## From memtwig (relevant, non-exhaustive)\n")
	for _, res := range results {
		sb.WriteString(fmt.Sprintf("- [%s] %s: %s\n", res.Vault, res.Path, res.Snippet))
	}
	return strings.TrimSpace(sb.String())
}

var reHookLine = regexp.MustCompile(`(?m)^- \[[^\]]+\] ([^:\n]+): `)

func (h *Harness) retrieveHook(ctx context.Context, query string) (Retrieval, error) {
	payload, _ := json.Marshal(map[string]string{"prompt": query, "cwd": h.tmpDir})
	var out bytes.Buffer
	start := time.Now()
	if err := hook.Run(ctx, "claude", h.Cfg, h.Store, bytes.NewReader(payload), &out); err != nil {
		return Retrieval{}, err
	}
	lat := time.Since(start)
	text := ExtractHookContext(out.Bytes())
	r := Retrieval{Latency: lat, Injected: text, Skipped: strings.TrimSpace(text) == ""}
	for _, m := range reHookLine.FindAllStringSubmatch(text, -1) {
		r.Paths = append(r.Paths, strings.TrimSpace(m[1]))
	}
	return r, nil
}

// ExtractHookContext returns the injected text from a claude/codex or antigravity hook reply.
func ExtractHookContext(raw []byte) string {
	var out struct {
		HookSpecificOutput struct {
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
		InjectSteps []struct {
			SystemMessage struct {
				SystemMessage string `json:"systemMessage"`
			} `json:"systemMessage"`
		} `json:"injectSteps"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(raw), &out); err != nil {
		return ""
	}
	if out.HookSpecificOutput.AdditionalContext != "" {
		return out.HookSpecificOutput.AdditionalContext
	}
	var parts []string
	for _, s := range out.InjectSteps {
		parts = append(parts, s.SystemMessage.SystemMessage)
	}
	return strings.Join(parts, "\n")
}

// setEnv sets env vars and returns a func restoring the previous values.
func setEnv(vals map[string]string) func() {
	type prev struct {
		v  string
		ok bool
	}
	old := map[string]prev{}
	for k, v := range vals {
		pv, ok := os.LookupEnv(k)
		old[k] = prev{pv, ok}
		_ = os.Setenv(k, v)
	}
	return func() {
		for k, p := range old {
			if p.ok {
				_ = os.Setenv(k, p.v)
			} else {
				_ = os.Unsetenv(k)
			}
		}
	}
}

// MaterializeFS copies an fs.FS subtree (e.g. embedded fixtures) into dst on disk.
func MaterializeFS(fsys fs.FS, root, dst string) error {
	return fs.WalkDir(fsys, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(filepath.FromSlash(root), filepath.FromSlash(p))
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o644)
	})
}
