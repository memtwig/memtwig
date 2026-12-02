package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	DefaultSessionCookieName = "memtwig_session"
	DefaultSessionTTL        = 30 * 24 * time.Hour
	DefaultMagicLinkTTL      = 15 * time.Minute
)

// Mailer delivers transactional authentication emails (magic links for bootstrap/recovery).
// Production wires this to Resend or SMTP on mail.memtwig.com.
type Mailer interface {
	SendMagicLink(ctx context.Context, email, linkURL, purpose string) error
}

// LogMailer is a safe fallback mailer for local development.
type LogMailer struct{}

func (LogMailer) SendMagicLink(_ context.Context, email, linkURL, purpose string) error {
	log.Printf("[cloud-mailer] purpose=%s email=%s url=%s", purpose, email, linkURL)
	return nil
}

type SessionManagerConfig struct {
	Store        ControlPlaneStore
	Tenants      *TenantManager
	Mailer       Mailer
	AppBaseURL   string
	CookieName   string
	CookieDomain string
	SecureCookie bool
	SessionTTL   time.Duration
	MagicLinkTTL time.Duration
	MaxTenants   int
	Now          func() time.Time
}

type SessionManager struct {
	store        ControlPlaneStore
	tenants      *TenantManager
	mailer       Mailer
	appBaseURL   string
	cookieName   string
	cookieDomain string
	secureCookie bool
	sessionTTL   time.Duration
	magicLinkTTL time.Duration
	maxTenants   int
	now          func() time.Time
}

