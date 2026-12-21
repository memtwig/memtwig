package embed

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/memtwig/memtwig/internal/config"
)

// Provider embeds texts symmetrically (document and query share one format).
type Provider interface {
	Name() string
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}

func New(cfg config.EmbeddingsConfig) Provider {
	const defaultOllamaEndpoint = "http://127.0.0.1:11434/api/embeddings"
	switch strings.ToLower(strings.TrimSpace(cfg.Provider)) {
	case "", "none":
		return noneProvider{}
	case "ollama":
		ep := cfg.Endpoint
		if ep == "" {
			ep = defaultOllamaEndpoint
		}
		model := cfg.Model
		if model == "" {
			model = "bge-m3"
		}
		return &ollamaProvider{
			endpoint:   ep,
			model:      model,
			dimensions: cfg.Dimensions,
			client:     &http.Client{Timeout: time.Duration(cfg.TimeoutMS) * time.Millisecond},
		}
	case "openai":
		ep := cfg.Endpoint
		if ep == "" || ep == defaultOllamaEndpoint {
			ep = "https://api.openai.com/v1/embeddings"
		}
		keyEnv := cfg.APIKeyEnv
		if keyEnv == "" {
			keyEnv = "OPENAI_API_KEY"
		}
		model := cfg.Model
		if model == "" || (cfg.Endpoint == defaultOllamaEndpoint && model == "bge-m3") {
			model = "text-embedding-3-small"
		}
		return &openaiProvider{
			name:       "openai",
			endpoint:   ep,
			model:      model,
			apiKey:     os.Getenv(keyEnv),
			dimensions: cfg.Dimensions,
			client:     &http.Client{Timeout: time.Duration(cfg.TimeoutMS) * time.Millisecond},
		}
	case "openrouter":
		ep := cfg.Endpoint
		if ep == "" || ep == defaultOllamaEndpoint {
			ep = "https://openrouter.ai/api/v1/embeddings"
		}
		keyEnv := cfg.APIKeyEnv
		if keyEnv == "" {
			keyEnv = "OPENROUTER_API_KEY"
		}
		model := cfg.Model
		if model == "" || (cfg.Endpoint == defaultOllamaEndpoint && model == "bge-m3") {
			model = "baai/bge-m3"
		}
		return &openaiProvider{
			name:       "openrouter",
			endpoint:   ep,
			model:      model,
			apiKey:     os.Getenv(keyEnv),
			dimensions: cfg.Dimensions,
			client:     &http.Client{Timeout: time.Duration(cfg.TimeoutMS) * time.Millisecond},
		}
	case "deepinfra":
		ep := cfg.Endpoint
		if ep == "" || ep == defaultOllamaEndpoint {
			ep = "https://api.deepinfra.com/v1/openai/embeddings"
		}
		keyEnv := cfg.APIKeyEnv
		if keyEnv == "" {
			keyEnv = "DEEPINFRA_API_KEY"
		}
		model := cfg.Model
		if model == "" || (cfg.Endpoint == defaultOllamaEndpoint && model == "bge-m3") {
			model = "BAAI/bge-m3"
		}
		return &openaiProvider{
			name:       "deepinfra",
			endpoint:   ep,
			model:      model,
			apiKey:     os.Getenv(keyEnv),
			dimensions: cfg.Dimensions,
			client:     &http.Client{Timeout: time.Duration(cfg.TimeoutMS) * time.Millisecond},
		}
	case "cloudflare":
		keyEnv := cfg.APIKeyEnv
		if keyEnv == "" {
			keyEnv = "CLOUDFLARE_API_TOKEN"
		}
		ep := cfg.Endpoint
		if ep == defaultOllamaEndpoint {
			ep = ""
		}
		model := cfg.Model
		if cfg.Endpoint == defaultOllamaEndpoint && model == "bge-m3" {
			model = ""
		}
		if ep == "" && cfg.AccountID != "" {
			if model == "" {
				model = "@cf/qwen/qwen3-embedding-0.6b"
			}
			ep = fmt.Sprintf("https://api.cloudflare.com/client/v4/accounts/%s/ai/run/%s", cfg.AccountID, model)
		}
		if model == "" {
			model = ep
		}
		return &cloudflareProvider{
			endpoint:   ep,
			apiKey:     os.Getenv(keyEnv),
			client:     &http.Client{Timeout: time.Duration(cfg.TimeoutMS) * time.Millisecond},
			family:     cloudflareFamily(model),
			dimensions: cfg.Dimensions,
			mrl:        supportsMRL(model),
		}
	case "stub":
		// Deterministic offline embedder for staging/tests only (cloud refuses it on
		// production hosts).
		return stubProvider{}
	default:
		return noneProvider{}
	}
}

