package cloud

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	DefaultAccessTokenTTL  = 60 * time.Minute
	DefaultRefreshTokenTTL = 90 * 24 * time.Hour // sliding: every rotation restarts the window
	DefaultAuthCodeTTL     = 5 * time.Minute
	// DefaultRefreshGrace is the window in which a concurrent refresh with the just-rotated
	// token replays the same token pair (200) instead of failing; reuse after it revokes the family.
	DefaultRefreshGrace   = 30 * time.Second
	oauthCSRFCookieName   = "memtwig_oauth_csrf"
	maxCIMDResponseBytes  = 64 * 1024
	maxOAuthFormBodyBytes = 32 * 1024
)

var DefaultAllowedRedirectHosts = []string{
	"claude.ai",
	"claude.com",
	"chatgpt.com",
	"chat.openai.com",
	"oauth-redirect.googleusercontent.com",
	"oauth-redirect-sandbox.googleusercontent.com",
	"vertexaisearch.cloud.google.com",
	"localhost",
	"127.0.0.1",
	"::1",
}

var allowedOAuthScopes = map[string]bool{
	"mcp:read":  true,
	"mcp:write": true,
}

type OAuthConfig struct {
	Store       ControlPlaneStore
	Sessions    *SessionManager
	RateLimiter *RateLimiter
	Issuer      string // e.g. https://mcp.memtwig.com
	ResourceURL string // e.g. https://mcp.memtwig.com/mcp
	// AdditionalResourceURLs are extra accepted audiences/resources during a domain
	// migration (e.g. https://app.memtwig.com/mcp next to https://mcp.memtwig.com/mcp).
	AdditionalResourceURLs []string
	LoginURL               string // optional e.g. https://mcp.memtwig.com/login
	AllowedRedirectHosts   []string
	SigningKey             ed25519.PrivateKey
	KeyID                  string
	AccessTokenTTL         time.Duration
	RefreshTokenTTL        time.Duration
	RefreshGraceWindow     time.Duration
	AuthCodeTTL            time.Duration
	SecureCookie           bool
	CIMDClient             *http.Client // optional override for tests; default uses SSRF-safe dialer
	MaxDCRPerNetPerHour    int          // new DCR rows per IPv4 /24 or IPv6 /48 (0 = default, <0 = off)
	DCRAlertPerHour        int          // global new DCR rows per hour before a [cloud-alert] log (0 = default, <0 = off)
	Now                    func() time.Time
}

type OAuthServer struct {
	store                ControlPlaneStore
	sessions             *SessionManager
	rateLimiter          *RateLimiter
	dcrAlert             *GlobalCap
	dcrPerNet            int
	issuer               string
	resourceURL          string
	extraResources       map[string]bool
	loginURL             string
	allowedRedirectHosts map[string]bool
	privKey              ed25519.PrivateKey
	pubKey               ed25519.PublicKey
	keyID                string
	accessTokenTTL       time.Duration
	refreshTokenTTL      time.Duration
	refreshGrace         time.Duration
	authCodeTTL          time.Duration
	secureCookie         bool
	cimdClient           *http.Client
	now                  func() time.Time

	replayMu sync.Mutex
	replays  map[string]refreshReplay
}

// refreshReplay remembers the token pair issued for a rotated refresh token for the grace
// window, so a concurrent or retried refresh gets the same answer (idempotent 200).
type refreshReplay struct {
	clientID     string
	accessToken  string
	refreshToken string
	scope        string
	expiresAt    time.Time
}

func NewOAuthServer(cfg OAuthConfig) (*OAuthServer, error) {
	if cfg.Store == nil {
		return nil, errors.New("Store is required")
	}
	issuer := strings.TrimRight(strings.TrimSpace(cfg.Issuer), "/")
	if issuer == "" {
		issuer = "https://mcp.memtwig.com"
	}
	resourceURL := strings.TrimRight(strings.TrimSpace(cfg.ResourceURL), "/")
	if resourceURL == "" {
		resourceURL = issuer + "/mcp"
	}
	priv := cfg.SigningKey
	if len(priv) == 0 {
		var err error
		_, priv, err = ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, fmt.Errorf("generate ed25519 key: %w", err)
		}
	}
	pub := priv.Public().(ed25519.PublicKey)
	kid := strings.TrimSpace(cfg.KeyID)
	if kid == "" {
		sum := sha256.Sum256(pub)
		kid = base64.RawURLEncoding.EncodeToString(sum[:8])
	}
	accessTTL := cfg.AccessTokenTTL
	if accessTTL <= 0 {
		accessTTL = DefaultAccessTokenTTL
	}
	refreshTTL := cfg.RefreshTokenTTL
	if refreshTTL <= 0 {
		refreshTTL = DefaultRefreshTokenTTL
	}
	refreshGrace := cfg.RefreshGraceWindow
	if refreshGrace <= 0 {
		refreshGrace = DefaultRefreshGrace
	}
	codeTTL := cfg.AuthCodeTTL
	if codeTTL <= 0 {
		codeTTL = DefaultAuthCodeTTL
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	cimdClient := cfg.CIMDClient
	if cimdClient == nil {
		cimdClient = newSSRFSafeHTTPClient(5 * time.Second)
	}
	hosts := cfg.AllowedRedirectHosts
	if len(hosts) == 0 {
		hosts = DefaultAllowedRedirectHosts
	}
	allowedHosts := make(map[string]bool, len(hosts))
	for _, h := range hosts {
		h = strings.ToLower(strings.TrimSpace(h))
		if h != "" {
			allowedHosts[h] = true
		}
	}
	dcrAlert := cfg.DCRAlertPerHour
	if dcrAlert == 0 {
		dcrAlert = DefaultDCRAlertPerHour
	}
	dcrPerNet := cfg.MaxDCRPerNetPerHour
	if dcrPerNet == 0 {
		dcrPerNet = DefaultMaxDCRPerNetPerHour
	}
	extraResources := make(map[string]bool, len(cfg.AdditionalResourceURLs))
	for _, ru := range cfg.AdditionalResourceURLs {
		if ru = strings.TrimRight(strings.TrimSpace(ru), "/"); ru != "" && ru != resourceURL {
			extraResources[ru] = true
		}
	}
	return &OAuthServer{
		store:                cfg.Store,
		sessions:             cfg.Sessions,
		rateLimiter:          cfg.RateLimiter,
		dcrAlert:             NewGlobalCap("oauth_dcr_new_clients", dcrAlert, time.Hour, nowFn),
		dcrPerNet:            dcrPerNet,
		issuer:               issuer,
		resourceURL:          resourceURL,
		extraResources:       extraResources,
		loginURL:             strings.TrimSpace(cfg.LoginURL),
		allowedRedirectHosts: allowedHosts,
		privKey:              priv,
		pubKey:               pub,
		keyID:                kid,
		accessTokenTTL:       accessTTL,
		refreshTokenTTL:      refreshTTL,
		refreshGrace:         refreshGrace,
		authCodeTTL:          codeTTL,
		secureCookie:         cfg.SecureCookie,
		cimdClient:           cimdClient,
		now:                  nowFn,
		replays:              make(map[string]refreshReplay),
	}, nil
}

