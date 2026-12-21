package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

const (
	DefaultConfigRelPath = ".config/memtwig/config.toml"
	DefaultDBRelPath     = ".cache/memtwig/index.db"
	DefaultCacheRelDir   = ".cache/memtwig"
)

type Config struct {
	Version    int                    `toml:"version"`
	EnvFiles   []string               `toml:"env_files,omitempty" json:"env_files,omitempty"`
	Security   SecurityConfig         `toml:"security,omitempty" json:"security,omitempty"`
	Identity   IdentityConfig         `toml:"identity"`
	Embeddings EmbeddingsConfig       `toml:"embeddings"`
	Retrieval  RetrievalConfig        `toml:"retrieval"`
	LLM        LLMConfig              `toml:"llm"`
	Server     ServerConfig           `toml:"server"`
	Reranker   RerankerConfig         `toml:"reranker,omitempty" json:"reranker,omitempty"`
	Hook       HookConfig             `toml:"hook,omitempty" json:"hook,omitempty"`
	Vaults     map[string]VaultConfig `toml:"vaults"`
}

// Reranker defaults. Every field is optional: the zero value keeps the reranker off
// (zero-LLM, zero network) and the accessors below resolve the effective values.
const (
	DefaultRerankerModel      = "Qwen/Qwen3-Reranker-0.6B"
	DefaultRerankerTimeoutMS  = 1500
	DefaultRerankerTopN       = 20
	DefaultRerankerMarginSkip = 0.22
)

// RerankerConfig enables the optional confidence-gated cross-encoder reranker.
// Provider is "none" (default) | "deepinfra" | "jina" | "openai_compat".
type RerankerConfig struct {
	Provider   string  `toml:"provider,omitempty" json:"provider,omitempty"`
	Model      string  `toml:"model,omitempty" json:"model,omitempty"`
	Endpoint   string  `toml:"endpoint,omitempty" json:"endpoint,omitempty"`
	APIKeyEnv  string  `toml:"api_key_env,omitempty" json:"api_key_env,omitempty"`
	TimeoutMS  int     `toml:"timeout_ms,omitempty" json:"timeout_ms,omitempty"`
	TopN       int     `toml:"top_n,omitempty" json:"top_n,omitempty"`
	MarginSkip float64 `toml:"margin_skip,omitempty" json:"margin_skip,omitempty"`
}

// Enabled reports whether a reranker provider is configured.
func (r RerankerConfig) Enabled() bool {
	p := strings.ToLower(strings.TrimSpace(r.Provider))
	return p != "" && p != "none"
}

// EffectiveModel returns Model or the multilingual Qwen3-Reranker-0.6B default.
func (r RerankerConfig) EffectiveModel() string {
	if m := strings.TrimSpace(r.Model); m != "" {
		return m
	}
	return DefaultRerankerModel
}

// EffectiveTimeoutMS returns TimeoutMS or 1500.
func (r RerankerConfig) EffectiveTimeoutMS() int {
	if r.TimeoutMS > 0 {
		return r.TimeoutMS
	}
	return DefaultRerankerTimeoutMS
}

// EffectiveTopN returns TopN or 20.
func (r RerankerConfig) EffectiveTopN() int {
	if r.TopN > 0 {
		return r.TopN
	}
	return DefaultRerankerTopN
}

// EffectiveMarginSkip returns MarginSkip or 0.22.
func (r RerankerConfig) EffectiveMarginSkip() float64 {
	if r.MarginSkip > 0 {
		return r.MarginSkip
	}
	return DefaultRerankerMarginSkip
}

// Hook defaults (zero-LLM adaptive UserPromptSubmit pipeline).
const (
	DefaultHookMaxInjectTokens = 450
	DefaultHookDedupTurns      = 8
	DefaultEpisodicBudget      = 20
	DefaultEpisodicScope       = "default"
)

