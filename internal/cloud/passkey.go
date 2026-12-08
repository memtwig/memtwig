package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

const defaultWebAuthnChallengeTTL = 5 * time.Minute

// PasskeyRegisterMaxSessionAge is how old a web session may be and still add a passkey.
// Older sessions get 403 reauth_required and must sign in again (magic link or passkey).
const PasskeyRegisterMaxSessionAge = 15 * time.Minute

type PasskeyConfig struct {
	Store         ControlPlaneStore
	Sessions      *SessionManager
	Tenants       *TenantManager
	RateLimiter   *RateLimiter
	RPID          string
	RPDisplayName string
	RPOrigins     []string
	ChallengeTTL  time.Duration
	Now           func() time.Time
}

type PasskeyService struct {
	store        ControlPlaneStore
	sessions     *SessionManager
	tenants      *TenantManager
	rateLimiter  *RateLimiter
	wa           *webauthn.WebAuthn
	challengeTTL time.Duration
	now          func() time.Time
}

func NewPasskeyService(cfg PasskeyConfig) (*PasskeyService, error) {
	if cfg.Store == nil {
		return nil, errors.New("Store is required")
	}
	if cfg.Sessions == nil {
		return nil, errors.New("Sessions is required")
	}
	rpID := strings.TrimSpace(cfg.RPID)
	if rpID == "" {
		rpID = "memtwig.com"
	}
	rpName := strings.TrimSpace(cfg.RPDisplayName)
	if rpName == "" {
		rpName = "Memtwig Cloud"
	}
	origins := cfg.RPOrigins
	if len(origins) == 0 {
		origins = []string{"https://app.memtwig.com"}
	}
	wa, err := webauthn.New(&webauthn.Config{
		RPID:          rpID,
		RPDisplayName: rpName,
		RPOrigins:     origins,
	})
	if err != nil {
		return nil, err
	}
	chTTL := cfg.ChallengeTTL
	if chTTL <= 0 {
		chTTL = defaultWebAuthnChallengeTTL
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &PasskeyService{
		store:        cfg.Store,
		sessions:     cfg.Sessions,
		tenants:      cfg.Tenants,
		rateLimiter:  cfg.RateLimiter,
		wa:           wa,
		challengeTTL: chTTL,
		now:          nowFn,
	}, nil
}

type waUserAdapter struct {
	user  User
	creds []webauthn.Credential
}

func (u *waUserAdapter) WebAuthnID() []byte                         { return []byte(u.user.ID) }
func (u *waUserAdapter) WebAuthnName() string                       { return u.user.Email }
func (u *waUserAdapter) WebAuthnDisplayName() string                { return nonEmpty(u.user.Name, u.user.Email) }
func (u *waUserAdapter) WebAuthnCredentials() []webauthn.Credential { return u.creds }

func nonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func toWebAuthnCredential(c WebAuthnCredential) webauthn.Credential {
	transports := make([]protocol.AuthenticatorTransport, 0, len(c.Transports))
	for _, t := range c.Transports {
		transports = append(transports, protocol.AuthenticatorTransport(t))
	}
	return webauthn.Credential{
		ID:              c.CredentialID,
		PublicKey:       c.PublicKey,
		AttestationType: c.AttestationType,
		Transport:       transports,
		Flags: webauthn.CredentialFlags{
			BackupEligible: c.BackupEligible,
			BackupState:    c.BackupState,
		},
		Authenticator: webauthn.Authenticator{
			AAGUID:       c.AAGUID,
			SignCount:    c.SignCount,
			CloneWarning: c.CloneWarning,
		},
	}
}

func (s *PasskeyService) loadWAUser(ctx context.Context, u User) (*waUserAdapter, error) {
	stored, err := s.store.ListWebAuthnCredentialsByUser(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	creds := make([]webauthn.Credential, 0, len(stored))
	for _, c := range stored {
		creds = append(creds, toWebAuthnCredential(c))
	}
	return &waUserAdapter{user: u, creds: creds}, nil
}

// HandleRegisterBegin handles POST /api/v1/auth/passkey/register/begin.
// Requires an authenticated web session (email verified via magic link). Never creates users/tenants (Ugo C2 + Vera #4).
func (s *PasskeyService) HandleRegisterBegin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	if !s.sessions.CheckOrigin(r) {
		writeJSONError(w, http.StatusForbidden, "origin_not_allowed")
		return
	}
	if !s.rateLimiter.Allow("pk:reg:"+s.rateLimiter.ClientIP(r), 20, 15*time.Minute) {
		writeJSONError(w, http.StatusTooManyRequests, "rate_limit_exceeded")
		return
	}

	u, _, sess, err := s.sessions.AuthenticateRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "session_required")
		return
	}
	if u.EmailVerifiedAt == nil {
		writeJSONError(w, http.StatusForbidden, "email_verification_required")
		return
	}
	// A passkey is a persistent credential: only a recently authenticated session may add
	// one, so a stolen long-lived cookie cannot plant a backdoor (Ugo re-review minor).
	if s.now().UTC().Sub(sess.CreatedAt) > PasskeyRegisterMaxSessionAge {
		writeJSONError(w, http.StatusForbidden, "reauth_required")
		return
	}

	waUser, err := s.loadWAUser(r.Context(), u)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "store_error")
		return
	}

	creation, sessData, err := s.wa.BeginRegistration(
		waUser,
		webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementPreferred),
	)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "webauthn_begin_failed")
		return
	}

	rawSess, err := json.Marshal(sessData)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "marshal_session_failed")
		return
	}
	now := s.now().UTC()
	ch := WebAuthnChallenge{
		ID:          randomID("wach"),
		UserID:      u.ID,
		Kind:        "registration",
		Challenge:   sessData.Challenge,
		SessionData: rawSess,
		ExpiresAt:   now.Add(s.challengeTTL),
		CreatedAt:   now,
	}
	if err := s.store.CreateWebAuthnChallenge(r.Context(), ch); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "store_error")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"challenge_id": ch.ID,
		"options":      creation,
	})
}

