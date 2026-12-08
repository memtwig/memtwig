package cloud

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/memtwig/memtwig/internal/config"
	"github.com/memtwig/memtwig/internal/curator"
	"github.com/memtwig/memtwig/internal/embed"
	"github.com/memtwig/memtwig/internal/mcp"
	"github.com/memtwig/memtwig/internal/scope"
)

const (
	HeaderSessionID        = "Mcp-Session-Id"
	HeaderProtocolVersion  = "MCP-Protocol-Version"
	maxMCPBodyBytes        = 4 * 1024 * 1024
	defaultMCPSessionTTL   = 2 * time.Hour
	defaultMaxMCPSessions  = 4096
)

var ErrUnauthorized = errors.New("unauthorized")

// Principal is the authenticated cloud identity returned by Authenticator.
type Principal struct {
	TenantID string
	UserID   string
	ReadOnly bool
	Scopes   []string
}

// Authenticator validates an incoming HTTP request and resolves the tenant Principal.
type Authenticator interface {
	Authenticate(r *http.Request) (Principal, error)
}

// AuthenticatorFunc adapts a function to Authenticator.
type AuthenticatorFunc func(r *http.Request) (Principal, error)

func (f AuthenticatorFunc) Authenticate(r *http.Request) (Principal, error) {
	return f(r)
}

type mcpSession struct {
	id              string
	tenantID        string
	protocolVersion string
	createdAt       time.Time
	lastSeen        time.Time
}

// MCPHandlerConfig configures the Streamable HTTP /mcp endpoint for multi-tenant cloud traffic.
type MCPHandlerConfig struct {
	Tenants                      *TenantManager
	Auth                         Authenticator
	Store                        ControlPlaneStore // optional: trial-on-connect + storage_bytes tracking
	Version                      string
	ProtectedResourceMetadataURL string
	MaxTenantBytes               int64
	SessionTTL                   time.Duration
	MaxSessions                  int
	OnTenantMutated              func(ctx context.Context, tenantID string)
	Now                          func() time.Time
}

// MCPHandler implements Streamable HTTP MCP (/mcp) with per-tenant isolation, disk quota, and bounded session management.
type MCPHandler struct {
	tenants         *TenantManager
	auth            Authenticator
	store           ControlPlaneStore
	version         string
	resourceMetaURL string
	maxTenantBytes  int64
	sessionTTL      time.Duration
	maxSessions     int
	onTenantMutated func(ctx context.Context, tenantID string)
	now             func() time.Time

	mu       sync.Mutex
	sessions map[string]*mcpSession
}

func NewMCPHandler(cfg MCPHandlerConfig) (*MCPHandler, error) {
	if cfg.Tenants == nil {
		return nil, errors.New("Tenants is required")
	}
	if cfg.Auth == nil {
		return nil, errors.New("Auth is required")
	}
	ver := cfg.Version
	if ver == "" {
		ver = "cloud-dev"
	}
	maxBytes := cfg.MaxTenantBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxTenantBytes
	}
	sessTTL := cfg.SessionTTL
	if sessTTL <= 0 {
		sessTTL = defaultMCPSessionTTL
	}
	maxSess := cfg.MaxSessions
	if maxSess <= 0 {
		maxSess = defaultMaxMCPSessions
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &MCPHandler{
		tenants:         cfg.Tenants,
		auth:            cfg.Auth,
		store:           cfg.Store,
		version:         ver,
		resourceMetaURL: strings.TrimSpace(cfg.ProtectedResourceMetadataURL),
		maxTenantBytes:  maxBytes,
		sessionTTL:      sessTTL,
		maxSessions:     maxSess,
		onTenantMutated: cfg.OnTenantMutated,
		now:             nowFn,
		sessions:        make(map[string]*mcpSession),
	}, nil
}

func (h *MCPHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	principal, err := h.auth.Authenticate(r)
	if err != nil {
		h.writeUnauthorized(w)
		return
	}
	if err := ValidateTenantID(principal.TenantID); err != nil {
		h.writeJSONError(w, http.StatusForbidden, "invalid_tenant")
		return
	}

	// Start the 14-day trial on first chat connect if not yet started.
	if h.store != nil {
		_ = h.store.ActivateTrialIfPending(r.Context(), principal.TenantID, h.now().UTC())
	}

	switch r.Method {
	case http.MethodPost:
		h.handlePost(w, r, principal)
	case http.MethodDelete:
		h.handleDelete(w, r, principal)
	default:
		w.Header().Set("Allow", "POST, DELETE")
		h.writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
	}
}

func isWriteMCPTool(name string) bool {
	switch name {
	case "memory_write", "memory_propose", "memory_decide", "memory_proposal_decide":
		return true
	}
	return false
}

func isMutatingMCPTool(name string) bool {
	switch name {
	case "memory_write", "memory_delete", "memory_propose", "memory_decide", "memory_proposal_decide":
		return true
	}
	return false
}