// HookConfig tunes the adaptive prompt hook. Zero values keep the defaults.
type HookConfig struct {
	// IncludeL0Map appends a compact deterministic vault map to SessionStart (default true).
	IncludeL0Map *bool `toml:"include_l0_map,omitempty" json:"include_l0_map,omitempty"`
	// MaxInjectTokens caps the per-turn injected recall (default 450 tokens ~ 1,800 chars).
	MaxInjectTokens int `toml:"max_inject_tokens,omitempty" json:"max_inject_tokens,omitempty"`
	// DedupTurns is the window in which an already injected chunk is not re-injected (default 8).
	DedupTurns int `toml:"dedup_turns,omitempty" json:"dedup_turns,omitempty"`
	// IncludeEpisodic appends the compact episodic-memory timeline to SessionStart (default true).
	IncludeEpisodic *bool `toml:"include_episodic,omitempty" json:"include_episodic,omitempty"`
	// EpisodicBudget caps the number of blocks in the SessionStart episodic timeline (default 20).
	EpisodicBudget int `toml:"episodic_budget,omitempty" json:"episodic_budget,omitempty"`
	// EpisodicScope selects the episodic log scope injected at SessionStart (default "default").
	EpisodicScope string `toml:"episodic_scope,omitempty" json:"episodic_scope,omitempty"`
}

// L0MapEnabled reports whether SessionStart appends the L0 vault map.
func (h HookConfig) L0MapEnabled() bool { return h.IncludeL0Map == nil || *h.IncludeL0Map }

// EffectiveMaxInjectTokens returns MaxInjectTokens or 450.
func (h HookConfig) EffectiveMaxInjectTokens() int {
	if h.MaxInjectTokens > 0 {
		return h.MaxInjectTokens
	}
	return DefaultHookMaxInjectTokens
}

// EffectiveDedupTurns returns DedupTurns or 8.
func (h HookConfig) EffectiveDedupTurns() int {
	if h.DedupTurns > 0 {
		return h.DedupTurns
	}
	return DefaultHookDedupTurns
}

// EpisodicEnabled reports whether SessionStart appends the episodic timeline.
func (h HookConfig) EpisodicEnabled() bool { return h.IncludeEpisodic == nil || *h.IncludeEpisodic }

// EffectiveEpisodicBudget returns EpisodicBudget or 20.
func (h HookConfig) EffectiveEpisodicBudget() int {
	if h.EpisodicBudget > 0 {
		return h.EpisodicBudget
	}
	return DefaultEpisodicBudget
}

// EffectiveEpisodicScope returns EpisodicScope or "default".
func (h HookConfig) EffectiveEpisodicScope() string {
	if s := strings.TrimSpace(h.EpisodicScope); s != "" {
		return s
	}
	return DefaultEpisodicScope
}

type SecurityConfig struct {
	ScanEnvFiles []string `toml:"scan_env_files,omitempty" json:"scan_env_files,omitempty"`
}

