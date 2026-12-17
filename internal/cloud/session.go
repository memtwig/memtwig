package cloud

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/mail"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

const (
	DefaultSessionCookieName = "__Host-memtwig_session"
	DefaultSessionTTL        = 30 * 24 * time.Hour
	DefaultMagicLinkTTL      = 15 * time.Minute

	SignupModeOpen       = "open"
	SignupModeInviteOnly = "invite_only"

	InviteRequiredMessage = "Memtwig Cloud is currently in closed beta. An invite code is required to sign up."
	InvalidInviteMessage  = "This invite code is invalid, expired, or has already been used."
)

type SessionManagerConfig struct {
	Store          ControlPlaneStore
	Tenants        *TenantManager
	Mailer         Mailer
	RateLimiter    *RateLimiter
	AppBaseURL     string
	AllowedOrigins []string
	CookieName     string
	SecureCookie   bool
	SessionTTL     time.Duration
	MagicLinkTTL   time.Duration
	MaxTenants     int
	// SignupMode controls whether unknown emails can sign up freely ("open", default)
	// or require an allowlisted email / valid invite code ("invite_only").
	SignupMode          string
	AllowedSignupEmails []string
	StaticInviteCodes   []string
	// Signup caps apply only to magic links for unknown emails; logins and recovery for
	// registered emails are never globally capped (Ugo R7). 0 = default, <0 = off.
	MaxSignupsPerHour       int
	MaxSignupsPerNetPerHour int
	Now                     func() time.Time
}

type SessionManager struct {
	store               ControlPlaneStore
	tenants             *TenantManager
	mailer              Mailer
	rateLimiter         *RateLimiter
	appBaseURL          string
	allowedOrigins      map[string]bool
	cookieName          string
	secureCookie        bool
	sessionTTL          time.Duration
	magicLinkTTL        time.Duration
	maxTenants          int
	signupMode          string
	allowedSignupEmails map[string]bool
	staticInviteCodes   []string
	signupCap           *GlobalCap
	signupsPerNet       int
	signupDropped       *AlertCounter
	now                 func() time.Time
}