func NewSessionManager(cfg SessionManagerConfig) (*SessionManager, error) {
	if cfg.Store == nil {
		return nil, errors.New("Store is required")
	}
	cookieName := strings.TrimSpace(cfg.CookieName)
	if cookieName == "" {
		cookieName = DefaultSessionCookieName
	}
	sessTTL := cfg.SessionTTL
	if sessTTL <= 0 {
		sessTTL = DefaultSessionTTL
	}
	mlTTL := cfg.MagicLinkTTL
	if mlTTL <= 0 {
		mlTTL = DefaultMagicLinkTTL
	}
	maxTenants := cfg.MaxTenants
	if maxTenants <= 0 {
		maxTenants = DefaultMaxTenants
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	mailer := cfg.Mailer
	if mailer == nil {
		mailer = LogMailer{}
	}
	return &SessionManager{
		store:        cfg.Store,
		tenants:      cfg.Tenants,
		mailer:       mailer,
		appBaseURL:   strings.TrimRight(strings.TrimSpace(cfg.AppBaseURL), "/"),
		cookieName:   cookieName,
		cookieDomain: strings.TrimSpace(cfg.CookieDomain),
		secureCookie: cfg.SecureCookie,
		sessionTTL:   sessTTL,
		magicLinkTTL: mlTTL,
		maxTenants:   maxTenants,
		now:          nowFn,
	}, nil
}

func (m *SessionManager) CreateSession(ctx context.Context, w http.ResponseWriter, userID, tenantID string) (string, WebSession, error) {
	now := m.now().UTC()
	rawToken := randomToken(32)
	sess := WebSession{
		TokenHash:  hashToken(rawToken),
		UserID:     userID,
		TenantID:   tenantID,
		ExpiresAt:  now.Add(m.sessionTTL),
		CreatedAt:  now,
		LastSeenAt: now,
	}
	if err := m.store.CreateWebSession(ctx, sess); err != nil {
		return "", WebSession{}, err
	}
	if w != nil {
		http.SetCookie(w, &http.Cookie{
			Name:     m.cookieName,
			Value:    rawToken,
			Path:     "/",
			Domain:   m.cookieDomain,
			Expires:  sess.ExpiresAt,
			MaxAge:   int(m.sessionTTL.Seconds()),
			HttpOnly: true,
			Secure:   m.secureCookie,
			SameSite: http.SameSiteLaxMode,
		})
	}
	return rawToken, sess, nil
}

func (m *SessionManager) ClearSession(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(m.cookieName); err == nil && c.Value != "" {
		_ = m.store.RevokeWebSession(ctx, hashToken(c.Value), m.now().UTC())
	}
	if w != nil {
		http.SetCookie(w, &http.Cookie{
			Name:     m.cookieName,
			Value:    "",
			Path:     "/",
			Domain:   m.cookieDomain,
			MaxAge:   -1,
			Expires:  time.Unix(0, 0).UTC(),
			HttpOnly: true,
			Secure:   m.secureCookie,
			SameSite: http.SameSiteLaxMode,
		})
	}
}

func (m *SessionManager) AuthenticateRequest(r *http.Request) (User, Tenant, WebSession, error) {
	c, err := r.Cookie(m.cookieName)
	if err != nil || strings.TrimSpace(c.Value) == "" {
		return User{}, Tenant{}, WebSession{}, ErrUnauthorized
	}
	now := m.now().UTC()
	sess, err := m.store.GetWebSession(r.Context(), hashToken(c.Value), now)
	if err != nil {
		return User{}, Tenant{}, WebSession{}, ErrUnauthorized
	}
	u, err := m.store.GetUserByID(r.Context(), sess.UserID)
	if err != nil {
		return User{}, Tenant{}, WebSession{}, ErrUnauthorized
	}
	t, err := m.store.GetTenantByID(r.Context(), sess.TenantID)
	if err != nil {
		return User{}, Tenant{}, WebSession{}, ErrUnauthorized
	}
	if t.Status == "suspended" || t.Status == "deleted" {
		return User{}, Tenant{}, WebSession{}, ErrUnauthorized
	}
	_ = m.store.TouchWebSession(r.Context(), sess.TokenHash, now)
	return u, t, sess, nil
}

// HandleMagicLinkRequest handles POST /api/v1/auth/magic-link/request.
func (m *SessionManager) HandleMagicLinkRequest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	var req struct {
		Email   string `json:"email"`
		Purpose string `json:"purpose"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_json")
		return
	}
	email := normalizeEmail(req.Email)
	if email == "" || !strings.Contains(email, "@") {
		writeJSONError(w, http.StatusBadRequest, "invalid_email")
		return
	}

	purpose := strings.ToLower(strings.TrimSpace(req.Purpose))
	var userID string
	u, err := m.store.GetUserByEmail(r.Context(), email)
	if err == nil {
		userID = u.ID
		if purpose != "recovery" {
			purpose = "login"
		}
	} else if errors.Is(err, ErrNotFound) {
		count, cErr := m.store.CountBillableTenants(r.Context())
		if cErr != nil {
			writeJSONError(w, http.StatusInternalServerError, "store_error")
			return
		}
		if m.maxTenants > 0 && count >= m.maxTenants {
			writeJSONError(w, http.StatusServiceUnavailable, "beta_capacity_reached")
			return
		}
		purpose = "signup"
	} else {
		writeJSONError(w, http.StatusInternalServerError, "store_error")
		return
	}

	now := m.now().UTC()
	rawToken := randomToken(32)
	ml := MagicLink{
		TokenHash: hashToken(rawToken),
		Email:     email,
		UserID:    userID,
		Purpose:   purpose,
		ExpiresAt: now.Add(m.magicLinkTTL),
		CreatedAt: now,
	}
	if err := m.store.CreateMagicLink(r.Context(), ml); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "store_error")
		return
	}

	base := m.appBaseURL
	if base == "" {
		base = "https://app.memtwig.com"
	}
	verifyURL := fmt.Sprintf("%s/api/v1/auth/magic-link/verify?token=%s", base, url.QueryEscape(rawToken))
	if err := m.mailer.SendMagicLink(r.Context(), email, verifyURL, purpose); err != nil {
		writeJSONError(w, http.StatusBadGateway, "mail_delivery_failed")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "sent",
		"purpose": purpose,
	})
}

// HandleMagicLinkVerify handles GET /api/v1/auth/magic-link/verify?token=...
func (m *SessionManager) HandleMagicLinkVerify(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	rawToken := strings.TrimSpace(r.URL.Query().Get("token"))
	if rawToken == "" {
		writeJSONError(w, http.StatusBadRequest, "missing_token")
		return
	}

	now := m.now().UTC()
	ml, err := m.store.ConsumeMagicLink(r.Context(), hashToken(rawToken), now)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "invalid_or_expired_magic_link")
		return
	}

	var u User
	var t Tenant
	if ml.UserID != "" {
		u, err = m.store.GetUserByID(r.Context(), ml.UserID)
		if err != nil {
			writeJSONError(w, http.StatusUnauthorized, "user_not_found")
			return
		}
		t, err = m.store.GetTenantByOwner(r.Context(), u.ID)
		if err != nil {
			writeJSONError(w, http.StatusUnauthorized, "tenant_not_found")
			return
		}
	} else {
		u, t, err = m.store.CreateUserWithTenant(r.Context(), ml.Email, "", m.maxTenants, now)
		if errors.Is(err, ErrBetaCapacityReached) {
			writeJSONError(w, http.StatusServiceUnavailable, "beta_capacity_reached")
			return
		}
		if err != nil && !errors.Is(err, ErrAlreadyExists) {
			writeJSONError(w, http.StatusInternalServerError, "store_error")
			return
		}
	}

	_ = m.store.MarkUserEmailVerified(r.Context(), u.ID, now)
	if m.tenants != nil {
		if err := m.tenants.EnsureTenant(r.Context(), t.ID); err != nil {
			writeJSONError(w, http.StatusInternalServerError, "tenant_init_failed")
			return
		}
	}

	if _, _, err := m.CreateSession(r.Context(), w, u.ID, t.ID); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "session_create_failed")
		return
	}

	if redir := strings.TrimSpace(r.URL.Query().Get("redirect")); redir != "" && strings.HasPrefix(redir, "/") && !strings.HasPrefix(redir, "//") {
		http.Redirect(w, r, redir, http.StatusFound)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"user":   u,
		"tenant": t,
	})
}

// HandleLogout handles POST /api/v1/auth/logout.
func (m *SessionManager) HandleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	m.ClearSession(r.Context(), w, r)
	writeJSON(w, http.StatusOK, map[string]string{"status": "logged_out"})
}

// HandleMe handles GET /api/v1/auth/me.
func (m *SessionManager) HandleMe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	u, t, _, err := m.AuthenticateRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	creds, _ := m.store.ListWebAuthnCredentialsByUser(r.Context(), u.ID)
	writeJSON(w, http.StatusOK, map[string]any{
		"user":           u,
		"tenant":         t,
		"passkeys_count": len(creds),
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]string{"error": code})
}
