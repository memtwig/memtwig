package cloud

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type ServerConfig struct {
	Store          ControlPlaneStore
	Tenants        *TenantManager
	Sessions       *SessionManager
	Passkeys       *PasskeyService
	OAuth          *OAuthServer
	Billing        *BillingService
	Workers        *WorkerPool
	RateLimiter    *RateLimiter
	MaxTenantBytes int64
	MaxImportBytes int64
	ActiveStubs    []string
	Version        string
	Now            func() time.Time
	// MCPAllowedOriginHosts overrides DefaultMCPAllowedOriginHosts for the /mcp Origin check
	// (empty = default list).
	MCPAllowedOriginHosts []string
}

// CloudServer wires all Memtwig Cloud HTTP routes: MCP Streamable HTTP, OAuth 2.1,
// Passkey WebAuthn + Magic Links, Stripe Billing, Panel REST API, Export ZIP, Curator runs/revert, SPA UI, and health probes.
type CloudServer struct {
	store          ControlPlaneStore
	tenants        *TenantManager
	sessions       *SessionManager
	passkeys       *PasskeyService
	oauth          *OAuthServer
	billing        *BillingService
	workers        *WorkerPool
	rl             *RateLimiter
	maxTenantBytes int64
	maxImportBytes int64
	activeStubs    []string
	now            func() time.Time
	mcp            *MCPHandler
	mux            *http.ServeMux
}

func NewCloudServer(cfg ServerConfig) (*CloudServer, error) {
	if cfg.Store == nil {
		return nil, errors.New("Store is required")
	}
	if cfg.Tenants == nil {
		return nil, errors.New("Tenants is required")
	}
	if cfg.OAuth == nil {
		return nil, errors.New("OAuth is required")
	}

	mcpCfg := MCPHandlerConfig{
		Tenants:                      cfg.Tenants,
		Auth:                         cfg.OAuth,
		Store:                        cfg.Store,
		Version:                      cfg.Version,
		ProtectedResourceMetadataURL: cfg.OAuth.issuer + "/.well-known/oauth-protected-resource",
		MaxTenantBytes:               cfg.MaxTenantBytes,
		Now:                          cfg.Now,
		AllowedOriginHosts:           cfg.MCPAllowedOriginHosts,
	}
	if cfg.Workers != nil {
		mcpCfg.OnTenantMutated = cfg.Workers.OnTenantMutated
	}
	if cfg.Sessions != nil {
		mcpCfg.AppBaseURL = cfg.Sessions.appBaseURL
	}
	mcpHandler, err := NewMCPHandler(mcpCfg)
	if err != nil {
		return nil, err
	}

	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	rl := cfg.RateLimiter
	if rl == nil {
		rl = NewRateLimiter(nowFn)
	}
	activeStubs := append([]string(nil), cfg.ActiveStubs...)

	s := &CloudServer{
		store:          cfg.Store,
		tenants:        cfg.Tenants,
		sessions:       cfg.Sessions,
		passkeys:       cfg.Passkeys,
		oauth:          cfg.OAuth,
		billing:        cfg.Billing,
		workers:        cfg.Workers,
		rl:             rl,
		maxTenantBytes: cfg.MaxTenantBytes,
		maxImportBytes: cfg.MaxImportBytes,
		activeStubs:    activeStubs,
		now:            nowFn,
		mcp:            mcpHandler,
		mux:            http.NewServeMux(),
	}
	s.registerRoutes()
	return s, nil
}