// HandleRegisterFinish handles POST /api/v1/auth/passkey/register/finish.
func (s *PasskeyService) HandleRegisterFinish(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	if !s.sessions.CheckOrigin(r) {
		writeJSONError(w, http.StatusForbidden, "origin_not_allowed")
		return
	}

	sessUser, t, _, err := s.sessions.AuthenticateRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "session_required")
		return
	}

	challengeID, label, respBytes, err := extractWebAuthnFinishBody(r)
	if err != nil || challengeID == "" || len(respBytes) == 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid_webauthn_payload")
		return
	}

	now := s.now().UTC()
	ch, err := s.store.ConsumeWebAuthnChallenge(r.Context(), challengeID, "registration", now)
	if err != nil || ch.UserID != sessUser.ID {
		writeJSONError(w, http.StatusUnauthorized, "invalid_or_expired_challenge")
		return
	}

	waUser, err := s.loadWAUser(r.Context(), sessUser)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "store_error")
		return
	}

	var sessData webauthn.SessionData
	if err := json.Unmarshal(ch.SessionData, &sessData); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "corrupt_challenge")
		return
	}

	parsed, err := protocol.ParseCredentialCreationResponseBytes(respBytes)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_attestation_response")
		return
	}
	cred, err := s.wa.CreateCredential(waUser, sessData, parsed)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "webauthn_verification_failed")
		return
	}

	transports := make([]string, 0, len(cred.Transport))
	for _, tr := range cred.Transport {
		transports = append(transports, string(tr))
	}
	stored := WebAuthnCredential{
		ID:              randomID("pk"),
		UserID:          sessUser.ID,
		CredentialID:    cred.ID,
		PublicKey:       cred.PublicKey,
		AttestationType: cred.AttestationType,
		AAGUID:          nonNilBytes(cred.Authenticator.AAGUID),
		SignCount:       cred.Authenticator.SignCount,
		CloneWarning:    cred.Authenticator.CloneWarning,
		Transports:      transports,
		BackupEligible:  cred.Flags.BackupEligible,
		BackupState:     cred.Flags.BackupState,
		Label:           strings.TrimSpace(label),
		CreatedAt:       now,
	}
	if err := s.store.SaveWebAuthnCredential(r.Context(), stored); err != nil {
		if errors.Is(err, ErrAlreadyExists) {
			writeJSONError(w, http.StatusConflict, "credential_already_registered")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "store_error")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"credential": map[string]any{
			"id":         stored.ID,
			"label":      stored.Label,
			"created_at": stored.CreatedAt,
		},
		"user":   sessUser,
		"tenant": t,
	})
}