// acceptsResource reports whether res is the primary resource or an accepted migration alias.
func (s *OAuthServer) acceptsResource(res string) bool {
	res = strings.TrimRight(strings.TrimSpace(res), "/")
	return res == s.resourceURL || s.extraResources[res]
}

// Issuer returns the authorization server issuer identifier.
func (s *OAuthServer) Issuer() string { return s.issuer }

func (s *OAuthServer) storeReplay(oldHash string, rp refreshReplay) {
	s.replayMu.Lock()
	defer s.replayMu.Unlock()
	now := s.now()
	for k, v := range s.replays {
		if !now.Before(v.expiresAt) {
			delete(s.replays, k)
		}
	}
	s.replays[oldHash] = rp
}

func (s *OAuthServer) lookupReplay(oldHash, clientID string) (refreshReplay, bool) {
	s.replayMu.Lock()
	defer s.replayMu.Unlock()
	rp, ok := s.replays[oldHash]
	if !ok || rp.clientID != clientID || !s.now().Before(rp.expiresAt) {
		return refreshReplay{}, false
	}
	return rp, true
}

// ParseOrGenerateEd25519Key decodes a base64 (std or raw URL) 32-byte seed or 64-byte private key,
// or generates an ephemeral key when raw is empty.
func ParseOrGenerateEd25519Key(raw string) (ed25519.PrivateKey, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		return priv, err
	}
	var b []byte
	var err error
	if b, err = base64.StdEncoding.DecodeString(raw); err != nil {
		b, err = base64.RawURLEncoding.DecodeString(raw)
	}
	if err != nil {
		return nil, fmt.Errorf("decode ed25519 key: %w", err)
	}
	switch len(b) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(b), nil
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(b), nil
	default:
		return nil, fmt.Errorf("invalid ed25519 key length %d (want 32 or 64)", len(b))
	}
}

type jwtClaims struct {
	Issuer   string `json:"iss"`
	Subject  string `json:"sub"`
	Audience string `json:"aud"`
	TenantID string `json:"tenant_id"`
	Scope    string `json:"scope"`
	IssuedAt int64  `json:"iat"`
	Expires  int64  `json:"exp"`
	JWTID    string `json:"jti"`
}

func (s *OAuthServer) MintAccessToken(userID, tenantID, scope, resource string) (string, error) {
	now := s.now().UTC()
	aud := strings.TrimRight(strings.TrimSpace(resource), "/")
	if aud == "" {
		aud = s.resourceURL
	}
	hdrJSON, _ := json.Marshal(map[string]string{
		"alg": "EdDSA",
		"typ": "JWT",
		"kid": s.keyID,
	})
	claimsJSON, _ := json.Marshal(jwtClaims{
		Issuer:   s.issuer,
		Subject:  userID,
		Audience: aud,
		TenantID: tenantID,
		Scope:    scope,
		IssuedAt: now.Unix(),
		Expires:  now.Add(s.accessTokenTTL).Unix(),
		JWTID:    randomID("jwt"),
	})
	signingInput := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(claimsJSON)
	sig := ed25519.Sign(s.privKey, []byte(signingInput))
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func (s *OAuthServer) VerifyAccessToken(tokenStr string) (jwtClaims, error) {
	parts := strings.Split(tokenStr, ".")
	if len(parts) != 3 {
		return jwtClaims{}, ErrUnauthorized
	}
	hdrRaw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return jwtClaims{}, ErrUnauthorized
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(hdrRaw, &hdr); err != nil || hdr.Alg != "EdDSA" {
		return jwtClaims{}, ErrUnauthorized
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sig) != ed25519.SignatureSize {
		return jwtClaims{}, ErrUnauthorized
	}
	if !ed25519.Verify(s.pubKey, []byte(parts[0]+"."+parts[1]), sig) {
		return jwtClaims{}, ErrUnauthorized
	}
	claimsRaw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return jwtClaims{}, ErrUnauthorized
	}
	var claims jwtClaims
	if err := json.Unmarshal(claimsRaw, &claims); err != nil {
		return jwtClaims{}, ErrUnauthorized
	}
	nowUnix := s.now().UTC().Unix()
	if claims.Expires <= nowUnix {
		return jwtClaims{}, ErrUnauthorized
	}
	if claims.Issuer != s.issuer {
		return jwtClaims{}, ErrUnauthorized
	}
	if !s.acceptsResource(claims.Audience) {
		return jwtClaims{}, ErrUnauthorized
	}
	if claims.Subject == "" || claims.TenantID == "" {
		return jwtClaims{}, ErrUnauthorized
	}
	return claims, nil
}