func NewSessionManager(cfg SessionManagerConfig) (*SessionManager, error) {
	if cfg.Store == nil {
		return nil, errors.New("Store is required")
	}
	cookieName := strings.TrimSpace(cfg.CookieName)
	if cookieName == "" {
		if cfg.SecureCookie {
			cookieName = DefaultSessionCookieName
		} else {
			cookieName = "memtwig_session"
		}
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
	appBase := strings.TrimRight(strings.TrimSpace(cfg.AppBaseURL), "/")
	allowedOrigins := make(map[string]bool)
	if appBase != "" {
		if u, err := url.Parse(appBase); err == nil && u.Scheme != "" && u.Host != "" {
			allowedOrigins[strings.ToLower(u.Scheme+"://"+u.Host)] = true
		}
	}
	for _, o := range cfg.AllowedOrigins {
		if u, err := url.Parse(strings.TrimSpace(o)); err == nil && u.Scheme != "" && u.Host != "" {
			allowedOrigins[strings.ToLower(u.Scheme+"://"+u.Host)] = true
		}
	}
	signupMode := strings.ToLower(strings.TrimSpace(cfg.SignupMode))
	if signupMode == "" {
		signupMode = SignupModeOpen
	}
	if signupMode != SignupModeOpen && signupMode != SignupModeInviteOnly {
		return nil, fmt.Errorf("invalid SignupMode %q (must be %q or %q)", cfg.SignupMode, SignupModeOpen, SignupModeInviteOnly)
	}
	allowedEmails := make(map[string]bool, len(cfg.AllowedSignupEmails))
	for _, e := range cfg.AllowedSignupEmails {
		if norm := normalizeEmail(e); norm != "" {
			allowedEmails[norm] = true
		}
	}
	staticCodes := make([]string, 0, len(cfg.StaticInviteCodes))
	for _, c := range cfg.StaticInviteCodes {
		if trimmed := strings.TrimSpace(c); trimmed != "" {
			staticCodes = append(staticCodes, trimmed)
		}
	}
	signupLimit := cfg.MaxSignupsPerHour
	if signupLimit == 0 {
		signupLimit = DefaultMaxSignupsPerHour
	}
	perNet := cfg.MaxSignupsPerNetPerHour
	if perNet == 0 {
		perNet = DefaultMaxSignupsPerNetPerHour
	}
	return &SessionManager{
		signupCap:           NewGlobalCap("signup_mails", signupLimit, time.Hour, nowFn),
		signupsPerNet:       perNet,
		signupDropped:       NewAlertCounter("signup_mail_suppressed", time.Hour, nowFn),
		store:               cfg.Store,
		tenants:             cfg.Tenants,
		mailer:              cfg.Mailer,
		rateLimiter:         cfg.RateLimiter,
		appBaseURL:          appBase,
		allowedOrigins:      allowedOrigins,
		cookieName:          cookieName,
		secureCookie:        cfg.SecureCookie,
		sessionTTL:          sessTTL,
		magicLinkTTL:        mlTTL,
		maxTenants:          maxTenants,
		signupMode:          signupMode,
		allowedSignupEmails: allowedEmails,
		staticInviteCodes:   staticCodes,
		now:                 nowFn,
	}, nil
}

// SignupMode returns the active signup mode ("open" or "invite_only").
func (m *SessionManager) SignupMode() string {
	if m == nil || m.signupMode == "" {
		return SignupModeOpen
	}
	return m.signupMode
}

func (m *SessionManager) isAllowedSignupEmail(email string) bool {
	return m.allowedSignupEmails[normalizeEmail(email)]
}

func (m *SessionManager) matchesStaticInviteCode(code string) bool {
	trimmed := strings.TrimSpace(code)
	if trimmed == "" || len(m.staticInviteCodes) == 0 {
		return false
	}
	matched := 0
	candidate := []byte(trimmed)
	for _, allowed := range m.staticInviteCodes {
		matched |= subtle.ConstantTimeCompare(candidate, []byte(allowed))
	}
	return matched == 1
}

// CheckOrigin validates Origin / Sec-Fetch-Site headers on cookie-authenticated state-changing requests.
func (m *SessionManager) CheckOrigin(r *http.Request) bool {
	sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")))
	if sfs == "cross-site" {
		return false
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return false
	}
	norm := strings.ToLower(u.Scheme + "://" + u.Host)
	if len(m.allowedOrigins) > 0 {
		return m.allowedOrigins[norm]
	}
	return strings.EqualFold(u.Host, r.Host)
}

// ValidateSafeRedirect accepts only clean relative paths starting with "/" (never "//", "/\", or containing "\").
func ValidateSafeRedirect(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || !strings.HasPrefix(raw, "/") {
		return ""
	}
	if strings.HasPrefix(raw, "//") || strings.Contains(raw, "\\") {
		return ""
	}
	for _, ch := range raw {
		if ch < 0x20 || ch == 0x7f {
			return ""
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "" || u.Host != "" || u.Opaque != "" {
		return ""
	}
	return raw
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
		// Host-only cookie (__Host- when Secure): no Domain attribute, Path=/.
		http.SetCookie(w, &http.Cookie{
			Name:     m.cookieName,
			Value:    rawToken,
			Path:     "/",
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
	if t.IsSuspendedOrDeleted() {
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
	// The /login page posts a plain HTML form; API clients post JSON. Form users get an
	// HTML page with a readable message instead of a raw JSON error.
	isForm := strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded")
	var req struct {
		Email      string `json:"email"`
		Purpose    string `json:"purpose"`
		Redirect   string `json:"redirect"`
		InviteCode string `json:"invite_code"`
	}
	fail := func(status int, code string) {
		if isForm {
			// Keep the OAuth resume path so a retry from the error page still returns to authorize.
			writeLoginPage(w, status, loginFailureData(req.Email, req.Redirect, req.InviteCode, code, loginErrorMessage(code)))
			return
		}
		writeJSONError(w, status, code)
	}
	failWithMessage := func(status int, code, message string) {
		if isForm {
			writeLoginPage(w, status, loginFailureData(req.Email, req.Redirect, req.InviteCode, code, message))
			return
		}
		writeJSONErrorMessage(w, status, code, message)
	}
	if m.mailer == nil {
		fail(http.StatusServiceUnavailable, "mailer_not_configured")
		return
	}
	if !m.rateLimiter.Allow("ml:ip:"+m.rateLimiter.ClientIP(r), 10, 15*time.Minute) {
		fail(http.StatusTooManyRequests, "rate_limit_exceeded")
		return
	}

	if isForm {
		if !m.CheckOrigin(r) {
			fail(http.StatusForbidden, "origin_not_allowed")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
		if err := r.ParseForm(); err != nil {
			fail(http.StatusBadRequest, "invalid_form")
			return
		}
		req.Email = r.PostFormValue("email")
		req.Redirect = r.PostFormValue("redirect")
		req.InviteCode = r.PostFormValue("invite_code")
	} else if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		fail(http.StatusBadRequest, "invalid_json")
		return
	}
	email := normalizeEmail(req.Email)
	if !validLoginEmail(email) {
		fail(http.StatusBadRequest, "invalid_email")
		return
	}
	if !m.rateLimiter.Allow("ml:email:"+email, 3, 15*time.Minute) {
		fail(http.StatusTooManyRequests, "rate_limit_exceeded")
		return
	}

	purpose := strings.ToLower(strings.TrimSpace(req.Purpose))
	var userID string
	var inviteCodeToStore string
	now := m.now().UTC()
	u, err := m.store.GetUserByEmail(r.Context(), email)
	if err == nil {
		userID = u.ID
		if purpose != "recovery" {
			purpose = "login"
		}
	} else if errors.Is(err, ErrNotFound) {
		if m.signupMode == SignupModeInviteOnly && !m.isAllowedSignupEmail(email) {
			code := strings.TrimSpace(req.InviteCode)
			if code == "" {
				failWithMessage(http.StatusForbidden, "invite_required", InviteRequiredMessage)
				return
			}
			if m.matchesStaticInviteCode(code) {
				inviteCodeToStore = code
			} else {
				if _, vErr := m.store.ValidateInvite(r.Context(), code, email, now); vErr != nil {
					if errors.Is(vErr, ErrNotFound) || errors.Is(vErr, ErrExpired) || errors.Is(vErr, ErrAlreadyConsumed) || errors.Is(vErr, ErrInviteInvalid) {
						failWithMessage(http.StatusForbidden, "invalid_invite", InvalidInviteMessage)
						return
					}
					fail(http.StatusInternalServerError, "store_error")
					return
				}
				inviteCodeToStore = code
			}
		}
		count, cErr := m.store.CountBillableTenants(r.Context())
		if cErr != nil {
			fail(http.StatusInternalServerError, "store_error")
			return
		}
		if m.maxTenants > 0 && count >= m.maxTenants {
			fail(http.StatusServiceUnavailable, "beta_capacity_reached")
			return
		}
		purpose = "signup"
	} else {
		fail(http.StatusInternalServerError, "store_error")
		return
	}

	// Signup caps (unknown emails only), last so only requests that would send a mail
	// count: per network first, so a flooding network spends its own quota before the
	// global one. Over a cap the response stays identical to a sent link (no new
	// enumeration oracle); the mail is simply not sent and the event is logged. Every
	// "sent" response tells the user to retry if no mail arrives (Ugo re-review-5 R8a).
	if purpose == "signup" {
		netKey := SignupNetworkKey(m.rateLimiter.ClientIP(r))
		reason := ""
		if !m.rateLimiter.Allow("ml:signup:net:"+netKey, m.signupsPerNet, time.Hour) {
			reason = "net_quota"
		} else if !m.signupCap.Allow() {
			reason = "global_cap"
		}
		if reason != "" {
			logNet := NetworkKey(netKey)
			if _, err := netip.ParsePrefix(logNet); err != nil {
				logNet = "unknown"
			}
			n := m.signupDropped.Hit("reason=" + reason + " net=" + logNet)
			log.Printf("[cloud-ratelimit] signup mail suppressed net=%s reason=%s count=%d", logNet, reason, n)
			writeMagicLinkSent(w, isForm)
			return
		}
	}

	rawToken := randomToken(32)
	ml := MagicLink{
		TokenHash:  hashToken(rawToken),
		Email:      email,
		UserID:     userID,
		Purpose:    purpose,
		InviteCode: inviteCodeToStore,
		ExpiresAt:  now.Add(m.magicLinkTTL),
		CreatedAt:  now,
	}
	if err := m.store.CreateMagicLink(r.Context(), ml); err != nil {
		fail(http.StatusInternalServerError, "store_error")
		return
	}

	base := m.appBaseURL
	if base == "" {
		base = "https://app.memtwig.com"
	}
	verifyURL := fmt.Sprintf("%s/api/v1/auth/magic-link/verify?token=%s", base, url.QueryEscape(rawToken))
	if safeRedir := ValidateSafeRedirect(req.Redirect); safeRedir != "" {
		// Carried to the verify page so an OAuth flow resumes at /oauth/authorize after sign-in.
		verifyURL += "&redirect=" + url.QueryEscape(safeRedir)
	}
	if err := m.mailer.SendMagicLink(r.Context(), email, verifyURL, purpose); err != nil {
		fail(http.StatusBadGateway, "mail_delivery_failed")
		return
	}

	writeMagicLinkSent(w, isForm)
}

// MagicLinkSentMessage is shown on every "sent" response, also when a signup mail was
// suppressed by a quota, so a real user who gets nothing knows to retry (Ugo R8a) and
// the response stays identical in all cases (Ugo M8).
const MagicLinkSentMessage = "If the email does not arrive within a few minutes, try again in an hour."

// writeMagicLinkSent writes the single uniform "sent" response for both the HTML form
// and JSON clients.
func writeMagicLinkSent(w http.ResponseWriter, isForm bool) {
	if isForm {
		writeLoginPage(w, http.StatusOK, loginPageData{Sent: true, SentNote: MagicLinkSentMessage})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"status":  "sent",
		"message": MagicLinkSentMessage,
	})
}

// validLoginEmail accepts a bare RFC 5322 addr-spec (no display name, no quotes or
// angle brackets) with a dotted domain, so junk like `"><script>@x` never reaches the mailer.
func validLoginEmail(email string) bool {
	if email == "" || len(email) > 254 || strings.ContainsAny(email, "\"<>()[],;: \t") {
		return false
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email || addr.Name != "" {
		return false
	}
	at := strings.LastIndexByte(email, '@')
	domain := email[at+1:]
	return at > 0 && strings.Contains(domain, ".") && !strings.HasPrefix(domain, ".") && !strings.HasSuffix(domain, ".")
}

type loginPageData struct {
	Redirect   string
	Sent       bool
	SentNote   string
	Error      string
	Notice     string // neutral prompt (not an error), e.g. the invite is needed for a new account
	Email      string
	ShowInvite bool
	InviteCode string
}

// loginFailureData builds the re-rendered /login form after a failed form submit. The invite
// field only appears once the backend asked for it (invite_required / invalid_invite) or the
// user already typed one; the email is kept so the user does not have to retype it.
func loginFailureData(email, redirect, inviteCode, code, message string) loginPageData {
	invite := strings.TrimSpace(inviteCode)
	d := loginPageData{
		Redirect:   ValidateSafeRedirect(redirect),
		Email:      strings.TrimSpace(email),
		InviteCode: invite,
		ShowInvite: code == "invite_required" || code == "invalid_invite" || invite != "",
	}
	if code == "invite_required" {
		d.Notice = message
	} else {
		d.Error = message
	}
	return d
}

func loginErrorMessage(code string) string {
	switch code {
	case "invalid_email":
		return "Enter a valid email address."
	case "rate_limit_exceeded":
		return "Too many sign-in requests. Wait a few minutes and try again."
	case "beta_capacity_reached":
		return "The beta is full right now, so new accounts cannot be created."
	case "invite_required":
		return InviteRequiredMessage
	case "invalid_invite":
		return InvalidInviteMessage
	case "mail_delivery_failed":
		return "We could not send the email. Try again in a few minutes."
	case "mailer_not_configured":
		return "Sign-in by email is not available right now."
	case "origin_not_allowed":
		return "This form must be sent from the Memtwig sign-in page."
	default:
		return "Something went wrong. Try again in a few minutes."
	}
}

var loginPageTmpl = template.Must(template.New("login").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
` + authPageIcons + `
<title>Sign in — Memtwig Cloud</title>
` + authPageStyle + `
</head>
<body>
` + authPageHeader + `
  <section class="box">
    {{if .Sent}}
    ` + iconEnvelope + `
    <h1>Check your email</h1>
    <p class="lead">We sent you a one-time sign-in link. Open it in this browser to continue.</p>
    {{if .SentNote}}<p class="note">{{.SentNote}}</p>{{end}}
    {{else}}
    <h1>Sign in</h1>
    <p class="lead">We'll email you a one-time sign-in link. No password needed.</p>
    <form method="POST" action="/api/v1/auth/magic-link/request">
      <label for="email">Email</label>
      <input id="email" type="email" name="email" required autocomplete="email" placeholder="you@example.com" value="{{.Email}}">
      {{if .ShowInvite}}
      <label for="invite_code">Invite code</label>
      <input id="invite_code" type="text" name="invite_code" value="{{.InviteCode}}" autocomplete="off" autocapitalize="none" spellcheck="false" placeholder="Enter your beta invite code"{{if or .Notice .Error}} autofocus{{end}}>
      {{end}}
      <input type="hidden" name="redirect" value="{{.Redirect}}">
      <button type="submit" class="primary">Email me a sign-in link</button>
    </form>
    {{end}}
    {{if .Notice}}<p role="status" class="note">{{.Notice}}</p>{{end}}
    {{if .Error}}<p role="alert" class="alert"><span class="alert-dot" aria-hidden="true"></span><span>{{.Error}}</span></p>{{end}}
  </section>
` + authPageFooter + `
</body>
</html>`))

func writeLoginPage(w http.ResponseWriter, status int, data loginPageData) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'")
	w.WriteHeader(status)
	_ = loginPageTmpl.Execute(w, data)
}

// HandleLoginPage handles GET /login, the target of OAuthConfig.LoginURL: an email form
// that sends a magic link and resumes ?next= (a safe relative path) after verification.
func (m *SessionManager) HandleLoginPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	invite := strings.TrimSpace(r.URL.Query().Get("invite"))
	writeLoginPage(w, http.StatusOK, loginPageData{
		Redirect:   ValidateSafeRedirect(r.URL.Query().Get("next")),
		InviteCode: invite,
		ShowInvite: invite != "",
	})
}

var magicLinkConfirmTmpl = template.Must(template.New("ml-confirm").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
` + authPageIcons + `
<title>Sign in — Memtwig Cloud</title>
` + authPageStyle + `
</head>
<body>
` + authPageHeader + `
  <section class="box">
    ` + iconKey + `
    <h1>Finish signing in</h1>
    <p class="lead">Confirm below to open your Memtwig Cloud workspace with this one-time link.</p>
    <form method="POST" action="/api/v1/auth/magic-link/verify">
      <input type="hidden" name="token" value="{{.Token}}">
      <input type="hidden" name="redirect" value="{{.Redirect}}">
      <button type="submit" class="primary">Continue to Memtwig</button>
    </form>
    <p class="note">Links expire quickly and only work once.</p>
  </section>
` + authPageFooter + `
</body>
</html>`))

// HandleMagicLinkVerify handles GET (non-consuming confirmation page) and POST (atomic consumption)
// on /api/v1/auth/magic-link/verify (Ugo M2 + Vera #14).
func (m *SessionManager) HandleMagicLinkVerify(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		rawToken := strings.TrimSpace(r.URL.Query().Get("token"))
		if rawToken == "" {
			writeJSONError(w, http.StatusBadRequest, "missing_token")
			return
		}
		safeRedir := ValidateSafeRedirect(r.URL.Query().Get("redirect"))
		if safeRedir == "" {
			safeRedir = "/"
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'")
		_ = magicLinkConfirmTmpl.Execute(w, map[string]string{
			"Token":    rawToken,
			"Redirect": safeRedir,
		})
		return

	case http.MethodPost:
		if !m.CheckOrigin(r) {
			writeJSONError(w, http.StatusForbidden, "origin_not_allowed")
			return
		}
		var rawToken, rawRedirect string
		ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
		if strings.HasPrefix(ct, "application/json") {
			var req struct {
				Token    string `json:"token"`
				Redirect string `json:"redirect"`
			}
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
				writeJSONError(w, http.StatusBadRequest, "invalid_json")
				return
			}
			rawToken = strings.TrimSpace(req.Token)
			rawRedirect = req.Redirect
		} else {
			r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
			if err := r.ParseForm(); err != nil {
				writeJSONError(w, http.StatusBadRequest, "invalid_form")
				return
			}
			rawToken = strings.TrimSpace(r.PostFormValue("token"))
			rawRedirect = r.PostFormValue("redirect")
		}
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
			// C2 defense: if an unverified record somehow existed, wipe its passkeys/sessions/tokens before login.
			if u.EmailVerifiedAt == nil {
				_ = m.store.PurgeUnverifiedUserAuth(r.Context(), u.ID, now)
			}
			t, err = m.store.GetTenantByOwner(r.Context(), u.ID)
			if err != nil {
				writeJSONError(w, http.StatusUnauthorized, "tenant_not_found")
				return
			}
		} else {
			existingU, existingErr := m.store.GetUserByEmail(r.Context(), ml.Email)
			if existingErr == nil {
				u = existingU
				if u.EmailVerifiedAt == nil {
					_ = m.store.PurgeUnverifiedUserAuth(r.Context(), u.ID, now)
				}
				t, err = m.store.GetTenantByOwner(r.Context(), u.ID)
				if err != nil {
					writeJSONError(w, http.StatusUnauthorized, "tenant_not_found")
					return
				}
			} else if errors.Is(existingErr, ErrNotFound) {
				if m.signupMode == SignupModeInviteOnly && !m.isAllowedSignupEmail(ml.Email) {
					code := strings.TrimSpace(ml.InviteCode)
					if code == "" {
						writeJSONErrorMessage(w, http.StatusForbidden, "invite_required", InviteRequiredMessage)
						return
					}
					if !m.matchesStaticInviteCode(code) {
						if _, cErr := m.store.ConsumeInvite(r.Context(), code, ml.Email, now); cErr != nil {
							if errors.Is(cErr, ErrNotFound) || errors.Is(cErr, ErrExpired) || errors.Is(cErr, ErrAlreadyConsumed) || errors.Is(cErr, ErrInviteInvalid) {
								writeJSONErrorMessage(w, http.StatusForbidden, "invalid_invite", InvalidInviteMessage)
								return
							}
							writeJSONError(w, http.StatusInternalServerError, "store_error")
							return
						}
					}
				}
				u, t, err = m.store.CreateUserWithTenant(r.Context(), ml.Email, "", m.maxTenants, now)
				if errors.Is(err, ErrBetaCapacityReached) {
					writeJSONError(w, http.StatusServiceUnavailable, "beta_capacity_reached")
					return
				}
				if errors.Is(err, ErrAlreadyExists) {
					if u.EmailVerifiedAt == nil {
						_ = m.store.PurgeUnverifiedUserAuth(r.Context(), u.ID, now)
					}
				} else if err != nil {
					writeJSONError(w, http.StatusInternalServerError, "store_error")
					return
				}
			} else {
				writeJSONError(w, http.StatusInternalServerError, "store_error")
				return
			}
		}

		if t.IsSuspendedOrDeleted() {
			writeJSONError(w, http.StatusForbidden, "tenant_suspended")
			return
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

		if safeRedir := ValidateSafeRedirect(rawRedirect); safeRedir != "" {
			http.Redirect(w, r, safeRedir, http.StatusFound)
			return
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"user":   u,
			"tenant": t,
		})
		return

	default:
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
	}
}

// HandleLogout handles POST /api/v1/auth/logout.
func (m *SessionManager) HandleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	if !m.CheckOrigin(r) {
		writeJSONError(w, http.StatusForbidden, "origin_not_allowed")
		return
	}
	m.ClearSession(r.Context(), w, r)
	writeJSON(w, http.StatusOK, map[string]string{"status": "logged_out"})
}

// HandleRevokeAll handles POST /api/v1/auth/revoke-all ("sign out everywhere", Ugo M3).
// It revokes every web session and OAuth token of the user. Passkeys are kept on purpose:
// they are device credentials the user enrolled, removed one by one via
// DELETE /api/v1/auth/passkeys/{id}; wiping them here would turn a precautionary
// sign-out into a forced re-enrolment. New passkeys need a fresh session
// (PasskeyRegisterMaxSessionAge), so a stolen old cookie cannot add one.
func (m *SessionManager) HandleRevokeAll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	if !m.CheckOrigin(r) {
		writeJSONError(w, http.StatusForbidden, "origin_not_allowed")
		return
	}
	u, _, _, err := m.AuthenticateRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if err := m.store.RevokeAllUserSessionsAndTokens(r.Context(), u.ID, m.now().UTC()); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "store_error")
		return
	}
	m.ClearSession(r.Context(), w, r)
	writeJSON(w, http.StatusOK, map[string]string{"status": "all_sessions_revoked", "passkeys": "kept"})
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

func writeJSONErrorMessage(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{
		"error":   code,
		"message": message,
	})
}