type noneProvider struct{}

func (noneProvider) Name() string { return "none" }
func (noneProvider) Embed(context.Context, []string) ([][]float32, error) {
	return nil, errors.New("embeddings provider disabled")
}

type ollamaProvider struct {
	endpoint   string
	model      string
	dimensions int
	client     *http.Client

	mu     sync.Mutex
	legacy bool // resolved: server only speaks the deprecated /api/embeddings
}

// OllamaBatchSize caps texts per batched /api/embed request.
const OllamaBatchSize = 64

func (p *ollamaProvider) Name() string { return "ollama" }

// ollamaEndpoints returns (batch /api/embed URL, legacy /api/embeddings URL, legacyExplicit).
func (p *ollamaProvider) ollamaEndpoints() (string, string, bool) {
	ep := strings.TrimRight(strings.TrimSpace(p.endpoint), "/")
	if ep == "" {
		ep = "http://127.0.0.1:11434"
	}
	switch {
	case strings.HasSuffix(ep, "/api/embeddings"):
		base := strings.TrimSuffix(ep, "/api/embeddings")
		return base + "/api/embed", ep, true
	case strings.HasSuffix(ep, "/api/embed"):
		base := strings.TrimSuffix(ep, "/api/embed")
		return ep, base + "/api/embeddings", false
	default:
		return ep + "/api/embed", ep + "/api/embeddings", false
	}
}

// Embed uses the batched POST /api/embed endpoint. When the configured endpoint is
// the deprecated /api/embeddings and the server does not know /api/embed (404/405,
// Ollama < 0.3), it falls back to sequential legacy calls and remembers that.
func (p *ollamaProvider) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	batchURL, legacyURL, legacyExplicit := p.ollamaEndpoints()
	p.mu.Lock()
	legacy := p.legacy
	p.mu.Unlock()
	if legacy {
		return p.embedLegacy(ctx, legacyURL, texts)
	}
	out := make([][]float32, 0, len(texts))
	for start := 0; start < len(texts); start += OllamaBatchSize {
		end := min(start+OllamaBatchSize, len(texts))
		vecs, status, err := p.embedBatch(ctx, batchURL, texts[start:end])
		if err != nil {
			if start == 0 && legacyExplicit && (status == http.StatusNotFound || status == http.StatusMethodNotAllowed) {
				p.mu.Lock()
				p.legacy = true
				p.mu.Unlock()
				return p.embedLegacy(ctx, legacyURL, texts)
			}
			return nil, err
		}
		out = append(out, vecs...)
	}
	return out, nil
}