// Authenticate implements Authenticator for MCPHandler using audience-bound Ed25519 JWTs.
func (s *OAuthServer) Authenticate(r *http.Request) (Principal, error) {
	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(authz, "Bearer ") {
		return Principal{}, ErrUnauthorized
	}
	rawToken := strings.TrimSpace(strings.TrimPrefix(authz, "Bearer "))
	if rawToken == "" {
		return Principal{}, ErrUnauthorized
	}
	claims, err := s.VerifyAccessToken(rawToken)
	if err != nil {
		return Principal{}, ErrUnauthorized
	}

	tenant, err := s.store.GetTenantByID(r.Context(), claims.TenantID)
	if err != nil {
		return Principal{}, ErrUnauthorized
	}
	if tenant.IsSuspendedOrDeleted() {
		return Principal{}, ErrUnauthorized
	}

	scopes := strings.Fields(claims.Scope)
	hasWriteScope := false
	for _, sc := range scopes {
		if sc == "mcp:write" {
			hasWriteScope = true
			break
		}
	}
	readOnly := tenant.IsReadOnly() || !hasWriteScope
	return Principal{
		TenantID:      tenant.ID,
		UserID:        claims.Subject,
		ReadOnly:      readOnly,
		ScopeReadOnly: !hasWriteScope,
		Scopes:        scopes,
	}, nil
}

// HandleProtectedResourceMetadata handles GET /.well-known/oauth-protected-resource (and /mcp alias, RFC 9728).
func (s *OAuthServer) HandleProtectedResourceMetadata(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"resource":                 s.resourceURL,
		"authorization_servers":    []string{s.issuer},
		"scopes_supported":         []string{"mcp:read", "mcp:write"},
		"bearer_methods_supported": []string{"header"},
	})
}

// HandleAuthServerMetadata handles GET /.well-known/oauth-authorization-server (RFC 8414).
func (s *OAuthServer) HandleAuthServerMetadata(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                         s.issuer,
		"authorization_endpoint":                         s.issuer + "/oauth/authorize",
		"token_endpoint":                                 s.issuer + "/oauth/token",
		"revocation_endpoint":                            s.issuer + "/oauth/revoke",
		"registration_endpoint":                          s.issuer + "/oauth/register",
		"jwks_uri":                                       s.issuer + "/.well-known/jwks.json",
		"response_types_supported":                       []string{"code"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":               []string{"S256"},
		"token_endpoint_auth_methods_supported":          []string{"none"},
		"scopes_supported":                               []string{"mcp:read", "mcp:write"},
		"client_id_metadata_document_supported":          true,
		"authorization_response_iss_parameter_supported": true,
	})
}

// HandleJWKS handles GET /.well-known/jwks.json.
func (s *OAuthServer) HandleJWKS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=300")
	writeJSON(w, http.StatusOK, map[string]any{
		"keys": []map[string]string{
			{
				"kty": "OKP",
				"crv": "Ed25519",
				"use": "sig",
				"alg": "EdDSA",
				"kid": s.keyID,
				"x":   base64.RawURLEncoding.EncodeToString(s.pubKey),
			},
		},
	})
}

func validateOAuthScope(raw string) (string, error) {
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) == 0 {
		return "mcp:read mcp:write", nil
	}
	seen := make(map[string]bool, len(fields))
	var out []string
	for _, sc := range fields {
		if !allowedOAuthScopes[sc] {
			return "", fmt.Errorf("unsupported scope %q", sc)
		}
		if !seen[sc] {
			seen[sc] = true
			out = append(out, sc)
		}
	}
	return strings.Join(out, " "), nil
}