func (h *MCPHandler) handlePost(w http.ResponseWriter, r *http.Request, p Principal) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxMCPBodyBytes+1))
	if err != nil {
		h.writeJSONError(w, http.StatusBadRequest, "failed_to_read_body")
		return
	}
	if len(body) > maxMCPBodyBytes {
		h.writeJSONError(w, http.StatusRequestEntityTooLarge, "request_body_too_large")
		return
	}

	var envelope struct {
		ID     json.RawMessage `json:"id,omitempty"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params,omitempty"`
	}
	_ = json.Unmarshal(body, &envelope)

	var toolName, searchQuery string
	if envelope.Method == "tools/call" {
		var toolParams struct {
			Name      string `json:"name"`
			Arguments struct {
				Query string `json:"query"`
			} `json:"arguments"`
		}
		if json.Unmarshal(envelope.Params, &toolParams) == nil {
			toolName = toolParams.Name
			searchQuery = toolParams.Arguments.Query
		}
	}

	sessionID := strings.TrimSpace(r.Header.Get(HeaderSessionID))
	protocolVersion := mcp.NegotiateProtocolVersion(r.Header.Get(HeaderProtocolVersion))

	if sessionID != "" {
		sess, ok := h.getSession(sessionID, p.TenantID)
		if !ok {
			h.writeJSONError(w, http.StatusNotFound, "session_not_found")
			return
		}
		protocolVersion = sess.protocolVersion
	}

	var respBytes []byte
	var isNotif bool
	var mutated bool
	var usedBytes int64
	var quotaExceeded bool

	// Embed the memory_search query before taking the tenant lock: a slow provider must not
	// hold the lock (Vera V3). Short timeout, BM25 fallback on failure.
	queryEmb := h.tenants.EmbeddingsConfig()
	var queryVec []float32
	var queryEmbedFailed bool
	if toolName == "memory_search" && strings.TrimSpace(searchQuery) != "" && queryEmb.Provider != "" && queryEmb.Provider != "none" {
		queryVec, queryEmbedFailed = h.embedQuery(r.Context(), p.TenantID, queryEmb, searchQuery)
	}

	err = h.tenants.WithTenant(r.Context(), p.TenantID, TenantOptions{ReadOnly: p.ReadOnly}, func(tc *TenantContext) error {
		if !p.ReadOnly && isWriteMCPTool(toolName) && h.maxTenantBytes > 0 {
			curBytes, bErr := TenantStorageBytes(tc.RootDir)
			if bErr != nil {
				// Fail closed: an unmeasurable tenant must not bypass the quota.
				return fmt.Errorf("measure tenant storage: %w", bErr)
			}
			if curBytes+int64(len(body)) > h.maxTenantBytes {
				// Pack loose git objects before refusing: history is part of the quota (R4).
				if ran, gcErr := compactTenantGit(r.Context(), tc.GitDir, tc.VaultDir); gcErr != nil {
					log.Printf("[cloud-mcp] tenant=%s git gc: %v", p.TenantID, gcErr)
				} else if ran {
					if curBytes, bErr = TenantStorageBytes(tc.RootDir); bErr != nil {
						return fmt.Errorf("measure tenant storage: %w", bErr)
					}
				}
			}
			if curBytes+int64(len(body)) > h.maxTenantBytes {
				quotaExceeded = true
				return nil
			}
		}

		srv := &mcp.Server{
			Cfg:            tc.Cfg,
			Store:          tc.Store,
			Cwd:            tc.RootDir,
			Version:        h.version,
			Profile:        mcp.ProfileCloud,
			ProfileSnippet: loadTenantProfileSnippet(tc),
		}
		if queryEmb.Provider != "" && queryEmb.Provider != "none" {
			srv.QueryEmbeddings = &queryEmb
			srv.QueryVector = queryVec
			srv.QueryEmbedFailed = queryEmbedFailed
		}
		var hErr error
		respBytes, isNotif, hErr = srv.HandleMessage(r.Context(), body)
		if hErr != nil {
			return hErr
		}
		if !isNotif && !p.ReadOnly && isMutatingMCPTool(toolName) {
			mutated = true
			if sz, bErr := TenantStorageBytes(tc.RootDir); bErr == nil {
				usedBytes = sz
			}
		}
		return nil
	})
	if err != nil {
		log.Printf("[cloud-mcp] tenant=%s internal error: %v", p.TenantID, err)
		h.writeJSONError(w, http.StatusInternalServerError, "internal_error")
		return
	}

	if quotaExceeded {
		errResp, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      envelope.ID,
			"result": map[string]any{
				"isError": true,
				"content": []map[string]string{
					{"type": "text", "text": fmt.Sprintf("tenant storage quota exceeded (limit %d bytes)", h.maxTenantBytes)},
				},
			},
		})
		w.Header().Set(HeaderProtocolVersion, protocolVersion)
		if sessionID != "" {
			w.Header().Set(HeaderSessionID, sessionID)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(errResp)
		return
	}

	if envelope.Method == "initialize" && !isNotif {
		var initResp struct {
			Result struct {
				ProtocolVersion string `json:"protocolVersion"`
			} `json:"result"`
		}
		if json.Unmarshal(respBytes, &initResp) == nil && initResp.Result.ProtocolVersion != "" {
			protocolVersion = initResp.Result.ProtocolVersion
		}
		if sessionID == "" {
			sessionID = h.createSession(p.TenantID, protocolVersion)
		}
	}

	if mutated {
		if h.store != nil {
			_ = h.store.UpdateTenantStorageBytes(r.Context(), p.TenantID, usedBytes, h.now().UTC())
		}
		if h.onTenantMutated != nil {
			h.onTenantMutated(r.Context(), p.TenantID)
		}
	}

	w.Header().Set(HeaderProtocolVersion, protocolVersion)
	if sessionID != "" {
		w.Header().Set(HeaderSessionID, sessionID)
	}
	if isNotif {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(respBytes)
}

