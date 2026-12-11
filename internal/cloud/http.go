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
	"net/url"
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
	HeaderSessionID       = "Mcp-Session-Id"
	HeaderProtocolVersion = "MCP-Protocol-Version"
	maxMCPBodyBytes       = 4 * 1024 * 1024
	defaultMCPSessionTTL  = 2 * time.Hour
	defaultMaxMCPSessions = 4096
	maxSessionIDLen       = 128

	// ScopeRead / ScopeWrite are the OAuth scopes guarding /mcp.
	ScopeRead  = "mcp:read"
	ScopeWrite = "mcp:write"
)

var ErrUnauthorized = errors.New("unauthorized")

// DefaultMCPAllowedOriginHosts are the browser origins allowed to call /mcp (DNS rebinding
// protection). Requests without an Origin header (server-to-server connectors) are allowed.
var DefaultMCPAllowedOriginHosts = []string{
	"app.memtwig.com",
	"mcp.memtwig.com",
	"claude.ai",
	"claude.com",
	"chatgpt.com",
	"chat.openai.com",
	"gemini.google.com",
	"agent.meta.ai",
	"localhost",
	"127.0.0.1",
}

// Principal is the authenticated cloud identity returned by Authenticator.
type Principal struct {
	TenantID string
	UserID   string
	// ReadOnly is true when the principal may not write (missing mcp:write scope or a
	// read-only subscription state).
	ReadOnly bool
	// ScopeReadOnly is true when the access token itself lacks mcp:write: write tools then
	// get 403 insufficient_scope (step-up) instead of a tool-level error.
	ScopeReadOnly bool
	Scopes        []string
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

// mcpSession is advisory only: the bearer JWT is the real session boundary, so unknown or
// expired Mcp-Session-Id values are accepted transparently (redeploys, idle clients).
type mcpSession struct {
	id              string
	tenantID        string
	protocolVersion string
	clientUI        bool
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
	// AppBaseURL is the portal base used for note URLs (default https://app.memtwig.com).
	AppBaseURL string
	// AllowedOriginHosts overrides DefaultMCPAllowedOriginHosts for the Origin check.
	AllowedOriginHosts []string
	// QueryEmbedTimeout is the speculative wait for the query embedding before falling back
	// to BM25 (default 800ms); the embedding keeps running in background to warm the cache.
	QueryEmbedTimeout time.Duration
	// QueryEmbedder overrides the embedding call (tests); default embed.New(cfg).Embed.
	QueryEmbedder func(ctx context.Context, cfg config.EmbeddingsConfig, text string) ([]float32, error)
}

// MCPHandler implements Streamable HTTP MCP (/mcp) with per-tenant isolation, disk quota,
// stateless session handling and a split read/write tenant pool.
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
	appBaseURL      string
	allowedOrigins  map[string]bool
	embedTimeout    time.Duration
	embedder        func(ctx context.Context, cfg config.EmbeddingsConfig, text string) ([]float32, error)
	embedCache      *queryEmbedCache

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
	hosts := cfg.AllowedOriginHosts
	if len(hosts) == 0 {
		hosts = DefaultMCPAllowedOriginHosts
	}
	origins := make(map[string]bool, len(hosts))
	for _, hst := range hosts {
		if hst = strings.ToLower(strings.TrimSpace(hst)); hst != "" {
			origins[hst] = true
		}
	}
	embedTimeout := cfg.QueryEmbedTimeout
	if embedTimeout <= 0 {
		embedTimeout = defaultQueryEmbedTimeout
	}
	embedder := cfg.QueryEmbedder
	if embedder == nil {
		embedder = func(ctx context.Context, ec config.EmbeddingsConfig, text string) ([]float32, error) {
			vecs, err := embed.New(ec).Embed(ctx, []string{text})
			if err != nil {
				return nil, err
			}
			if len(vecs) != 1 || len(vecs[0]) == 0 {
				return nil, errors.New("empty embedding")
			}
			return vecs[0], nil
		}
	}
	base := strings.TrimRight(strings.TrimSpace(cfg.AppBaseURL), "/")
	if base == "" {
		base = mcp.DefaultCloudBaseURL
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
		appBaseURL:      base,
		allowedOrigins:  origins,
		embedTimeout:    embedTimeout,
		embedder:        embedder,
		embedCache:      newQueryEmbedCache(defaultEmbedCacheSize, defaultEmbedCacheTTL, nowFn),
		sessions:        make(map[string]*mcpSession),
	}, nil
}