// HandleRegister handles POST /oauth/register (RFC 7591 Dynamic Client Registration).
func (s *OAuthServer) HandleRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	var req struct {
		ClientName              string   `json:"client_name"`
		RedirectURIs            []string `json:"redirect_uris"`
		GrantTypes              []string `json:"grant_types"`
		ResponseTypes           []string `json:"response_types"`
		TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
		Scope                   string   `json:"scope"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxOAuthFormBodyBytes)).Decode(&req); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_client_metadata", "invalid JSON")
		return
	}
	if len(req.RedirectURIs) == 0 {
		writeOAuthError(w, http.StatusBadRequest, "invalid_redirect_uri", "at least one redirect_uri is required")
		return
	}
	for _, ru := range req.RedirectURIs {
		if err := s.ValidateAllowedRedirectURI(ru); err != nil {
			writeOAuthError(w, http.StatusBadRequest, "invalid_redirect_uri", err.Error())
			return
		}
	}

	scope, err := validateOAuthScope(req.Scope)
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_scope", err.Error())
		return
	}

	grantTypes := req.GrantTypes
	if len(grantTypes) == 0 {
		grantTypes = []string{"authorization_code", "refresh_token"}
	}
	respTypes := req.ResponseTypes
	if len(respTypes) == 0 {
		respTypes = []string{"code"}
	}
	authMethod := strings.TrimSpace(req.TokenEndpointAuthMethod)
	if authMethod == "" {
		authMethod = "none"
	}

	// Identical registrations (same metadata) reuse the existing public client and never
	// count toward any quota: Claude/ChatGPT re-registering is free, floods add no rows.
	regHash := dcrRegistrationHash(strings.TrimSpace(req.ClientName), req.RedirectURIs, grantTypes, respTypes, authMethod, scope)
	if existing, err := s.store.FindOAuthClientByRegistrationHash(r.Context(), regHash); err == nil {
		writeDCRResponse(w, existing)
		return
	} else if !errors.Is(err, ErrNotFound) {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to look up client")
		return
	}
	// New rows: per-IP and per-network (IPv4 /24, IPv6 /48) quotas, so one actor cannot
	// crowd out others; the global counter only raises an alert (blocking would recreate R7).
	ip := s.rateLimiter.ClientIP(r)
	if !s.rateLimiter.Allow("oauth:dcr:"+ip, 10, 15*time.Minute) {
		writeOAuthError(w, http.StatusTooManyRequests, "rate_limit_exceeded", "too many client registrations")
		return
	}
	netKey := NetworkKey(ip)
	if !s.rateLimiter.Allow("oauth:dcr:net:"+netKey, s.dcrPerNet, time.Hour) {
		writeOAuthError(w, http.StatusTooManyRequests, "rate_limit_exceeded", "too many client registrations from this network")
		return
	}
	_ = s.dcrAlert.Allow() // logs [cloud-alert] once per hour past the threshold; never blocks

	now := s.now().UTC()
	client := OAuthClient{
		RegistrationHash:        regHash,
		ClientID:                randomID("cli"),
		ClientName:              strings.TrimSpace(req.ClientName),
		RedirectURIs:            req.RedirectURIs,
		GrantTypes:              grantTypes,
		ResponseTypes:           respTypes,
		TokenEndpointAuthMethod: authMethod,
		Scope:                   scope,
		IsCIMD:                  false,
		CreatedAt:               now,
		UpdatedAt:               now,
	}
	if err := s.store.UpsertOAuthClient(r.Context(), client); err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to save client")
		return
	}
	writeDCRResponse(w, client)
}

func writeDCRResponse(w http.ResponseWriter, client OAuthClient) {
	writeJSON(w, http.StatusCreated, map[string]any{
		"client_id":                  client.ClientID,
		"client_name":                client.ClientName,
		"redirect_uris":              client.RedirectURIs,
		"grant_types":                client.GrantTypes,
		"response_types":             client.ResponseTypes,
		"token_endpoint_auth_method": client.TokenEndpointAuthMethod,
		"scope":                      client.Scope,
		"client_id_issued_at":        client.CreatedAt.Unix(),
	})
}

// dcrRegistrationHash fingerprints DCR metadata; list order is kept since it is part of
// what the client sent. Public clients (no secret) can safely share one row.
func dcrRegistrationHash(name string, redirects, grants, responses []string, authMethod, scope string) string {
	b, _ := json.Marshal([]any{name, redirects, grants, responses, authMethod, scope})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ValidateAllowedRedirectURI checks scheme/fragment rules plus the configured beta redirect host allowlist.
func (s *OAuthServer) ValidateAllowedRedirectURI(raw string) error {
	if err := ValidateRedirectURI(raw); err != nil {
		return err
	}
	if len(s.allowedRedirectHosts) == 0 || s.allowedRedirectHosts["*"] {
		return nil
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return err
	}
	host := strings.ToLower(u.Hostname())
	if s.allowedRedirectHosts[host] {
		return nil
	}
	return fmt.Errorf("redirect_uri host %q is not in beta allowlist", host)
}

// ValidateRedirectURI enforces the OAuth 2.1 allowlist:
// https:// (with host) or http://localhost / http://127.0.0.1 / http://[::1], no fragments.
func ValidateRedirectURI(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return errors.New("empty redirect_uri")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("malformed redirect_uri: %w", err)
	}
	if u.Fragment != "" {
		return errors.New("redirect_uri must not contain a fragment")
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return errors.New("redirect_uri missing host")
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		if host == "localhost" || host == "127.0.0.1" || host == "::1" {
			return nil
		}
		return errors.New("http redirect_uri only allowed for localhost/loopback")
	default:
		return fmt.Errorf("unsupported redirect_uri scheme %q", u.Scheme)
	}
}

func isCIMDClientID(clientID string) bool {
	u, err := url.Parse(clientID)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Scheme, "https") && u.Hostname() != "" && u.Path != "" && u.Path != "/"
}

// ResolveClient looks up a registered DCR client or resolves a CIMD URL with SSRF protection.
func (s *OAuthServer) ResolveClient(ctx context.Context, clientID string) (OAuthClient, error) {
	clientID = strings.TrimSpace(clientID)
	if clientID == "" {
		return OAuthClient{}, ErrNotFound
	}
	if !isCIMDClientID(clientID) {
		return s.store.GetOAuthClient(ctx, clientID)
	}

	if cached, err := s.store.GetOAuthClient(ctx, clientID); err == nil && cached.IsCIMD {
		if s.now().UTC().Sub(cached.UpdatedAt) < 15*time.Minute {
			return cached, nil
		}
	}

	if err := validateCIMDTargetURL(clientID); err != nil {
		return OAuthClient{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, clientID, nil)
	if err != nil {
		return OAuthClient{}, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := s.cimdClient.Do(req)
	if err != nil {
		return OAuthClient{}, fmt.Errorf("fetch CIMD metadata: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return OAuthClient{}, fmt.Errorf("CIMD metadata HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxCIMDResponseBytes+1))
	if err != nil {
		return OAuthClient{}, err
	}
	if len(body) > maxCIMDResponseBytes {
		return OAuthClient{}, errors.New("CIMD metadata exceeds size limit")
	}

	var doc struct {
		ClientID                string   `json:"client_id"`
		ClientName              string   `json:"client_name"`
		RedirectURIs            []string `json:"redirect_uris"`
		GrantTypes              []string `json:"grant_types"`
		ResponseTypes           []string `json:"response_types"`
		TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
		Scope                   string   `json:"scope"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return OAuthClient{}, fmt.Errorf("parse CIMD metadata: %w", err)
	}
	if doc.ClientID != clientID {
		return OAuthClient{}, errors.New("CIMD client_id mismatch")
	}
	if len(doc.RedirectURIs) == 0 {
		return OAuthClient{}, errors.New("CIMD missing redirect_uris")
	}
	for _, ru := range doc.RedirectURIs {
		if err := s.ValidateAllowedRedirectURI(ru); err != nil {
			return OAuthClient{}, fmt.Errorf("CIMD invalid redirect_uri: %w", err)
		}
	}

	scope, err := validateOAuthScope(doc.Scope)
	if err != nil {
		scope = "mcp:read mcp:write"
	}

	now := s.now().UTC()
	grantTypes := doc.GrantTypes
	if len(grantTypes) == 0 {
		grantTypes = []string{"authorization_code", "refresh_token"}
	}
	respTypes := doc.ResponseTypes
	if len(respTypes) == 0 {
		respTypes = []string{"code"}
	}
	authMethod := doc.TokenEndpointAuthMethod
	if authMethod == "" {
		authMethod = "none"
	}
	client := OAuthClient{
		ClientID:                clientID,
		ClientName:              strings.TrimSpace(doc.ClientName),
		RedirectURIs:            doc.RedirectURIs,
		GrantTypes:              grantTypes,
		ResponseTypes:           respTypes,
		TokenEndpointAuthMethod: authMethod,
		Scope:                   scope,
		IsCIMD:                  true,
		MetadataURL:             clientID,
		CreatedAt:               now,
		UpdatedAt:               now,
	}
	if err := s.store.UpsertOAuthClient(ctx, client); err != nil {
		return OAuthClient{}, err
	}
	return client, nil
}