func (h *MCPHandler) handleDelete(w http.ResponseWriter, r *http.Request, p Principal) {
	sessionID := strings.TrimSpace(r.Header.Get(HeaderSessionID))
	if sessionID == "" {
		h.writeJSONError(w, http.StatusBadRequest, "Mcp-Session-Id header is required")
		return
	}
	if !h.deleteSession(sessionID, p.TenantID) {
		h.writeJSONError(w, http.StatusNotFound, "session_not_found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *MCPHandler) createSession(tenantID, protocolVersion string) string {
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	id := hex.EncodeToString(raw[:])
	now := h.now().UTC()

	h.mu.Lock()
	h.pruneSessionsLocked(now)
	h.sessions[id] = &mcpSession{
		id:              id,
		tenantID:        tenantID,
		protocolVersion: protocolVersion,
		createdAt:       now,
		lastSeen:        now,
	}
	h.mu.Unlock()
	return id
}

func (h *MCPHandler) pruneSessionsLocked(now time.Time) {
	for id, s := range h.sessions {
		if now.Sub(s.lastSeen) > h.sessionTTL {
			delete(h.sessions, id)
		}
	}
	for len(h.sessions) >= h.maxSessions {
		var oldestID string
		var oldestTime time.Time
		for id, s := range h.sessions {
			if oldestID == "" || s.lastSeen.Before(oldestTime) {
				oldestID = id
				oldestTime = s.lastSeen
			}
		}
		if oldestID == "" {
			break
		}
		delete(h.sessions, oldestID)
	}
}

func (h *MCPHandler) getSession(id, tenantID string) (*mcpSession, bool) {
	now := h.now().UTC()
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.sessions[id]
	if !ok || s.tenantID != tenantID {
		return nil, false
	}
	if now.Sub(s.lastSeen) > h.sessionTTL {
		delete(h.sessions, id)
		return nil, false
	}
	s.lastSeen = now
	copySess := *s
	return &copySess, true
}

func (h *MCPHandler) deleteSession(id, tenantID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.sessions[id]
	if !ok || s.tenantID != tenantID {
		return false
	}
	delete(h.sessions, id)
	return true
}

func (h *MCPHandler) writeUnauthorized(w http.ResponseWriter) {
	if h.resourceMetaURL != "" {
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer resource_metadata="%s"`, h.resourceMetaURL))
	} else {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	h.writeJSONError(w, http.StatusUnauthorized, "unauthorized")
}

func (h *MCPHandler) writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

const queryEmbedTimeout = 3 * time.Second

// embedQuery embeds one search query with the cloud provider, bounded by queryEmbedTimeout.
// Provider errors are logged server-side only.
func (h *MCPHandler) embedQuery(ctx context.Context, tenantID string, cfg config.EmbeddingsConfig, query string) ([]float32, bool) {
	ctx, cancel := context.WithTimeout(ctx, queryEmbedTimeout)
	defer cancel()
	vecs, err := embed.New(cfg).Embed(ctx, []string{query})
	if err != nil || len(vecs) != 1 || len(vecs[0]) == 0 {
		log.Printf("[cloud-mcp] tenant=%s query embedding failed: %v", tenantID, err)
		return nil, true
	}
	return vecs[0], false
}

// loadTenantProfileSnippet reads persona/profile.md (fallback SOUL.md) for the tenant,
// checking scope path access and bounding to mcp.MaxProfileSnippetBytes.
func loadTenantProfileSnippet(tc *TenantContext) string {
	if tc == nil || tc.Cfg == nil {
		return ""
	}
	active := scope.Resolve(tc.Cfg, tc.RootDir, "")
	for _, relPath := range []string{curator.ProfileRelPath, curator.ProfileFallbackRelPath} {
		for _, av := range active {
			if !av.AllowsPath(relPath) {
				continue
			}
			root := config.ExpandHome(av.Config.Path)
			abs := filepath.Join(root, filepath.FromSlash(relPath))
			info, err := os.Lstat(abs)
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			data, err := os.ReadFile(abs)
			if err != nil {
				continue
			}
			s := strings.TrimSpace(string(data))
			if len(s) > mcp.MaxProfileSnippetBytes {
				i := mcp.MaxProfileSnippetBytes
				for i > 0 && !utf8.RuneStart(s[i]) {
					i--
				}
				s = strings.TrimSpace(s[:i])
			}
			return s
		}
	}
	return ""
}