func (s *CloudServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

func (s *CloudServer) registerRoutes() {
	// Health probes
	s.mux.HandleFunc("/healthz", s.handleHealthz)
	s.mux.HandleFunc("/readyz", s.handleReadyz)

	// Public brand mark and hero artwork referenced by transactional emails (no auth).
	s.mux.HandleFunc(emailMarkPath, s.handleEmailMark)
	s.mux.HandleFunc(emailHeroPath, s.handleEmailHero)
	// Public mascot renders shown on the server-rendered auth/OAuth pages (no auth).
	s.mux.HandleFunc(authMascotPath, s.handleAuthMascot)
	s.mux.HandleFunc(authConnectPath, s.handleAuthConnect)

	// Remote MCP Streamable HTTP
	s.mux.Handle("/mcp", s.mcp)

	// OAuth 2.1 discovery (including /mcp alias per RFC 9728), DCR, authorize, token, revoke
	s.mux.HandleFunc("/.well-known/oauth-protected-resource", s.oauth.HandleProtectedResourceMetadata)
	s.mux.HandleFunc("/.well-known/oauth-protected-resource/mcp", s.oauth.HandleProtectedResourceMetadata)
	s.mux.HandleFunc("/.well-known/oauth-authorization-server", s.oauth.HandleAuthServerMetadata)
	// OIDC-style discovery alias: some connectors probe only this path.
	s.mux.HandleFunc("/.well-known/openid-configuration", s.oauth.HandleAuthServerMetadata)
	s.mux.HandleFunc("/.well-known/jwks.json", s.oauth.HandleJWKS)
	s.mux.HandleFunc("/oauth/register", s.oauth.HandleRegister)
	s.mux.HandleFunc("/oauth/authorize", s.oauth.HandleAuthorize)
	s.mux.HandleFunc("/oauth/token", s.oauth.HandleToken)
	s.mux.HandleFunc("/oauth/revoke", s.oauth.HandleRevoke)

	// Public auth config (signup mode, passkey availability)
	s.mux.HandleFunc("/api/v1/auth/config", s.handleAuthConfig)

	// Web sessions + magic links
	if s.sessions != nil {
		s.mux.HandleFunc("/api/v1/auth/magic-link/request", s.sessions.HandleMagicLinkRequest)
		s.mux.HandleFunc("/api/v1/auth/magic-link/verify", s.sessions.HandleMagicLinkVerify)
		s.mux.HandleFunc("/api/v1/auth/logout", s.sessions.HandleLogout)
		s.mux.HandleFunc("/api/v1/auth/revoke-all", s.sessions.HandleRevokeAll)
		s.mux.HandleFunc("/api/v1/auth/me", s.handleAuthMe)
		s.mux.HandleFunc("/login", s.sessions.HandleLoginPage)
	}

	// Passkey WebAuthn
	if s.passkeys != nil {
		s.mux.HandleFunc("/api/v1/auth/passkey/register/begin", s.passkeys.HandleRegisterBegin)
		s.mux.HandleFunc("/api/v1/auth/passkey/register/finish", s.passkeys.HandleRegisterFinish)
		s.mux.HandleFunc("/api/v1/auth/passkey/login/begin", s.passkeys.HandleLoginBegin)
		s.mux.HandleFunc("/api/v1/auth/passkey/login/finish", s.passkeys.HandleLoginFinish)
		s.mux.HandleFunc("/api/v1/auth/passkeys", s.passkeys.HandleListPasskeys)
		s.mux.HandleFunc("/api/v1/auth/passkeys/", s.passkeys.HandleDeletePasskey)
	}

	// Billing (Stripe / Polar)
	if s.billing != nil {
		s.mux.HandleFunc("/api/v1/billing/checkout", s.billing.HandleCreateCheckout)
		s.mux.HandleFunc("/api/v1/billing/portal", s.billing.HandleCreatePortal)
		s.mux.HandleFunc("/webhooks/stripe", s.billing.HandleWebhook)
		s.mux.HandleFunc("/webhooks/polar", s.billing.HandlePolarWebhook)
		if s.billing.StubEnabled() {
			s.mux.HandleFunc(stubCheckoutPath, s.billing.HandleStubCheckout)
			s.mux.HandleFunc(stubPortalPath, s.billing.HandleStubPortal)
		}
	}

	// Panel REST API (notes, search, graph)
	s.mux.HandleFunc("/api/v1/notes", s.handleNotes)
	s.mux.HandleFunc("/api/v1/note", s.handleNote)
	s.mux.HandleFunc("/api/v1/note/move", s.handleNoteMove)
	s.mux.HandleFunc("/api/v1/folder", s.handleFolder)
	s.mux.HandleFunc("/api/v1/search", s.handleSearch)
	s.mux.HandleFunc("/api/v1/graph", s.handleGraph)
	s.mux.HandleFunc("/api/v1/episodes", s.handleEpisodes)
	s.mux.HandleFunc("/api/v1/episodes/zoom", s.handleEpisodesZoom)
	s.mux.HandleFunc("/api/v1/episodes/compress", s.handleEpisodesCompress)
	s.mux.HandleFunc("/api/v1/episodes/forget", s.handleEpisodesForget)

	// Vault export, cold-start imports & curator controls
	s.mux.HandleFunc("/api/v1/export.zip", s.handleExportZIP)
	s.mux.HandleFunc("/api/v1/imports", s.handleImports)
	s.mux.HandleFunc("/api/v1/imports/", s.handleImportByID)
	s.mux.HandleFunc("/api/v1/curator/revert", s.handleCuratorRevert)
	s.mux.HandleFunc("/api/v1/curator/runs", s.handleCuratorRuns)
	s.mux.HandleFunc("/api/v1/curator/run", s.handleCuratorRun)

	// 30-second paste-in bootstrap, personalized magic test prompt & 1-click undo
	s.mux.HandleFunc("/api/v1/onboarding/bootstrap-prompt", s.handleBootstrapPrompt)
	s.mux.HandleFunc("/api/v1/onboarding/magic-prompt", s.handleMagicPrompt)
	s.mux.HandleFunc("/api/v1/bootstrap/paste", s.handleBootstrapPaste)
	s.mux.HandleFunc("GET /api/v1/proposals", s.handleProposals)
	s.mux.HandleFunc("GET /api/v1/proposals/{id}", s.handleProposals)
	s.mux.HandleFunc("POST /api/v1/proposals/{id}/{action}", s.handleProposalDecision)
	s.mux.HandleFunc("/api/v1/history", s.handleHistory)
	s.mux.HandleFunc("/api/v1/undo/", s.handleUndo)

	// Embedded Cloud Panel SPA (catch-all for GET/HEAD app routes; JSON 404 for unknown /api/*)
	s.mux.HandleFunc("/", s.handleWebUI)
}

func (s *CloudServer) handleAuthConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	signupMode := SignupModeOpen
	if s.sessions != nil {
		signupMode = s.sessions.SignupMode()
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"signup_mode":      signupMode,
		"passkeys_enabled": s.passkeys != nil,
	})
}