func validateCIMDTargetURL(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("invalid CIMD url: %w", err)
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return errors.New("CIMD url must use https")
	}
	if u.User != nil {
		return errors.New("CIMD url must not contain userinfo")
	}
	host := strings.ToLower(u.Hostname())
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return errors.New("CIMD host blocked by SSRF policy")
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if isBlockedIP(ip) {
			return errors.New("CIMD IP blocked by SSRF policy")
		}
	}
	return nil
}

var blockedIPPrefixes = []netip.Prefix{
	// IPv4 non-global ranges (Ugo M6)
	netip.MustParsePrefix("0.0.0.0/8"),       // "this" network
	netip.MustParsePrefix("10.0.0.0/8"),      // RFC 1918
	netip.MustParsePrefix("100.64.0.0/10"),   // CGNAT / Tailscale
	netip.MustParsePrefix("127.0.0.0/8"),     // loopback
	netip.MustParsePrefix("169.254.0.0/16"),  // link-local / cloud metadata
	netip.MustParsePrefix("172.16.0.0/12"),   // RFC 1918
	netip.MustParsePrefix("192.0.0.0/24"),    // IETF protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),    // TEST-NET-1
	netip.MustParsePrefix("192.168.0.0/16"),  // RFC 1918
	netip.MustParsePrefix("198.18.0.0/15"),   // benchmarking
	netip.MustParsePrefix("198.51.100.0/24"), // TEST-NET-2
	netip.MustParsePrefix("203.0.113.0/24"),  // TEST-NET-3
	netip.MustParsePrefix("224.0.0.0/4"),     // multicast
	netip.MustParsePrefix("240.0.0.0/4"),     // reserved / broadcast
	// IPv6 non-global ranges
	netip.MustParsePrefix("::/128"),        // unspecified
	netip.MustParsePrefix("::1/128"),       // loopback
	netip.MustParsePrefix("64:ff9b::/96"),  // NAT64
	netip.MustParsePrefix("100::/64"),      // discard
	netip.MustParsePrefix("2001:db8::/32"), // documentation
	netip.MustParsePrefix("2002::/16"),     // 6to4
	netip.MustParsePrefix("fc00::/7"),      // unique local
	netip.MustParsePrefix("fe80::/10"),     // link-local
	netip.MustParsePrefix("ff00::/8"),      // multicast
}

func isBlockedIP(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() {
		return true
	}
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return true
	}
	for _, p := range blockedIPPrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func newSSRFSafeHTTPClient(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{Timeout: timeout}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			if len(ips) == 0 {
				return nil, errors.New("no IP addresses resolved")
			}
			var safeIP net.IP
			for _, ipAddr := range ips {
				addr, ok := netip.AddrFromSlice(ipAddr.IP)
				if !ok || isBlockedIP(addr) {
					return nil, fmt.Errorf("SSRF blocked resolved IP %s", ipAddr.IP.String())
				}
				if safeIP == nil {
					safeIP = ipAddr.IP
				}
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(safeIP.String(), port))
		},
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

