package cloud

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/memtwig/memtwig/internal/mcp"
)

const (
	HeaderSessionID       = "Mcp-Session-Id"
	HeaderProtocolVersion = "MCP-Protocol-Version"
	maxMCPBodyBytes       = 4 * 1024 * 1024
)

var ErrUnauthorized = errors.New("unauthorized")

// Principal is the authenticated cloud identity returned by Authenticator.
// Milestone 2 wires OAuth 2.1 access tokens into this interface.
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
	Version                      string
	ProtectedResourceMetadataURL string
	OnTenantMutated              func(ctx context.Context, tenantID string)
}

// MCPHandler implements Streamable HTTP MCP (/mcp) with per-tenant isolation and session management.
type MCPHandler struct {
	tenants         *TenantManager
	auth            Authenticator
	version         string
	resourceMetaURL string
	onTenantMutated func(ctx context.Context, tenantID string)

	mu       sync.RWMutex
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
	return &MCPHandler{
		tenants:         cfg.Tenants,
		auth:            cfg.Auth,
		version:         ver,
		resourceMetaURL: strings.TrimSpace(cfg.ProtectedResourceMetadataURL),
		onTenantMutated: cfg.OnTenantMutated,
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
		h.writeJSONError(w, http.StatusForbidden, "invalid tenant")
		return
	}

	switch r.Method {
	case http.MethodPost:
		h.handlePost(w, r, principal)
	case http.MethodDelete:
		h.handleDelete(w, r, principal)
	default:
		w.Header().Set("Allow", "POST, DELETE")
		h.writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (h *MCPHandler) handlePost(w http.ResponseWriter, r *http.Request, p Principal) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxMCPBodyBytes+1))
	if err != nil {
		h.writeJSONError(w, http.StatusBadRequest, "failed to read request body")
		return
	}
	if len(body) > maxMCPBodyBytes {
		h.writeJSONError(w, http.StatusRequestEntityTooLarge, "request body too large")
		return
	}

	var envelope struct {
		ID     json.RawMessage `json:"id,omitempty"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params,omitempty"`
	}
	_ = json.Unmarshal(body, &envelope)

	sessionID := strings.TrimSpace(r.Header.Get(HeaderSessionID))
	protocolVersion := mcp.NegotiateProtocolVersion(r.Header.Get(HeaderProtocolVersion))

	if sessionID != "" {
		sess, ok := h.getSession(sessionID, p.TenantID)
		if !ok {
			h.writeJSONError(w, http.StatusNotFound, "session not found")
			return
		}
		protocolVersion = sess.protocolVersion
	}

	var respBytes []byte
	var isNotif bool
	var mutated bool

	err = h.tenants.WithTenant(r.Context(), p.TenantID, TenantOptions{ReadOnly: p.ReadOnly}, func(tc *TenantContext) error {
		srv := &mcp.Server{
			Cfg:     tc.Cfg,
			Store:   tc.Store,
			Cwd:     tc.RootDir,
			Version: h.version,
			Profile: mcp.ProfileCloud,
		}
		var hErr error
		respBytes, isNotif, hErr = srv.HandleMessage(r.Context(), body)
		if hErr != nil {
			return hErr
		}
		if !isNotif && envelope.Method == "tools/call" && !p.ReadOnly {
			var toolParams struct {
				Name string `json:"name"`
			}
			if json.Unmarshal(envelope.Params, &toolParams) == nil {
				switch toolParams.Name {
				case "memory_write", "memory_delete", "memory_propose", "memory_decide", "memory_proposal_decide":
					mutated = true
				}
			}
		}
		return nil
	})
	if err != nil {
		h.writeJSONError(w, http.StatusInternalServerError, err.Error())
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

	if mutated && h.onTenantMutated != nil {
		h.onTenantMutated(r.Context(), p.TenantID)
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
		h.writeJSONError(w, http.StatusNotFound, "session not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *MCPHandler) createSession(tenantID, protocolVersion string) string {
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	id := hex.EncodeToString(raw[:])
	now := time.Now()

	h.mu.Lock()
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

func (h *MCPHandler) getSession(id, tenantID string) (*mcpSession, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.sessions[id]
	if !ok || s.tenantID != tenantID {
		return nil, false
	}
	s.lastSeen = time.Now()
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