func (s *CloudServer) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *CloudServer) handleReadyz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	if err := s.store.Ping(r.Context()); err != nil {
		writeJSONError(w, http.StatusServiceUnavailable, "database_unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

// authenticateTenant resolves the authenticated tenant and effective readOnly flag (true if tenant is readonly
// OR if the OAuth Bearer token lacks mcp:write scope, Vera #6).
func (s *CloudServer) authenticateTenant(r *http.Request) (Tenant, bool, bool, error) {
	if s.sessions != nil {
		if _, t, _, err := s.sessions.AuthenticateRequest(r); err == nil {
			return t, t.IsReadOnly(), true, nil
		}
	}
	if strings.HasPrefix(strings.TrimSpace(r.Header.Get("Authorization")), "Bearer ") {
		p, err := s.oauth.Authenticate(r)
		if err != nil {
			return Tenant{}, true, false, err
		}
		t, err := s.store.GetTenantByID(r.Context(), p.TenantID)
		if err != nil {
			return Tenant{}, true, false, err
		}
		return t, p.ReadOnly || t.IsReadOnly(), false, nil
	}
	return Tenant{}, true, false, ErrUnauthorized
}

// handleExportZIP serves GET /api/v1/export.zip. Allowed even in readonly mode.
func (s *CloudServer) handleExportZIP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	t, _, _, err := s.authenticateTenant(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="memtwig-%s.zip"`, t.Slug))
	w.Header().Set("Cache-Control", "no-store")
	_ = s.tenants.ExportZIP(r.Context(), t.ID, w)
}

// handleCuratorRevert serves POST /api/v1/curator/revert.
// Enforces write scope + Origin check (for cookie auth), reverts only the latest un-reverted completed curator run,
// and returns 404 when no un-reverted run exists (Vera #1 + #6).
func (s *CloudServer) handleCuratorRevert(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	t, readOnly, isCookieAuth, err := s.authenticateTenant(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if isCookieAuth && s.sessions != nil && !s.sessions.CheckOrigin(r) {
		writeJSONError(w, http.StatusForbidden, "origin_not_allowed")
		return
	}
	if readOnly {
		writeJSONError(w, http.StatusForbidden, "write_permission_required")
		return
	}

	run, err := s.store.GetLatestCompletedCuratorRun(r.Context(), t.ID)
	if errors.Is(err, ErrNotFound) {
		writeJSONError(w, http.StatusNotFound, "no_curator_commit")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "store_error")
		return
	}

	revertSHA, err := s.tenants.RevertCuratorCommit(r.Context(), t.ID, run.CommitSHA)
	if errors.Is(err, ErrNoCuratorCommit) {
		writeJSONError(w, http.StatusNotFound, "no_curator_commit")
		return
	}
	if errors.Is(err, ErrRevertConflict) {
		writeJSONError(w, http.StatusConflict, "revert_conflict")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "revert_failed")
		return
	}
	_ = s.store.MarkCuratorRunReverted(r.Context(), t.ID, run.ID, revertSHA)
	writeJSON(w, http.StatusOK, map[string]string{
		"status":          "reverted",
		"run_id":          run.ID,
		"reverted_by_sha": revertSHA,
	})
}

// handleCuratorRuns serves GET /api/v1/curator/runs.
// Backwards-compatible {runs:[...]} plus, per run, "files_touched" computed from
// the tenant git repo (no DB column needed) and a top-level "active_job"
// (null, or {status, created_at} while a curate job is queued/running).
func (s *CloudServer) handleCuratorRuns(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	t, _, _, err := s.authenticateTenant(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	limit := 20
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 100 {
			limit = n
		}
	}
	runs, err := s.store.ListCuratorRuns(r.Context(), t.ID, limit)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "store_error")
		return
	}
	if runs == nil {
		runs = []CuratorRun{}
	}
	filesBySHA := s.curatorRunsFilesTouched(r.Context(), t.ID, runs)
	enriched := make([]curatorRunResponse, 0, len(runs))
	for _, run := range runs {
		files := filesBySHA[run.CommitSHA]
		if files == nil {
			files = []string{}
		}
		enriched = append(enriched, curatorRunResponse{
			CuratorRun:   run,
			FilesTouched: files,
		})
	}
	var activeJob any
	if job, ok, jErr := s.store.GetActiveJob(r.Context(), t.ID, "curate"); jErr != nil {
		writeJSONError(w, http.StatusInternalServerError, "store_error")
		return
	} else if ok {
		activeJob = map[string]any{
			"status":     job.Status,
			"created_at": job.CreatedAt.UTC().Format(time.RFC3339),
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": enriched, "active_job": activeJob})
}

type curatorRunResponse struct {
	CuratorRun
	FilesTouched []string `json:"files_touched"`
}

// curatorRunsFilesTouched resolves touched vault files for all curator runs that
// carry a commit SHA inside a single tenant read lock. Uses `--root` and `-z` so
// initial commits and non-ASCII paths are decoded verbatim without octal quoting.
func (s *CloudServer) curatorRunsFilesTouched(ctx context.Context, tenantID string, runs []CuratorRun) map[string][]string {
	outMap := make(map[string][]string)
	var shas []string
	seen := make(map[string]bool)
	for _, run := range runs {
		sha := strings.TrimSpace(run.CommitSHA)
		if sha == "" || seen[sha] || !isValidCommitSHA(sha) {
			continue
		}
		seen[sha] = true
		shas = append(shas, sha)
	}
	if len(shas) == 0 || s.tenants == nil {
		return outMap
	}
	_ = s.tenants.WithTenantRead(ctx, tenantID, TenantOptions{ReadOnly: true}, func(tc *TenantContext) error {
		for _, sha := range shas {
			out, err := runGit(ctx, tc.GitDir, tc.VaultDir, "diff-tree", "--root", "--no-commit-id", "--name-only", "-r", "-z", sha)
			if err != nil {
				continue
			}
			var files []string
			for _, part := range strings.Split(out, "\x00") {
				if part = strings.TrimSpace(part); part != "" {
					files = append(files, part)
				}
			}
			outMap[sha] = files
		}
		return nil
	})
	return outMap
}

func isValidCommitSHA(sha string) bool {
	if len(sha) < 7 || len(sha) > 64 {
		return false
	}
	for _, c := range sha {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}