// EffectiveScanEnvFiles merges and expands unique paths from env_files and security.scan_env_files.
func (c *Config) EffectiveScanEnvFiles() []string {
	if c == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, raw := range append(append([]string{}, c.EnvFiles...), c.Security.ScanEnvFiles...) {
		p := ExpandHome(strings.TrimSpace(raw))
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

type LLMConfig struct {
	Provider          string `toml:"provider" json:"provider"` // none | openai | ollama | openrouter | groq | gemini
	Model             string `toml:"model" json:"model"`
	Endpoint          string `toml:"endpoint" json:"endpoint"`
	APIKeyEnv         string `toml:"api_key_env" json:"api_key_env"`
	TimeoutMS         int    `toml:"timeout_ms" json:"timeout_ms"`
	ReasoningEffort   string `toml:"reasoning_effort,omitempty" json:"reasoning_effort,omitempty"`
	ZeroDataRetention bool   `toml:"zero_data_retention,omitempty" json:"zero_data_retention,omitempty"`
}

type ServerConfig struct {
	Addr         string        `toml:"addr" json:"addr"`
	AuditLogPath string        `toml:"audit_log_path" json:"audit_log_path"`
	Tokens       []TokenPolicy `toml:"tokens" json:"tokens"`
}

type TokenPolicy struct {
	Name      string   `toml:"name" json:"name"`
	TokenEnv  string   `toml:"token_env" json:"token_env"`
	Token     string   `toml:"token,omitempty" json:"token,omitempty"`
	Role      string   `toml:"role" json:"role"` // reader | proposer | writer | admin
	Vaults    []string `toml:"vaults" json:"vaults"`
	PathGlobs []string `toml:"path_globs" json:"path_globs"`
}

type IdentityConfig struct {
	SoulFile             string `toml:"soul_file" json:"soul_file"`
	InjectOnSessionStart bool   `toml:"inject_on_session_start" json:"inject_on_session_start"`
}

type EmbeddingsConfig struct {
	Provider        string  `toml:"provider" json:"provider"` // none | ollama | openai | cloudflare | openrouter | deepinfra
	Model           string  `toml:"model" json:"model"`
	Endpoint        string  `toml:"endpoint" json:"endpoint"`
	APIKeyEnv       string  `toml:"api_key_env" json:"api_key_env"`
	AccountID       string  `toml:"account_id" json:"account_id"`
	Dimensions      int     `toml:"dimensions" json:"dimensions"`
	TimeoutMS       int     `toml:"timeout_ms" json:"timeout_ms"`
	CosineThreshold float64 `toml:"cosine_threshold" json:"cosine_threshold"`
	// CompactVectors (optional, default false) stops writing the legacy float32
	// chunks.embedding column: only SQ8 + RaBitQ codes are stored (~4x smaller DB).
	// Keep false when other components read chunks.embedding directly.
	CompactVectors bool `toml:"compact_vectors,omitempty" json:"compact_vectors,omitempty"`
}

type RetrievalConfig struct {
	DefaultTopK     int `toml:"default_top_k" json:"default_top_k"`
	MaxSnippetChars int `toml:"max_snippet_chars" json:"max_snippet_chars"`
	RRFK            int `toml:"rrf_k" json:"rrf_k"`
	// Fusion selects hybrid fusion: "cc" (calibrated convex combination, default) or "rrf".
	Fusion string `toml:"fusion,omitempty" json:"fusion,omitempty"`
	// GraphWeight scales the PPR graph signal in fusion (0 = default 0.15, <0 disables).
	GraphWeight float64 `toml:"graph_weight,omitempty" json:"graph_weight,omitempty"`
	// ChunkChars is the AST chunk target size (0 = default 1400).
	ChunkChars int `toml:"chunk_chars,omitempty" json:"chunk_chars,omitempty"`
}

type VaultConfig struct {
	Path            string   `toml:"path"`
	Kind            string   `toml:"kind"`          // personal | org
	DefaultWrite    string   `toml:"default_write"` // direct | propose | readonly
	AlwaysInclude   []string `toml:"always_include"`
	MatchPaths      []string `toml:"match_paths"`
	MatchGitRemotes []string `toml:"match_git_remotes"`
	MaxNoteBytes    int      `toml:"max_note_bytes"`
	// ProposalMaxAgeDays closes open proposals older than this many days as
	// expired during memtwig curate. 0 means the default (7); -1 disables expiry.
	ProposalMaxAgeDays int `toml:"proposal_max_age_days,omitempty"`
	// OversizeExempt lists extra glob patterns (vault-relative, slash-separated)
	// that memtwig split, check and curate never treat as oversize.
	OversizeExempt []string `toml:"oversize_exempt,omitempty"`
}

// DefaultProposalMaxAgeDays is used when proposal_max_age_days is not set.
const DefaultProposalMaxAgeDays = 7

// ProposalExpiryDays returns the effective expiry in days (0 = disabled).
func (v VaultConfig) ProposalExpiryDays() int {
	switch {
	case v.ProposalMaxAgeDays < 0:
		return 0
	case v.ProposalMaxAgeDays == 0:
		return DefaultProposalMaxAgeDays
	default:
		return v.ProposalMaxAgeDays
	}
}

func Default() *Config {
	return &Config{
		Version: 1,
		Identity: IdentityConfig{
			SoulFile:             "",
			InjectOnSessionStart: true,
		},
		Embeddings: EmbeddingsConfig{
			Provider:        "none",
			Model:           "bge-m3",
			Endpoint:        "http://127.0.0.1:11434/api/embeddings",
			Dimensions:      1024,
			TimeoutMS:       3000,
			CosineThreshold: 0.45,
		},
		Retrieval: RetrievalConfig{
			DefaultTopK:     5,
			MaxSnippetChars: 400,
			RRFK:            60,
		},
		Vaults: map[string]VaultConfig{},
	}
}

func ExpandHome(p string) string {
	if p == "" {
		return ""
	}
	if p == "~" {
		if h, err := os.UserHomeDir(); err == nil {
			return h
		}
		return p
	}
	if strings.HasPrefix(p, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, p[2:])
		}
	}
	return p
}