func (p *ollamaProvider) embedBatch(ctx context.Context, url string, texts []string) ([][]float32, int, error) {
	body := map[string]any{"model": p.model, "input": texts}
	if p.dimensions > 0 && supportsMRL(p.model) {
		body["dimensions"] = p.dimensions
	}
	payload, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, resp.StatusCode, fmt.Errorf("ollama HTTP %d: %s", resp.StatusCode, string(raw))
	}
	var res struct {
		Embeddings [][]float32 `json:"embeddings"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, resp.StatusCode, err
	}
	if len(res.Embeddings) != len(texts) {
		return nil, resp.StatusCode, fmt.Errorf("ollama returned %d embeddings for %d inputs", len(res.Embeddings), len(texts))
	}
	out := make([][]float32, len(texts))
	for i, v := range res.Embeddings {
		out[i] = Normalize(truncateMRL(v, p.dimensions, p.model))
	}
	return out, resp.StatusCode, nil
}

func (p *ollamaProvider) embedLegacy(ctx context.Context, url string, texts []string) ([][]float32, error) {
	out := make([][]float32, 0, len(texts))
	for _, t := range texts {
		payload, _ := json.Marshal(map[string]string{"model": p.model, "prompt": t})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := p.client.Do(req)
		if err != nil {
			return nil, err
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode >= 300 {
			return nil, fmt.Errorf("ollama HTTP %d: %s", resp.StatusCode, string(body))
		}
		var res struct {
			Embedding []float32 `json:"embedding"`
		}
		if err := json.Unmarshal(body, &res); err != nil {
			return nil, err
		}
		out = append(out, Normalize(truncateMRL(res.Embedding, p.dimensions, p.model)))
	}
	return out, nil
}

type openaiProvider struct {
	name       string
	endpoint   string
	model      string
	apiKey     string
	dimensions int
	client     *http.Client
}

func (p *openaiProvider) Name() string {
	if p.name != "" {
		return p.name
	}
	return "openai"
}

func (p *openaiProvider) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if p.apiKey == "" {
		return nil, fmt.Errorf("missing API key for %s embeddings", p.Name())
	}
	bodyMap := map[string]any{"model": p.model, "input": texts}
	// Pass Matryoshka dimensions parameter when requested for MRL-capable models.
	if p.dimensions > 0 && supportsMRL(p.model) {
		bodyMap["dimensions"] = p.dimensions
	}
	payload, _ := json.Marshal(bodyMap)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+p.apiKey)
	req.Header.Set("Content-Type", "application/json")
	if p.name == "openrouter" {
		req.Header.Set("HTTP-Referer", "https://memtwig.com")
		req.Header.Set("X-Title", "memtwig")
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, err
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("openai HTTP %d: %s", resp.StatusCode, string(body))
	}
	var res struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		return nil, err
	}
	if res.Error != nil && res.Error.Message != "" {
		return nil, fmt.Errorf("%s error: %s", p.Name(), res.Error.Message)
	}
	if len(res.Data) != len(texts) {
		return nil, fmt.Errorf("%s returned %d embeddings for %d inputs", p.Name(), len(res.Data), len(texts))
	}
	out := make([][]float32, len(texts))
	hasIdx := false
	for _, d := range res.Data {
		if d.Index != 0 {
			hasIdx = true
			break
		}
	}
	for i, d := range res.Data {
		slot := i
		if hasIdx && d.Index >= 0 && d.Index < len(texts) {
			slot = d.Index
		}
		vec := d.Embedding
		if p.dimensions > 0 && supportsMRL(p.model) && len(vec) > p.dimensions {
			vec = truncateMRL(vec, p.dimensions, p.model)
		}
		out[slot] = Normalize(vec)
	}
	return out, nil
}

type cloudflareProvider struct {
	endpoint   string
	apiKey     string
	client     *http.Client
	family     string // "qwen3" | "gemma" | "" (bge-m3 style {"text": [...]})
	dimensions int
	mrl        bool
}

// CloudflareQwenBatch is the documented maxItems of @cf/qwen/qwen3-embedding-0.6b.
const CloudflareQwenBatch = 32

// QueryInstruction is the retrieval instruction used for instruction-aware query embedding.
const QueryInstruction = "Given a search query, retrieve the personal memory notes that answer it"

func cloudflareFamily(model string) string {
	m := strings.ToLower(model)
	switch {
	case strings.Contains(m, "qwen3-embedding"):
		return "qwen3"
	case strings.Contains(m, "embeddinggemma"):
		return "gemma"
	}
	return ""
}

func (p *cloudflareProvider) Name() string { return "cloudflare" }

func (p *cloudflareProvider) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	switch p.family {
	case "qwen3":
		return p.batched(ctx, texts, func(b []string) map[string]any { return map[string]any{"documents": b} })
	case "gemma":
		return p.batched(ctx, texts, func(b []string) map[string]any { return map[string]any{"text": b} })
	}
	return p.batched(ctx, texts, func(b []string) map[string]any { return map[string]any{"text": b} })
}

// EmbedDocuments embeds notes with the model's native document format.
func (p *cloudflareProvider) EmbedDocuments(ctx context.Context, docs []EmbedDoc) ([][]float32, error) {
	texts := make([]string, len(docs))
	for i, d := range docs {
		switch p.family {
		case "gemma":
			title := strings.TrimSpace(d.Title)
			if title == "" {
				title = "none"
			}
			texts[i] = "title: " + title + " | text: " + d.Text
		default:
			texts[i] = d.Text
		}
	}
	return p.Embed(ctx, texts)
}

// EmbedQuery embeds a search query with the model's native query prompt.
func (p *cloudflareProvider) EmbedQuery(ctx context.Context, query string) ([]float32, error) {
	var vecs [][]float32
	var err error
	switch p.family {
	case "qwen3":
		vecs, err = p.batched(ctx, []string{query}, func(b []string) map[string]any {
			return map[string]any{"queries": b, "instruction": QueryInstruction}
		})
	case "gemma":
		vecs, err = p.batched(ctx, []string{"task: search result | query: " + query}, func(b []string) map[string]any { return map[string]any{"text": b} })
	default:
		vecs, err = p.Embed(ctx, []string{query})
	}
	if err != nil {
		return nil, err
	}
	if len(vecs) != 1 {
		return nil, errors.New("cloudflare: empty query embedding")
	}
	return vecs[0], nil
}

func (p *cloudflareProvider) batched(ctx context.Context, texts []string, mk func([]string) map[string]any) ([][]float32, error) {
	if p.apiKey == "" || p.endpoint == "" {
		return nil, errors.New("missing Cloudflare API token or endpoint")
	}
	size := len(texts)
	if p.family == "qwen3" && size > CloudflareQwenBatch {
		size = CloudflareQwenBatch
	}
	if size == 0 {
		return nil, nil
	}
	out := make([][]float32, 0, len(texts))
	for start := 0; start < len(texts); start += size {
		end := min(start+size, len(texts))
		body := mk(texts[start:end])
		if p.family != "" && p.mrl && p.dimensions > 0 {
			body["dimensions"] = p.dimensions
		}
		if p.family == "gemma" {
			body["encoding_format"] = "base64"
		}
		vecs, err := p.post(ctx, body)
		if err != nil {
			return nil, err
		}
		if len(vecs) != end-start {
			return nil, fmt.Errorf("cloudflare returned %d embeddings for %d inputs", len(vecs), end-start)
		}
		out = append(out, vecs...)
	}
	return out, nil
}

func (p *cloudflareProvider) post(ctx context.Context, body map[string]any) ([][]float32, error) {
	payload, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+p.apiKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("cloudflare HTTP %d: %s", resp.StatusCode, string(raw))
	}
	var res struct {
		Result struct {
			Data []json.RawMessage `json:"data"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	out := make([][]float32, 0, len(res.Result.Data))
	for _, item := range res.Result.Data {
		v, err := decodeEmbeddingItem(item)
		if err != nil {
			return nil, err
		}
		if p.mrl {
			v = truncateMRL(v, p.dimensions, "mrl")
		}
		out = append(out, Normalize(v))
	}
	return out, nil
}