func (h *MCPHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !h.originAllowed(r.Header.Get("Origin")) {
		h.writeJSONError(w, http.StatusForbidden, "origin_not_allowed")
		return
	}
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

// originAllowed permits requests without Origin and browser origins on the allowlist
// (any port for localhost/127.0.0.1).
func (h *MCPHandler) originAllowed(origin string) bool {
	origin = strings.TrimSpace(origin)
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if !h.allowedOrigins[host] {
		return false
	}
	if u.Scheme == "http" && host != "localhost" && host != "127.0.0.1" {
		return false
	}
	return true
}

// isWriteMCPTool reports tools that can grow tenant storage (quota checked before running).
func isWriteMCPTool(name string) bool {
	switch name {
	case "memory_write", "memory_propose", "memory_decide", "memory_proposal_decide", "remember", "memory_episode_add", "memory_episode_compress":
		return true
	}
	return false
}

// isMutatingMCPTool reports tools that change the vault (scope-checked, trigger OnTenantMutated).
// The bare episode name is mutating fail-closed: without args the action is unknown.
func isMutatingMCPTool(name string) bool {
	switch name {
	case "memory_write", "memory_delete", "memory_propose", "memory_decide", "memory_proposal_decide",
		"remember", "forget", "episode", "memory_episode_add", "memory_episode_compress", "memory_episode_forget":
		return true
	}
	return false
}

// mcpToolAction extracts the lowercased action argument of an episode call.
func mcpToolAction(args map[string]any) string {
	if args == nil {
		return ""
	}
	if v, ok := args["action"].(string); ok {
		return strings.ToLower(strings.TrimSpace(v))
	}
	return ""
}

func isEpisodeWriteAction(action string) bool {
	switch action {
	case "add", "compress", "forget":
		return true
	}
	return false
}

// isWriteMCPToolFor is isWriteMCPTool with the episode action taken into account:
// episode add/compress grow storage, episode forget is mutating-only (like forget).
func isWriteMCPToolFor(name string, args map[string]any) bool {
	if name == "episode" {
		switch mcpToolAction(args) {
		case "add", "compress":
			return true
		}
		return false
	}
	return isWriteMCPTool(name)
}

// isMutatingMCPToolFor is isMutatingMCPTool with the episode action taken into
// account: timeline/zoom stay read-only, add/compress/forget mutate. An
// unknown or missing action fails closed to mutating.
func isMutatingMCPToolFor(name string, args map[string]any) bool {
	if name == "episode" {
		switch mcpToolAction(args) {
		case "timeline", "zoom":
			return false
		}
		return true
	}
	return isMutatingMCPTool(name)
}

// isReadOnlyMCPRequestFor is isReadOnlyMCPRequest with the episode action taken
// into account (unknown/missing actions take the exclusive write path).
func isReadOnlyMCPRequestFor(method, toolName string, args map[string]any) bool {
	if method == "tools/call" && toolName == "episode" {
		switch mcpToolAction(args) {
		case "timeline", "zoom":
			return true
		}
		return false
	}
	return isReadOnlyMCPRequest(method, toolName)
}

// isSearchMCPTool reports tools whose query is embedded before taking the tenant lock.
func isSearchMCPTool(name string) bool {
	switch name {
	case "memory_search", "search", "get_context", "forget":
		return true
	}
	return false
}

// isReadOnlyMCPRequest reports JSON-RPC calls served under the shared tenant read lock.
func isReadOnlyMCPRequest(method, toolName string) bool {
	switch method {
	case "initialize", "ping", "server/discover", "tools/list", "resources/list", "resources/read",
		"resources/templates/list", "prompts/list", "prompts/get":
		return true
	case "tools/call":
		switch toolName {
		case "search", "fetch", "get_context", "memory_search", "memory_read", "memory_status", "memory_proposals", "memory_episode_timeline", "memory_episode_zoom":
			return true
		}
	}
	return strings.HasPrefix(method, "notifications/")
}

// needsTenantSnapshot reports calls that load the cached profile/working snapshot.
func needsTenantSnapshot(method, toolName string) bool {
	switch method {
	case "initialize", "server/discover", "resources/read":
		return true
	case "tools/call":
		return toolName == "get_context"
	}
	return false
}

func validSessionID(id string) bool {
	if id == "" || len(id) > maxSessionIDLen {
		return false
	}
	for i := 0; i < len(id); i++ {
		if id[i] < 0x21 || id[i] > 0x7e {
			return false
		}
	}
	return true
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
	var toolArgs map[string]any
	var clientUI bool
	switch envelope.Method {
	case "tools/call":
		var toolParams struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if json.Unmarshal(envelope.Params, &toolParams) == nil {
			toolName = toolParams.Name
			toolArgs = toolParams.Arguments
			if q, ok := toolArgs["query"].(string); ok {
				searchQuery = q
			}
			if toolName == "get_context" {
				if f, ok := toolArgs["focus"].(string); ok {
					searchQuery = f
				}
			}
		}
	case "initialize":
		var initParams struct {
			Capabilities struct {
				Extensions map[string]json.RawMessage `json:"extensions"`
			} `json:"capabilities"`
		}
		if json.Unmarshal(envelope.Params, &initParams) == nil {
			_, clientUI = initParams.Capabilities.Extensions[mcp.UIExtensionID]
		}
	}

	// Step-up per SEP-835: a token without mcp:write gets 403 insufficient_scope on write tools.
	if p.ScopeReadOnly && isMutatingMCPToolFor(toolName, toolArgs) {
		h.writeInsufficientScope(w)
		return
	}

	// Stateless sessions: the JWT is the session boundary. A known session only contributes its
	// negotiated version; unknown or expired ids are adopted transparently (redeploys).
	sessionID := strings.TrimSpace(r.Header.Get(HeaderSessionID))
	headerVersion := strings.TrimSpace(r.Header.Get(HeaderProtocolVersion))
	protocolVersion := mcp.NegotiateProtocolVersion(headerVersion)
	if sessionID != "" {
		if !validSessionID(sessionID) {
			sessionID = ""
		} else if sess, ok := h.getSession(sessionID, p.TenantID); ok {
			if headerVersion == "" {
				protocolVersion = sess.protocolVersion
			}
			clientUI = clientUI || sess.clientUI
		} else if !h.adoptSession(sessionID, p.TenantID, protocolVersion) {
			sessionID = "" // belongs to another tenant: never echo it back
		}
	}

	var respBytes []byte
	var isNotif bool
	var mutated bool
	var usedBytes int64
	var quotaExceeded bool

	// Embed the search query before taking the tenant lock: a slow provider must not
	// hold the lock (Vera V3). Cached + speculative timeout, BM25 fallback on miss.
	queryEmb := h.tenants.EmbeddingsConfig()
	embeddingsOn := queryEmb.Provider != "" && queryEmb.Provider != "none"
	var queryVec []float32
	var queryEmbedFailed bool
	if isSearchMCPTool(toolName) && strings.TrimSpace(searchQuery) != "" && embeddingsOn {
		queryVec, queryEmbedFailed = h.embedQuery(r.Context(), p.TenantID, queryEmb, searchQuery)
	}

	readPath := isReadOnlyMCPRequestFor(envelope.Method, toolName, toolArgs)
	run := func(tc *TenantContext) error {
		// Cloud private/ exclusion: refuse private targets before the MCP server
		// sees them (no read, no write, no proposal, no forget).
		if envelope.Method == "tools/call" && privateMCPTarget(toolName, toolArgs, tc.VaultDir) {
			respBytes = privateToolErrorResponse(envelope.ID, protocolVersion)
			return nil
		}
		if !readPath && !p.ReadOnly && isWriteMCPToolFor(toolName, toolArgs) && h.maxTenantBytes > 0 {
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
			Cfg:              tc.Cfg,
			Store:            tc.Store,
			Cwd:              tc.RootDir,
			Version:          h.version,
			Profile:          mcp.ProfileCloud,
			ReadOnly:         p.ReadOnly,
			BaseURL:          h.appBaseURL,
			SkipEnsureFresh:  readPath && tc.IndexFresh,
			ClientSupportsUI: clientUI,
			ProtocolVersion:  protocolVersion,
		}
		if needsTenantSnapshot(envelope.Method, toolName) {
			srv.ProfileSnippet = tc.ProfileSnippet()
			if envelope.Method == "tools/call" {
				srv.WorkingSnapshot = tc.WorkingSnapshot()
			}
		}
		if embeddingsOn {
			srv.QueryEmbeddings = &queryEmb
			srv.QueryVector = queryVec
			srv.QueryEmbedFailed = queryEmbedFailed
		}
		var hErr error
		respBytes, isNotif, hErr = srv.HandleMessage(r.Context(), body)
		if hErr != nil {
			return hErr
		}
		if !isNotif && shouldFilterPrivateMCPResponse(envelope.Method, toolName) {
			// Strip any private hits the server surfaced (search/get_context/
			// memory_search/memory_list/memory_proposals): private notes never
			// reach MCP clients, without altering verified public note bodies.
			respBytes = filterPrivateMCPResponse(respBytes)
		}
		if !isNotif && !p.ReadOnly && isMutatingMCPToolFor(toolName, toolArgs) {
			mutated = true
			if sz, bErr := TenantStorageBytes(tc.RootDir); bErr == nil {
				usedBytes = sz
			}
		}
		return nil
	}
	opts := TenantOptions{ReadOnly: p.ReadOnly}
	if readPath {
		err = h.tenants.WithTenantRead(r.Context(), p.TenantID, opts, run)
	} else {
		err = h.tenants.WithTenant(r.Context(), p.TenantID, opts, run)
	}
	if err != nil {
		log.Printf("[cloud-mcp] tenant=%s internal error: %v", p.TenantID, err)
		h.writeJSONError(w, http.StatusInternalServerError, "internal_error")
		return
	}

	if quotaExceeded {
		result := map[string]any{
			"isError": true,
			"content": []map[string]string{
				{"type": "text", "text": fmt.Sprintf("tenant storage quota exceeded (limit %d bytes)", h.maxTenantBytes)},
			},
		}
		if protocolVersion == mcp.ProtocolVersion20260728 {
			result["resultType"] = mcp.ResultTypeComplete
		}
		errResp, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      envelope.ID,
			"result":  result,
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
			sessionID = h.createSession(p.TenantID, protocolVersion, clientUI)
		} else {
			h.updateSession(sessionID, p.TenantID, protocolVersion, clientUI)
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

// handleDelete ends a session idempotently: 204 whether or not the id is known.
func (h *MCPHandler) handleDelete(w http.ResponseWriter, r *http.Request, p Principal) {
	if sessionID := strings.TrimSpace(r.Header.Get(HeaderSessionID)); sessionID != "" {
		h.deleteSession(sessionID, p.TenantID)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *MCPHandler) createSession(tenantID, protocolVersion string, clientUI bool) string {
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
		clientUI:        clientUI,
		createdAt:       now,
		lastSeen:        now,
	}
	h.mu.Unlock()
	return id
}

// adoptSession registers a client-supplied id we do not know (expired, or minted before a
// redeploy) for this tenant. It returns false when the id is live for another tenant.
func (h *MCPHandler) adoptSession(id, tenantID, protocolVersion string) bool {
	now := h.now().UTC()
	h.mu.Lock()
	defer h.mu.Unlock()
	if s, ok := h.sessions[id]; ok && now.Sub(s.lastSeen) <= h.sessionTTL {
		return s.tenantID == tenantID
	}
	h.pruneSessionsLocked(now)
	h.sessions[id] = &mcpSession{id: id, tenantID: tenantID, protocolVersion: protocolVersion, createdAt: now, lastSeen: now}
	return true
}

func (h *MCPHandler) updateSession(id, tenantID, protocolVersion string, clientUI bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s, ok := h.sessions[id]; ok && s.tenantID == tenantID {
		s.protocolVersion = protocolVersion
		s.clientUI = clientUI
		s.lastSeen = h.now().UTC()
	}
}

// SessionCount returns the number of tracked advisory sessions.
func (h *MCPHandler) SessionCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.sessions)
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

// writeInsufficientScope answers a write call made with a read-only token (RFC 6750 §3.1, SEP-835).
func (h *MCPHandler) writeInsufficientScope(w http.ResponseWriter) {
	hdr := `Bearer error="insufficient_scope", scope="` + ScopeRead + " " + ScopeWrite + `"`
	if h.resourceMetaURL != "" {
		hdr += fmt.Sprintf(`, resource_metadata="%s"`, h.resourceMetaURL)
	}
	w.Header().Set("WWW-Authenticate", hdr)
	h.writeJSONError(w, http.StatusForbidden, "insufficient_scope")
}

func (h *MCPHandler) writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

const (
	defaultQueryEmbedTimeout = 800 * time.Millisecond
	queryEmbedHardTimeout    = 3 * time.Second
	defaultEmbedCacheSize    = 4096
	defaultEmbedCacheTTL     = 15 * time.Minute
)

// embedQuery embeds one search query outside the tenant lock. Cached vectors return at once;
// otherwise it waits up to the speculative timeout and falls back to BM25, letting the
// provider call finish in background (bounded) to warm the cache for the next request.
// Provider errors are logged server-side only.
func (h *MCPHandler) embedQuery(ctx context.Context, tenantID string, cfg config.EmbeddingsConfig, query string) ([]float32, bool) {
	key := embedCacheKey(cfg, query)
	if vec, ok := h.embedCache.get(key); ok {
		return vec, false
	}
	call, leader := h.embedCache.inflight(key)
	if leader {
		go func() {
			bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), queryEmbedHardTimeout)
			defer cancel()
			vec, err := h.embedder(bg, cfg, query)
			if err != nil || len(vec) == 0 {
				log.Printf("[cloud-mcp] tenant=%s query embedding failed: %v", tenantID, err)
				vec = nil
			} else {
				h.embedCache.put(key, vec)
			}
			h.embedCache.finish(key, call, vec)
		}()
	}
	timer := time.NewTimer(h.embedTimeout)
	defer timer.Stop()
	select {
	case <-call.done:
		if len(call.vec) == 0 {
			return nil, true
		}
		return call.vec, false
	case <-timer.C:
		log.Printf("[cloud-mcp] tenant=%s query embedding slower than %s: BM25 fallback", tenantID, h.embedTimeout)
		return nil, true
	case <-ctx.Done():
		return nil, true
	}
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