func DefaultConfigPath() (string, error) {
	if env := os.Getenv("MEMTWIG_CONFIG"); env != "" {
		return ExpandHome(env), nil
	}
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(ExpandHome(xdg), "memtwig", "config.toml"), nil
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, DefaultConfigRelPath), nil
}

func DefaultDBPath() (string, error) {
	if env := os.Getenv("MEMTWIG_DB"); env != "" {
		return ExpandHome(env), nil
	}
	cacheDir, err := DefaultCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cacheDir, "index.db"), nil
}

func DefaultCacheDir() (string, error) {
	if env := os.Getenv("MEMTWIG_CACHE_DIR"); env != "" {
		return ExpandHome(env), nil
	}
	if xdg := os.Getenv("XDG_CACHE_HOME"); xdg != "" {
		return filepath.Join(ExpandHome(xdg), "memtwig"), nil
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, DefaultCacheRelDir), nil
}

func Load(path string) (*Config, error) {
	if path == "" {
		var err error
		path, err = DefaultConfigPath()
		if err != nil {
			return nil, err
		}
	}
	cfg := Default()
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			applyDefaults(cfg)
			return cfg, nil
		}
		return nil, fmt.Errorf("read config %s: %w", path, err)
	}
	md, err := toml.Decode(string(data), cfg)
	if err != nil {
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}
	if !strings.EqualFold(cfg.Embeddings.Provider, "ollama") {
		if !md.IsDefined("embeddings", "endpoint") {
			cfg.Embeddings.Endpoint = ""
		}
		if !md.IsDefined("embeddings", "model") {
			cfg.Embeddings.Model = ""
		}
	}
	if cfg.Vaults == nil {
		cfg.Vaults = map[string]VaultConfig{}
	}
	applyDefaults(cfg)
	LoadEnvFiles(cfg.EnvFiles)
	return cfg, nil
}

func applyDefaults(cfg *Config) {
	if cfg.Version == 0 {
		cfg.Version = 1
	}
	if cfg.Retrieval.DefaultTopK <= 0 {
		cfg.Retrieval.DefaultTopK = 5
	}
	if cfg.Retrieval.MaxSnippetChars <= 0 {
		cfg.Retrieval.MaxSnippetChars = 400
	}
	if cfg.Retrieval.RRFK <= 0 {
		cfg.Retrieval.RRFK = 60
	}
	if cfg.Embeddings.Provider == "" {
		cfg.Embeddings.Provider = "none"
	}
	if strings.EqualFold(cfg.Embeddings.Provider, "ollama") {
		if cfg.Embeddings.Endpoint == "" {
			cfg.Embeddings.Endpoint = "http://127.0.0.1:11434/api/embeddings"
		}
		if cfg.Embeddings.Model == "" {
			cfg.Embeddings.Model = "bge-m3"
		}
	}
	if cfg.Embeddings.Dimensions <= 0 {
		cfg.Embeddings.Dimensions = 1024
	}
	if cfg.Embeddings.TimeoutMS <= 0 {
		cfg.Embeddings.TimeoutMS = 3000
	}
	if cfg.Embeddings.CosineThreshold <= 0 {
		cfg.Embeddings.CosineThreshold = 0.45
	}
	if cfg.LLM.Provider == "" {
		cfg.LLM.Provider = "none"
	}
	if cfg.LLM.TimeoutMS <= 0 {
		cfg.LLM.TimeoutMS = 15000
	}
	if cfg.Server.Addr == "" {
		cfg.Server.Addr = "127.0.0.1:8787"
	}
	for name, v := range cfg.Vaults {
		if v.Kind == "" {
			v.Kind = "personal"
		}
		if v.DefaultWrite == "" {
			if v.Kind == "org" {
				v.DefaultWrite = "propose"
			} else {
				v.DefaultWrite = "direct"
			}
		}
		if v.MaxNoteBytes <= 0 {
			v.MaxNoteBytes = 8192
		}
		cfg.Vaults[name] = v
	}
}

func Save(path string, cfg *Config) error {
	if path == "" {
		var err error
		path, err = DefaultConfigPath()
		if err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := toml.NewEncoder(&buf)
	if err := enc.Encode(cfg); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, werr := tmp.Write(buf.Bytes())
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(name, 0o600)
	}
	if werr == nil {
		werr = os.Rename(name, path)
	}
	if werr != nil {
		_ = os.Remove(name)
	}
	return werr
}
