// Package rerank is memtwig's optional, pure-Go cross-encoder reranking client.
//
// The default and recommended model is Qwen/Qwen3-Reranker-0.6B (Apache 2.0,
// multilingual IT+EN+code, ~$0.010/M input tokens on DeepInfra). Supported wire
// formats:
//
//   - "deepinfra": DeepInfra inference API, POST {endpoint}/{model} with
//     {"queries":[q],"documents":[...]} -> {"scores":[...]}.
//   - "jina" / "openai_compat": the Jina/Cohere-style /v1/rerank contract,
//     {"model","query","documents","top_n"} -> {"results":[{"index","relevance_score"}]},
//     also served by vLLM, TEI, Infinity and llama.cpp rerank endpoints.
//
// Monolingual rerankers are refused: Cloudflare Workers AI @cf/baai/bge-reranker-base
// (and every bge-reranker-base/-large v1 checkpoint) is trained on EN+ZH only and
// silently degrades Italian recall, so New returns ErrMonolingualModel for them.
//
// Every failure (missing key, HTTP error, timeout, malformed body) is returned as an
// error: callers keep the original ranking and surface a warning, never failing search.
package rerank

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/memtwig/memtwig/internal/config"
)

// Reranker scores documents against a query. Scores are aligned with docs (one per
// document, higher is more relevant) and need not be calibrated.
type Reranker interface {
	Rerank(ctx context.Context, query string, docs []string) ([]float64, error)
	Name() string
}

// Provider names accepted in config.RerankerConfig.Provider.
const (
	ProviderNone         = "none"
	ProviderDeepInfra    = "deepinfra"
	ProviderJina         = "jina"
	ProviderOpenAICompat = "openai_compat"
)

// Default endpoints per provider.
const (
	DefaultDeepInfraEndpoint = "https://api.deepinfra.com/v1/inference"
	DefaultJinaEndpoint      = "https://api.jina.ai/v1/rerank"
	DefaultJinaModel         = "jina-reranker-v2-base-multilingual"
)

var (
	// ErrMonolingualModel guards against EN+ZH-only rerankers (bge-reranker-base v1).
	ErrMonolingualModel = errors.New("reranker model is EN+ZH only (bge-reranker-base): it degrades Italian recall; use Qwen/Qwen3-Reranker-0.6B or jina-reranker-v2-base-multilingual")
	// ErrMissingAPIKey means the configured api_key_env is unset.
	ErrMissingAPIKey = errors.New("reranker api key env is not set")
)

// maxBodyBytes caps a provider response.
const maxBodyBytes = 4 << 20

// IsMonolingualModel reports whether model is a known EN+ZH-only reranker.
func IsMonolingualModel(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	if !strings.Contains(m, "bge-reranker") {
		return false
	}
	// bge-reranker-v2-m3 / v2-gemma are multilingual; v1 base/large are EN+ZH only.
	if strings.Contains(m, "v2") {
		return false
	}
	return strings.Contains(m, "bge-reranker-base") || strings.Contains(m, "bge-reranker-large")
}

// New builds the reranker described by cfg. It returns (nil, nil) when the provider
// is empty/"none", and an error for unknown providers, monolingual models or a
// missing API key.
func New(cfg config.RerankerConfig) (Reranker, error) {
	if !cfg.Enabled() {
		return nil, nil
	}
	provider := strings.ToLower(strings.TrimSpace(cfg.Provider))
	model := cfg.EffectiveModel()
	if provider == ProviderJina && strings.TrimSpace(cfg.Model) == "" {
		model = DefaultJinaModel
	}
	if IsMonolingualModel(model) {
		return nil, ErrMonolingualModel
	}
	keyEnv := strings.TrimSpace(cfg.APIKeyEnv)
	if keyEnv == "" {
		switch provider {
		case ProviderDeepInfra:
			keyEnv = "DEEPINFRA_API_KEY"
		case ProviderJina:
			keyEnv = "JINA_API_KEY"
		}
	}
	key := ""
	if keyEnv != "" {
		key = strings.TrimSpace(os.Getenv(keyEnv))
	}
	endpoint := strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")
	client := &http.Client{Timeout: time.Duration(cfg.EffectiveTimeoutMS()) * time.Millisecond}
	switch provider {
	case ProviderDeepInfra:
		if key == "" {
			return nil, fmt.Errorf("%w (%s)", ErrMissingAPIKey, keyEnv)
		}
		if endpoint == "" {
			endpoint = DefaultDeepInfraEndpoint
		}
		return &deepInfra{endpoint: endpoint, model: model, key: key, client: client}, nil
	case ProviderJina, ProviderOpenAICompat:
		if provider == ProviderJina && key == "" {
			return nil, fmt.Errorf("%w (%s)", ErrMissingAPIKey, keyEnv)
		}
		if endpoint == "" {
			if provider != ProviderJina {
				return nil, errors.New("reranker provider openai_compat requires an endpoint (e.g. http://127.0.0.1:8000/v1/rerank)")
			}
			endpoint = DefaultJinaEndpoint
		}
		return &compat{name: provider, endpoint: endpoint, model: model, key: key, client: client}, nil
	default:
		return nil, fmt.Errorf("unknown reranker provider %q (want none|deepinfra|jina|openai_compat)", cfg.Provider)
	}
}