// HandleLoginBegin handles POST /api/v1/auth/passkey/login/begin.
// Supports both email-scoped login and discoverable/resident passkey login (empty email).
func (s *PasskeyService) HandleLoginBegin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	if !s.rateLimiter.Allow("pk:login:"+s.rateLimiter.ClientIP(r), 30, 15*time.Minute) {
		writeJSONError(w, http.StatusTooManyRequests, "rate_limit_exceeded")
		return
	}

	var req struct {
		Email string `json:"email"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req)

	now := s.now().UTC()
	var assertion *protocol.CredentialAssertion
	var sessData *webauthn.SessionData
	var userID string
	var err error

	email := normalizeEmail(req.Email)
	if email != "" {
		u, uErr := s.store.GetUserByEmail(r.Context(), email)
		if uErr != nil {
			// Uniform error to avoid email enumeration (Ugo M8).
			writeJSONError(w, http.StatusUnauthorized, "invalid_credentials")
			return
		}
		waUser, lErr := s.loadWAUser(r.Context(), u)
		if lErr != nil || len(waUser.creds) == 0 {
			writeJSONError(w, http.StatusUnauthorized, "invalid_credentials")
			return
		}
		userID = u.ID
		assertion, sessData, err = s.wa.BeginLogin(waUser)
	} else {
		assertion, sessData, err = s.wa.BeginDiscoverableLogin()
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "webauthn_begin_failed")
		return
	}

	rawSess, err := json.Marshal(sessData)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "marshal_session_failed")
		return
	}
	ch := WebAuthnChallenge{
		ID:          randomID("wach"),
		UserID:      userID,
		Kind:        "login",
		Challenge:   sessData.Challenge,
		SessionData: rawSess,
		ExpiresAt:   now.Add(s.challengeTTL),
		CreatedAt:   now,
	}
	if err := s.store.CreateWebAuthnChallenge(r.Context(), ch); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "store_error")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"challenge_id": ch.ID,
		"options":      assertion,
	})
}

// HandleLoginFinish handles POST /api/v1/auth/passkey/login/finish.
// Updates sign_count, blocks CloneWarning with 403, and blocks suspended/deleted tenants.
func (s *PasskeyService) HandleLoginFinish(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	if !s.rateLimiter.Allow("pk:loginfin:"+s.rateLimiter.ClientIP(r), 30, 15*time.Minute) {
		writeJSONError(w, http.StatusTooManyRequests, "rate_limit_exceeded")
		return
	}

	challengeID, _, respBytes, err := extractWebAuthnFinishBody(r)
	if err != nil || challengeID == "" || len(respBytes) == 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid_webauthn_payload")
		return
	}

	now := s.now().UTC()
	ch, err := s.store.ConsumeWebAuthnChallenge(r.Context(), challengeID, "login", now)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "invalid_or_expired_challenge")
		return
	}

	var sessData webauthn.SessionData
	if err := json.Unmarshal(ch.SessionData, &sessData); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "corrupt_challenge")
		return
	}

	parsed, err := protocol.ParseCredentialRequestResponseBytes(respBytes)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_assertion_response")
		return
	}

	var u User
	var verifiedCred *webauthn.Credential

	if ch.UserID != "" {
		u, err = s.store.GetUserByID(r.Context(), ch.UserID)
		if err != nil {
			writeJSONError(w, http.StatusUnauthorized, "invalid_credentials")
			return
		}
		waUser, lErr := s.loadWAUser(r.Context(), u)
		if lErr != nil {
			writeJSONError(w, http.StatusInternalServerError, "store_error")
			return
		}
		verifiedCred, err = s.wa.ValidateLogin(waUser, sessData, parsed)
	} else {
		var resolvedUser User
		handler := func(rawID, userHandle []byte) (webauthn.User, error) {
			var found User
			var fErr error
			if len(userHandle) > 0 {
				found, fErr = s.store.GetUserByID(r.Context(), string(userHandle))
			}
			if fErr != nil || found.ID == "" {
				storedCred, cErr := s.store.GetWebAuthnCredentialByCredID(r.Context(), rawID)
				if cErr != nil {
					return nil, cErr
				}
				found, fErr = s.store.GetUserByID(r.Context(), storedCred.UserID)
				if fErr != nil {
					return nil, fErr
				}
			}
			resolvedUser = found
			return s.loadWAUser(r.Context(), found)
		}
		_, verifiedCred, err = s.wa.ValidatePasskeyLogin(handler, sessData, parsed)
		u = resolvedUser
	}
	if err != nil || verifiedCred == nil {
		writeJSONError(w, http.StatusUnauthorized, "webauthn_login_failed")
		return
	}

	storedCred, err := s.store.GetWebAuthnCredentialByCredID(r.Context(), verifiedCred.ID)
	if err != nil || storedCred.UserID != u.ID {
		writeJSONError(w, http.StatusUnauthorized, "credential_not_found")
		return
	}

	if verifiedCred.Authenticator.CloneWarning || storedCred.CloneWarning {
		_ = s.store.UpdateWebAuthnCredentialUsage(
			r.Context(),
			storedCred.ID,
			verifiedCred.Authenticator.SignCount,
			true,
			verifiedCred.Flags.BackupEligible,
			verifiedCred.Flags.BackupState,
			now,
		)
		writeJSONError(w, http.StatusForbidden, "passkey_clone_warning")
		return
	}

	t, err := s.store.GetTenantByOwner(r.Context(), u.ID)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "tenant_not_found")
		return
	}
	if t.IsSuspendedOrDeleted() {
		writeJSONError(w, http.StatusForbidden, "tenant_suspended")
		return
	}

	if err := s.store.UpdateWebAuthnCredentialUsage(
		r.Context(),
		storedCred.ID,
		verifiedCred.Authenticator.SignCount,
		false,
		verifiedCred.Flags.BackupEligible,
		verifiedCred.Flags.BackupState,
		now,
	); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "store_error")
		return
	}

	if _, _, err := s.sessions.CreateSession(r.Context(), w, u.ID, t.ID); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "session_create_failed")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"credential_id": storedCred.ID,
		"sign_count":    verifiedCred.Authenticator.SignCount,
		"user":          u,
		"tenant":        t,
	})
}

// HandleListPasskeys handles GET /api/v1/auth/passkeys.
func (s *PasskeyService) HandleListPasskeys(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	u, _, _, err := s.sessions.AuthenticateRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	creds, err := s.store.ListWebAuthnCredentialsByUser(r.Context(), u.ID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "store_error")
		return
	}
	type passkeyView struct {
		ID             string     `json:"id"`
		Label          string     `json:"label"`
		Transports     []string   `json:"transports"`
		SignCount      uint32     `json:"sign_count"`
		CloneWarning   bool       `json:"clone_warning"`
		BackupEligible bool       `json:"backup_eligible"`
		BackupState    bool       `json:"backup_state"`
		CreatedAt      time.Time  `json:"created_at"`
		LastUsedAt     *time.Time `json:"last_used_at,omitempty"`
	}
	items := make([]passkeyView, 0, len(creds))
	for _, c := range creds {
		items = append(items, passkeyView{
			ID:             c.ID,
			Label:          c.Label,
			Transports:     nonNilStrings(c.Transports),
			SignCount:      c.SignCount,
			CloneWarning:   c.CloneWarning,
			BackupEligible: c.BackupEligible,
			BackupState:    c.BackupState,
			CreatedAt:      c.CreatedAt,
			LastUsedAt:     c.LastUsedAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"passkeys": items})
}

// HandleDeletePasskey handles DELETE /api/v1/auth/passkeys/{id}.
func (s *PasskeyService) HandleDeletePasskey(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	if !s.sessions.CheckOrigin(r) {
		writeJSONError(w, http.StatusForbidden, "origin_not_allowed")
		return
	}
	u, _, _, err := s.sessions.AuthenticateRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	id := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/api/v1/auth/passkeys/"))
	if id == "" || strings.Contains(id, "/") {
		writeJSONError(w, http.StatusBadRequest, "invalid_passkey_id")
		return
	}
	if err := s.store.DeleteWebAuthnCredential(r.Context(), u.ID, id); err != nil {
		if errors.Is(err, ErrNotFound) {
			writeJSONError(w, http.StatusNotFound, "passkey_not_found")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "store_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"deleted": id})
}

func extractWebAuthnFinishBody(r *http.Request) (challengeID, label string, rawResp []byte, err error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 256*1024))
	if err != nil {
		return "", "", nil, err
	}
	if hdr := strings.TrimSpace(r.Header.Get("X-WebAuthn-Challenge-Id")); hdr != "" {
		return hdr, strings.TrimSpace(r.Header.Get("X-WebAuthn-Label")), body, nil
	}
	var env struct {
		ChallengeID string          `json:"challenge_id"`
		Label       string          `json:"label"`
		Response    json.RawMessage `json:"response"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return "", "", nil, err
	}
	return strings.TrimSpace(env.ChallengeID), strings.TrimSpace(env.Label), bytes.TrimSpace(env.Response), nil
}