var consentTmpl = template.Must(template.New("consent").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>Authorize {{.ClientName}} — Memtwig Cloud</title>
` + authPageStyle + `
</head>
<body>
` + authPageHeader + `
  <section class="box box-wide">
    <h1>Connect {{.ClientName}}</h1>
    <p class="lead">Review the access requested for your Memtwig Cloud workspace.</p>
    <div class="banner"><strong>Unverified app</strong> — redirects to <code>{{.RedirectHost}}</code></div>
    <div class="details">
      <div class="detail-row">
        <span class="detail-label">Account</span>
        <span class="detail-val">{{.UserEmail}}</span>
      </div>
      <div class="detail-row">
        <span class="detail-label">Permissions</span>
        <span class="detail-val"><code>{{.Scope}}</code></span>
      </div>
    </div>
    <form method="POST" action="/oauth/authorize">
      <input type="hidden" name="csrf_token" value="{{.CSRFToken}}">
      <input type="hidden" name="client_id" value="{{.ClientID}}">
      <input type="hidden" name="redirect_uri" value="{{.RedirectURI}}">
      <input type="hidden" name="response_type" value="code">
      <input type="hidden" name="scope" value="{{.Scope}}">
      <input type="hidden" name="state" value="{{.State}}">
      <input type="hidden" name="resource" value="{{.Resource}}">
      <input type="hidden" name="code_challenge" value="{{.CodeChallenge}}">
      <input type="hidden" name="code_challenge_method" value="S256">
      <div class="actions-row">
        <button type="submit" name="decision" value="deny" class="secondary">Deny</button>
        <button type="submit" name="decision" value="approve" class="primary">Approve</button>
      </div>
    </form>
  </section>
` + authPageFooter + `
</body>
</html>`))

// HandleAuthorize handles GET and POST /oauth/authorize.
func (s *OAuthServer) HandleAuthorize(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, maxOAuthFormBodyBytes)
		if err := r.ParseForm(); err != nil {
			writeOAuthError(w, http.StatusBadRequest, "invalid_request", "invalid form body")
			return
		}
	}

	param := func(key string) string {
		if r.Method == http.MethodPost {
			return strings.TrimSpace(r.FormValue(key))
		}
		return strings.TrimSpace(r.URL.Query().Get(key))
	}

	responseType := param("response_type")
	clientID := param("client_id")
	redirectURI := param("redirect_uri")
	rawScope := param("scope")
	state := param("state")
	resource := param("resource")
	codeChallenge := param("code_challenge")
	codeChallengeMethod := param("code_challenge_method")

	if responseType != "code" {
		writeOAuthError(w, http.StatusBadRequest, "unsupported_response_type", "response_type must be code")
		return
	}
	if codeChallengeMethod != "S256" || len(codeChallenge) < 43 || len(codeChallenge) > 128 {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "PKCE S256 code_challenge is required")
		return
	}
	if resource == "" {
		resource = s.resourceURL
	} else if !s.acceptsResource(resource) {
		writeOAuthError(w, http.StatusBadRequest, "invalid_target", "resource mismatch")
		return
	} else {
		resource = strings.TrimRight(resource, "/")
	}

	// Authenticate web session BEFORE resolving CIMD URLs so unauthenticated requests cannot trigger outbound fetches (Ugo M6).
	if s.sessions == nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "session manager unavailable")
		return
	}
	u, t, _, err := s.sessions.AuthenticateRequest(r)
	if err != nil {
		if s.loginURL != "" && r.Method == http.MethodGet {
			next := ValidateSafeRedirect(r.URL.RequestURI())
			if next == "" {
				next = "/oauth/authorize"
			}
			http.Redirect(w, r, s.loginURL+"?next="+url.QueryEscape(next), http.StatusFound)
			return
		}
		writeOAuthError(w, http.StatusUnauthorized, "login_required", "authenticate with passkey or magic link first")
		return
	}

	if isCIMDClientID(clientID) {
		if !s.rateLimiter.Allow("oauth:cimd:"+u.ID, 15, 15*time.Minute) {
			writeOAuthError(w, http.StatusTooManyRequests, "rate_limit_exceeded", "too many CIMD fetches")
			return
		}
	}

	client, err := s.ResolveClient(r.Context(), clientID)
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_client", "unknown or invalid client_id")
		return
	}
	if !containsString(client.RedirectURIs, redirectURI) {
		writeOAuthError(w, http.StatusBadRequest, "invalid_redirect_uri", "redirect_uri does not match registered client")
		return
	}
	// Re-check the beta allowlist on every authorize: stored DCR rows and cached CIMD
	// documents may predate the allowlist or a tightened MEMTWIG_CLOUD config (Ugo R1).
	if err := s.ValidateAllowedRedirectURI(redirectURI); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_redirect_uri", err.Error())
		return
	}

	scope := rawScope
	if scope == "" {
		scope = client.Scope
	}
	validatedScope, err := validateOAuthScope(scope)
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_scope", err.Error())
		return
	}

	if r.Method == http.MethodGet {
		csrfToken := randomToken(24)
		http.SetCookie(w, &http.Cookie{
			Name:     oauthCSRFCookieName,
			Value:    csrfToken,
			Path:     "/oauth/authorize",
			MaxAge:   600,
			HttpOnly: true,
			Secure:   s.secureCookie,
			SameSite: http.SameSiteLaxMode,
		})
		redirHost := redirectURI
		if ru, pErr := url.Parse(redirectURI); pErr == nil && ru.Host != "" {
			redirHost = ru.Scheme + "://" + ru.Host
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", consentCSP(redirectURI))
		_ = consentTmpl.Execute(w, map[string]string{
			"ClientName":    nonEmpty(client.ClientName, client.ClientID),
			"RedirectHost":  redirHost,
			"UserEmail":     u.Email,
			"Scope":         validatedScope,
			"CSRFToken":     csrfToken,
			"ClientID":      client.ClientID,
			"RedirectURI":   redirectURI,
			"State":         state,
			"Resource":      resource,
			"CodeChallenge": codeChallenge,
		})
		return
	}

	// POST consent submission: verify Origin + CSRF double-submit token.
	if !s.sessions.CheckOrigin(r) {
		writeOAuthError(w, http.StatusForbidden, "invalid_request", "origin not allowed")
		return
	}
	csrfCookie, err := r.Cookie(oauthCSRFCookieName)
	csrfForm := param("csrf_token")
	if err != nil || csrfCookie.Value == "" || subtle.ConstantTimeCompare([]byte(csrfCookie.Value), []byte(csrfForm)) != 1 {
		writeOAuthError(w, http.StatusForbidden, "invalid_request", "invalid CSRF token")
		return
	}

	decision := param("decision")
	if decision != "approve" {
		redirectWithQuery(w, r, redirectURI, url.Values{
			"error": {"access_denied"},
			"state": {state},
		})
		return
	}

	now := s.now().UTC()
	rawCode := randomToken(32)
	authCode := OAuthAuthCode{
		CodeHash:            hashToken(rawCode),
		ClientID:            client.ClientID,
		UserID:              u.ID,
		TenantID:            t.ID,
		RedirectURI:         redirectURI,
		Scope:               validatedScope,
		Resource:            resource,
		CodeChallenge:       codeChallenge,
		CodeChallengeMethod: "S256",
		ExpiresAt:           now.Add(s.authCodeTTL),
		CreatedAt:           now,
	}
	if err := s.store.CreateOAuthAuthCode(r.Context(), authCode); err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to issue authorization code")
		return
	}

	// RFC 9207: tell the client which issuer produced the response (mix-up defence).
	q := url.Values{"code": {rawCode}, "iss": {s.issuer}}
	if state != "" {
		q.Set("state", state)
	}
	redirectWithQuery(w, r, redirectURI, q)
}

// HandleToken handles POST /oauth/token (authorization_code and refresh_token grants).
func (s *OAuthServer) HandleToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	if !s.rateLimiter.Allow("oauth:token:"+s.rateLimiter.ClientIP(r), 60, 15*time.Minute) {
		writeOAuthError(w, http.StatusTooManyRequests, "rate_limit_exceeded", "too many token requests")
		return
	}
	params, err := parseTokenRequest(w, r)
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")

	switch params.Get("grant_type") {
	case "authorization_code":
		s.handleAuthCodeGrant(w, r, params)
	case "refresh_token":
		s.handleRefreshTokenGrant(w, r, params)
	default:
		writeOAuthError(w, http.StatusBadRequest, "unsupported_grant_type", "supported grants: authorization_code, refresh_token")
	}
}

func (s *OAuthServer) handleAuthCodeGrant(w http.ResponseWriter, r *http.Request, params url.Values) {
	rawCode := strings.TrimSpace(params.Get("code"))
	clientID := strings.TrimSpace(params.Get("client_id"))
	redirectURI := strings.TrimSpace(params.Get("redirect_uri"))
	codeVerifier := strings.TrimSpace(params.Get("code_verifier"))
	resource := strings.TrimSpace(params.Get("resource"))

	if rawCode == "" || clientID == "" || redirectURI == "" || codeVerifier == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "code, client_id, redirect_uri, and code_verifier are required")
		return
	}

	now := s.now().UTC()
	code, err := s.store.ConsumeOAuthAuthCode(r.Context(), hashToken(rawCode), now)
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "invalid, expired, or already used authorization code")
		return
	}

	if code.ClientID != clientID || code.RedirectURI != redirectURI {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "client_id or redirect_uri mismatch")
		return
	}
	if resource != "" && strings.TrimRight(resource, "/") != strings.TrimRight(code.Resource, "/") {
		writeOAuthError(w, http.StatusBadRequest, "invalid_target", "resource mismatch")
		return
	}
	if !verifyPKCES256(codeVerifier, code.CodeChallenge) {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "PKCE verification failed")
		return
	}

	// Start the 14-day trial on first chat connect (OAuth token issuance).
	_ = s.store.ActivateTrialIfPending(r.Context(), code.TenantID, now)

	accessToken, err := s.MintAccessToken(code.UserID, code.TenantID, code.Scope, code.Resource)
	if err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to sign access token")
		return
	}

	rawRefresh := randomToken(32)
	rt := OAuthRefreshToken{
		TokenHash: hashToken(rawRefresh),
		FamilyID:  randomID("fam"),
		ClientID:  code.ClientID,
		UserID:    code.UserID,
		TenantID:  code.TenantID,
		Scope:     code.Scope,
		Resource:  code.Resource,
		ExpiresAt: now.Add(s.refreshTokenTTL),
		CreatedAt: now,
	}
	if err := s.store.CreateOAuthRefreshToken(r.Context(), rt); err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to issue refresh token")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"access_token":  accessToken,
		"token_type":    "Bearer",
		"expires_in":    int(s.accessTokenTTL.Seconds()),
		"refresh_token": rawRefresh,
		"scope":         code.Scope,
	})
}

func (s *OAuthServer) handleRefreshTokenGrant(w http.ResponseWriter, r *http.Request, params url.Values) {
	rawRefresh := strings.TrimSpace(params.Get("refresh_token"))
	clientID := strings.TrimSpace(params.Get("client_id"))
	resource := strings.TrimSpace(params.Get("resource"))

	if rawRefresh == "" || clientID == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "refresh_token and client_id are required")
		return
	}

	now := s.now().UTC()
	oldHash := hashToken(rawRefresh)
	nextRaw := randomToken(32)
	nextTok := OAuthRefreshToken{
		TokenHash: hashToken(nextRaw),
		ExpiresAt: now.Add(s.refreshTokenTTL),
		CreatedAt: now,
	}
	old, err := s.store.RotateOAuthRefreshToken(r.Context(), oldHash, clientID, resource, nextTok, s.refreshGrace, now)
	if errors.Is(err, ErrConcurrentRefresh) {
		// Inside the grace window: replay the pair already issued for this token (idempotent).
		if rp, ok := s.lookupReplay(oldHash, clientID); ok {
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusOK, map[string]any{
				"access_token":  rp.accessToken,
				"token_type":    "Bearer",
				"expires_in":    int(s.accessTokenTTL.Seconds()),
				"refresh_token": rp.refreshToken,
				"scope":         rp.scope,
			})
			return
		}
	}
	switch {
	case errors.Is(err, ErrClientMismatch):
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "client_id mismatch")
		return
	case errors.Is(err, ErrResourceMismatch):
		writeOAuthError(w, http.StatusBadRequest, "invalid_target", "resource mismatch")
		return
	case errors.Is(err, ErrConcurrentRefresh):
		writeOAuthError(w, http.StatusConflict, "temporarily_unavailable", "concurrent refresh in progress; retry with latest token")
		return
	case errors.Is(err, ErrTokenReuseDetected):
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "refresh token reuse detected; session family revoked")
		return
	case err != nil:
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "invalid or expired refresh token")
		return
	}

	accessToken, err := s.MintAccessToken(old.UserID, old.TenantID, old.Scope, old.Resource)
	if err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to sign access token")
		return
	}
	s.storeReplay(oldHash, refreshReplay{
		clientID:     clientID,
		accessToken:  accessToken,
		refreshToken: nextRaw,
		scope:        old.Scope,
		expiresAt:    now.Add(s.refreshGrace),
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"access_token":  accessToken,
		"token_type":    "Bearer",
		"expires_in":    int(s.accessTokenTTL.Seconds()),
		"refresh_token": nextRaw,
		"scope":         old.Scope,
	})
}

// HandleRevoke handles POST /oauth/revoke (RFC 7009).
func (s *OAuthServer) HandleRevoke(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	params, err := parseTokenRequest(w, r)
	if err == nil {
		if tok := strings.TrimSpace(params.Get("token")); tok != "" {
			_ = s.store.RevokeOAuthRefreshToken(r.Context(), hashToken(tok), s.now().UTC())
		}
	}
	w.WriteHeader(http.StatusOK)
}

func verifyPKCES256(verifier, expectedChallenge string) bool {
	if len(verifier) < 43 || len(verifier) > 128 {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	computed := base64.RawURLEncoding.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(computed), []byte(expectedChallenge)) == 1
}

func parseTokenRequest(w http.ResponseWriter, r *http.Request) (url.Values, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxOAuthFormBodyBytes)
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if strings.HasPrefix(ct, "application/json") {
		var m map[string]string
		if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
			return nil, errors.New("invalid JSON body")
		}
		v := url.Values{}
		for k, val := range m {
			v.Set(k, val)
		}
		return v, nil
	}
	if err := r.ParseForm(); err != nil {
		return nil, errors.New("invalid form body")
	}
	return r.PostForm, nil
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

func redirectWithQuery(w http.ResponseWriter, r *http.Request, base string, extra url.Values) {
	u, err := url.Parse(base)
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_redirect_uri", "malformed redirect_uri")
		return
	}
	q := u.Query()
	for k, vals := range extra {
		for _, v := range vals {
			if v != "" {
				q.Set(k, v)
			}
		}
	}
	u.RawQuery = q.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}

func writeOAuthError(w http.ResponseWriter, status int, code, desc string) {
	writeJSON(w, status, map[string]string{
		"error":             code,
		"error_description": desc,
	})
}

// consentCSP builds the consent page CSP. Approve/Deny POST to /oauth/authorize and the
// server answers 302 to the (already allowlisted) redirect_uri; Chrome applies form-action
// to that redirect too, so the redirect origin must be listed or the chat connector never
// reaches its callback (Vera V1).
func consentCSP(redirectURI string) string {
	formAction := "'self'"
	if ru, err := url.Parse(redirectURI); err == nil && (ru.Scheme == "https" || ru.Scheme == "http") && ru.Host != "" &&
		!strings.ContainsAny(ru.Host, " ;,'\"\t\r\n") {
		formAction += " " + ru.Scheme + "://" + ru.Host
	}
	return "default-src 'none'; style-src 'unsafe-inline'; form-action " + formAction + "; frame-ancestors 'none'"
}