type deepInfra struct {
	endpoint, model, key string
	client               *http.Client
}

func (d *deepInfra) Name() string { return ProviderDeepInfra + ":" + d.model }

func (d *deepInfra) Rerank(ctx context.Context, query string, docs []string) ([]float64, error) {
	if len(docs) == 0 {
		return nil, nil
	}
	body := map[string]any{"queries": []string{query}, "documents": docs}
	var out struct {
		Scores  []float64       `json:"scores"`
		Results []compatResult  `json:"results"`
		Data    []compatResult  `json:"data"`
		Error   json.RawMessage `json:"error"`
	}
	if err := postJSON(ctx, d.client, d.endpoint+"/"+d.model, d.key, body, &out); err != nil {
		return nil, err
	}
	if len(out.Scores) > 0 {
		if len(out.Scores) != len(docs) {
			return nil, fmt.Errorf("deepinfra rerank: %d scores for %d documents", len(out.Scores), len(docs))
		}
		return out.Scores, nil
	}
	res := out.Results
	if len(res) == 0 {
		res = out.Data
	}
	return alignResults(res, len(docs))
}

type compat struct {
	name, endpoint, model, key string
	client                     *http.Client
}

func (c *compat) Name() string { return c.name + ":" + c.model }

type compatResult struct {
	Index          int      `json:"index"`
	RelevanceScore *float64 `json:"relevance_score"`
	Score          *float64 `json:"score"`
}

func (c *compat) Rerank(ctx context.Context, query string, docs []string) ([]float64, error) {
	if len(docs) == 0 {
		return nil, nil
	}
	body := map[string]any{"model": c.model, "query": query, "documents": docs, "top_n": len(docs), "return_documents": false}
	var out struct {
		Results []compatResult `json:"results"`
		Data    []compatResult `json:"data"`
	}
	if err := postJSON(ctx, c.client, c.endpoint, c.key, body, &out); err != nil {
		return nil, err
	}
	res := out.Results
	if len(res) == 0 {
		res = out.Data
	}
	return alignResults(res, len(docs))
}

// alignResults maps index/score pairs back onto document order. Documents the
// provider omitted get the minimum returned score.
func alignResults(res []compatResult, n int) ([]float64, error) {
	if len(res) == 0 {
		return nil, errors.New("rerank: empty response")
	}
	scores := make([]float64, n)
	seen := make([]bool, n)
	minScore := 0.0
	first := true
	for _, r := range res {
		if r.Index < 0 || r.Index >= n {
			return nil, fmt.Errorf("rerank: result index %d out of range", r.Index)
		}
		var v float64
		switch {
		case r.RelevanceScore != nil:
			v = *r.RelevanceScore
		case r.Score != nil:
			v = *r.Score
		default:
			return nil, errors.New("rerank: result without score")
		}
		scores[r.Index], seen[r.Index] = v, true
		if first || v < minScore {
			minScore, first = v, false
		}
	}
	for i := range scores {
		if !seen[i] {
			scores[i] = minScore
		}
	}
	return scores, nil
}

func postJSON(ctx context.Context, client *http.Client, url, key string, body any, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("rerank request failed: %w", scrubErr(err, url))
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return fmt.Errorf("rerank read failed: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("rerank http %d", resp.StatusCode)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("rerank decode failed: %w", err)
	}
	return nil
}

// scrubErr hides the endpoint URL (may embed account ids) from surfaced errors.
func scrubErr(err error, url string) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "Client.Timeout") {
		return errors.New("timeout")
	}
	return errors.New(strings.ReplaceAll(err.Error(), url, "<endpoint>"))
}

// Normalize maps raw reranker scores to [0,1]. Scores already in [0,1] (probabilities,
// Qwen3/Jina relevance) are kept as-is so calibration survives; anything else (logits)
// goes through a logistic squash.
func Normalize(scores []float64) []float64 {
	out := make([]float64, len(scores))
	const eps = 1e-5
	inUnit := true
	for _, s := range scores {
		if s < -eps || s > 1+eps {
			inUnit = false
			break
		}
	}
	for i, s := range scores {
		if inUnit {
			if s < 0 {
				s = 0
			} else if s > 1 {
				s = 1
			}
			out[i] = s
		} else {
			out[i] = 1 / (1 + math.Exp(-s))
		}
	}
	return out
}