// decodeEmbeddingItem accepts a JSON float array, a base64 string of little-endian
// float32s (encoding_format: "base64"), or an object {"embedding": ...}.
func decodeEmbeddingItem(item json.RawMessage) ([]float32, error) {
	var arr []float32
	if err := json.Unmarshal(item, &arr); err == nil {
		return arr, nil
	}
	var b64 string
	if err := json.Unmarshal(item, &b64); err == nil {
		return DecodeBase64Float32(b64)
	}
	var obj struct {
		Embedding json.RawMessage `json:"embedding"`
	}
	if err := json.Unmarshal(item, &obj); err == nil && len(obj.Embedding) > 0 {
		return decodeEmbeddingItem(obj.Embedding)
	}
	return nil, errors.New("unrecognized embedding encoding")
}

// DecodeBase64Float32 decodes a base64 little-endian float32 vector.
func DecodeBase64Float32(s string) ([]float32, error) {
	raw, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, err
	}
	if len(raw)%4 != 0 {
		return nil, errors.New("base64 embedding length not a multiple of 4")
	}
	out := make([]float32, len(raw)/4)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[i*4:]))
	}
	return out, nil
}

func Normalize(v []float32) []float32 {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	norm := float32(math.Sqrt(sum))
	if norm == 0 {
		norm = 1
	}
	out := make([]float32, len(v))
	for i, x := range v {
		out[i] = x / norm
	}
	return out
}

// Cosine computes dot product assuming both vectors are L2-normalized.
func Cosine(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
	}
	return dot
}
