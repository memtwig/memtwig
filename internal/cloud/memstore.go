package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"time"
)

// MemStore is a thread-safe in-memory ControlPlaneStore for offline tests.
type MemStore struct {
	mu sync.Mutex

	users        map[string]User
	usersByEmail map[string]string
	tenants      map[string]Tenant
	tenantByUser map[string]string

	challenges  map[string]WebAuthnChallenge
	credentials map[string]WebAuthnCredential

	sessions   map[string]WebSession
	magicLinks map[string]MagicLink
	invites    map[string]BetaInvite

	oauthClients  map[string]OAuthClient
	oauthCodes    map[string]OAuthAuthCode
	oauthRefresh  map[string]OAuthRefreshToken
	subscriptions map[string]Subscription // keyed by tenant_id
	stripeEvents  map[string]StripeEvent

	jobs        map[string]Job
	curatorRuns []CuratorRun
	importJobs  map[string]ImportJob
}

func NewMemStore() *MemStore {
	return &MemStore{
		users:         make(map[string]User),
		usersByEmail:  make(map[string]string),
		tenants:       make(map[string]Tenant),
		tenantByUser:  make(map[string]string),
		challenges:    make(map[string]WebAuthnChallenge),
		credentials:   make(map[string]WebAuthnCredential),
		sessions:      make(map[string]WebSession),
		magicLinks:    make(map[string]MagicLink),
		invites:       make(map[string]BetaInvite),
		oauthClients:  make(map[string]OAuthClient),
		oauthCodes:    make(map[string]OAuthAuthCode),
		oauthRefresh:  make(map[string]OAuthRefreshToken),
		subscriptions: make(map[string]Subscription),
		stripeEvents:  make(map[string]StripeEvent),
		jobs:          make(map[string]Job),
		importJobs:    make(map[string]ImportJob),
	}
}

func (s *MemStore) Ping(context.Context) error { return nil }
func (s *MemStore) Close()                     {}

func (s *MemStore) countVerifiedBillableLocked() int {
	count := 0
	for _, t := range s.tenants {
		if t.Status != "active" && t.Status != "readonly" {
			continue
		}
		if u, ok := s.users[t.OwnerUserID]; ok && u.EmailVerifiedAt != nil {
			count++
		}
	}
	return count
}

// CreateUserWithTenant creates a verified user + tenant with plan='trial', status='active', trial_ends_at=NULL
// (14-day trial starts on first chat connect). Enforces maxTenants atomically across verified billable tenants.
func (s *MemStore) CreateUserWithTenant(_ context.Context, email, name string, maxTenants int, now time.Time) (User, Tenant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	norm := normalizeEmail(email)
	if norm == "" {
		return User{}, Tenant{}, ErrNotFound
	}
	if existingID, ok := s.usersByEmail[norm]; ok {
		return s.users[existingID], s.tenants[s.tenantByUser[existingID]], ErrAlreadyExists
	}

	if maxTenants > 0 && s.countVerifiedBillableLocked() >= maxTenants {
		return User{}, Tenant{}, ErrBetaCapacityReached
	}

	ts := now.UTC()
	verifiedAt := ts
	u := User{
		ID:              randomID("usr"),
		Email:           norm,
		Name:            strings.TrimSpace(name),
		EmailVerifiedAt: &verifiedAt,
		CreatedAt:       ts,
		UpdatedAt:       ts,
	}
	t := Tenant{
		ID:          randomID("tnt"),
		OwnerUserID: u.ID,
		Slug:        makeTenantSlug(norm),
		Plan:        "trial",
		Status:      "active",
		TrialEndsAt: nil, // starts on first chat connect
		CreatedAt:   ts,
		UpdatedAt:   ts,
	}
	s.users[u.ID] = u
	s.usersByEmail[norm] = u.ID
	s.tenants[t.ID] = t
	s.tenantByUser[u.ID] = t.ID
	return u, t, nil
}

func (s *MemStore) GetUserByID(_ context.Context, id string) (User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[id]
	if !ok {
		return User{}, ErrNotFound
	}
	return u, nil
}

func (s *MemStore) GetUserByEmail(_ context.Context, email string) (User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.usersByEmail[normalizeEmail(email)]
	if !ok {
		return User{}, ErrNotFound
	}
	return s.users[id], nil
}

func (s *MemStore) MarkUserEmailVerified(_ context.Context, userID string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[userID]
	if !ok {
		return ErrNotFound
	}
	ts := at.UTC()
	if u.EmailVerifiedAt == nil {
		u.EmailVerifiedAt = &ts
	}
	u.UpdatedAt = ts
	s.users[userID] = u
	return nil
}

func (s *MemStore) PurgeUnverifiedUserAuth(_ context.Context, userID string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ts := now.UTC()
	for id, c := range s.credentials {
		if c.UserID == userID {
			delete(s.credentials, id)
		}
	}
	for k, sess := range s.sessions {
		if sess.UserID == userID && sess.RevokedAt == nil {
			sess.RevokedAt = &ts
			s.sessions[k] = sess
		}
	}
	for k, rt := range s.oauthRefresh {
		if rt.UserID == userID && rt.RevokedAt == nil {
			rt.RevokedAt = &ts
			s.oauthRefresh[k] = rt
		}
	}
	if tid, ok := s.tenantByUser[userID]; ok {
		if t, ok := s.tenants[tid]; ok {
			if t.TokensRevokedBefore == nil || ts.After(*t.TokensRevokedBefore) {
				t.TokensRevokedBefore = &ts
			}
			t.UpdatedAt = ts
			s.tenants[tid] = t
		}
	}
	return nil
}

func (s *MemStore) RevokeAllUserSessionsAndTokens(_ context.Context, userID string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ts := now.UTC()
	for k, sess := range s.sessions {
		if sess.UserID == userID && sess.RevokedAt == nil {
			sess.RevokedAt = &ts
			s.sessions[k] = sess
		}
	}
	for k, rt := range s.oauthRefresh {
		if rt.UserID == userID && rt.RevokedAt == nil {
			rt.RevokedAt = &ts
			s.oauthRefresh[k] = rt
		}
	}
	if tid, ok := s.tenantByUser[userID]; ok {
		if t, ok := s.tenants[tid]; ok {
			if t.TokensRevokedBefore == nil || ts.After(*t.TokensRevokedBefore) {
				t.TokensRevokedBefore = &ts
			}
			t.UpdatedAt = ts
			s.tenants[tid] = t
		}
	}
	return nil
}

func (s *MemStore) GetTenantByID(_ context.Context, id string) (Tenant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tenants[id]
	if !ok {
		return Tenant{}, ErrNotFound
	}
	return t, nil
}

func (s *MemStore) GetTenantByOwner(_ context.Context, ownerUserID string) (Tenant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tid, ok := s.tenantByUser[ownerUserID]
	if !ok {
		return Tenant{}, ErrNotFound
	}
	return s.tenants[tid], nil
}

func (s *MemStore) CountBillableTenants(_ context.Context) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.countVerifiedBillableLocked(), nil
}

func (s *MemStore) ActivateTrialIfPending(_ context.Context, tenantID string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tenants[tenantID]
	if !ok {
		return ErrNotFound
	}
	if t.Plan == "trial" && t.Status == "active" && t.TrialEndsAt == nil {
		end := now.UTC().Add(DefaultTrialDays * 24 * time.Hour)
		t.TrialEndsAt = &end
		t.UpdatedAt = now.UTC()
		s.tenants[tenantID] = t
	}
	return nil
}

func (s *MemStore) UpdateTenantPlanStatus(_ context.Context, tenantID, plan, status string, trialEndsAt *time.Time, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tenants[tenantID]
	if !ok {
		return ErrNotFound
	}
	if plan != "" {
		t.Plan = plan
	}
	if status != "" {
		if (t.Status == "suspended" || t.Status == "deleted") && status != "suspended" && status != "deleted" {
			// Preserve administrative suspension/deletion against billing webhooks.
		} else {
			t.Status = status
		}
	}
	if trialEndsAt != nil {
		ts := trialEndsAt.UTC()
		t.TrialEndsAt = &ts
	}
	t.UpdatedAt = now.UTC()
	s.tenants[tenantID] = t
	return nil
}

func (s *MemStore) UpdateTenantStorageBytes(_ context.Context, tenantID string, storageBytes int64, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tenants[tenantID]
	if !ok {
		return ErrNotFound
	}
	t.StorageBytes = storageBytes
	t.UpdatedAt = now.UTC()
	s.tenants[tenantID] = t
	return nil
}

func (s *MemStore) MarkTenantDirty(_ context.Context, tenantID string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tenants[tenantID]
	if !ok {
		return ErrNotFound
	}
	ts := now.UTC()
	if t.DirtySince == nil {
		t.DirtySince = &ts
	}
	t.UpdatedAt = ts
	s.tenants[tenantID] = t
	return nil
}

func (s *MemStore) ClearTenantDirty(_ context.Context, tenantID string, startedAt, curatedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tenants[tenantID]
	if !ok {
		return ErrNotFound
	}
	ts := curatedAt.UTC()
	t.LastCuratedAt = &ts
	if t.DirtySince == nil || !t.UpdatedAt.After(startedAt.UTC()) {
		t.DirtySince = nil
		t.UpdatedAt = ts
	}
	s.tenants[tenantID] = t
	return nil
}

func (s *MemStore) ListDirtyActiveTenants(_ context.Context) ([]Tenant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Tenant
	for _, t := range s.tenants {
		if t.Status == "active" && t.DirtySince != nil {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].DirtySince.Before(*out[j].DirtySince)
	})
	return out, nil
}

func (s *MemStore) ExpireTrials(_ context.Context, now time.Time) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := 0
	for id, t := range s.tenants {
		if t.Plan != "trial" || t.Status != "active" || t.TrialEndsAt == nil {
			continue
		}
		if t.TrialEndsAt.After(now.UTC()) {
			continue
		}
		if sub, ok := s.subscriptions[id]; ok && (sub.Status == "active" || sub.Status == "trialing") {
			continue
		}
		t.Plan = "readonly"
		t.Status = "readonly"
		t.UpdatedAt = now.UTC()
		s.tenants[id] = t
		changed++
	}
	return changed, nil
}

func (s *MemStore) CleanupExpired(_ context.Context, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ts := now.UTC()
	for id, ch := range s.challenges {
		if !ch.ExpiresAt.After(ts) {
			delete(s.challenges, id)
		}
	}
	for k, ml := range s.magicLinks {
		if !ml.ExpiresAt.After(ts) {
			delete(s.magicLinks, k)
		}
	}
	for k, c := range s.oauthCodes {
		if !c.ExpiresAt.After(ts) {
			delete(s.oauthCodes, k)
		}
	}
	for k, sess := range s.sessions {
		if !sess.ExpiresAt.After(ts) || sess.RevokedAt != nil {
			delete(s.sessions, k)
		}
	}
	clientCutoff := ts.Add(-UnusedOAuthClientTTL)
	for id, c := range s.oauthClients {
		if !c.IsCIMD && c.LastUsedAt == nil && c.CreatedAt.Before(clientCutoff) {
			delete(s.oauthClients, id)
		}
	}
	cutoff := ts.Add(-24 * time.Hour)
	for id, u := range s.users {
		if u.EmailVerifiedAt == nil && u.CreatedAt.Before(cutoff) {
			delete(s.users, id)
			delete(s.usersByEmail, u.Email)
			if tid, ok := s.tenantByUser[id]; ok {
				delete(s.tenants, tid)
				delete(s.tenantByUser, id)
			}
		}
	}
	return nil
}

func (s *MemStore) CreateWebAuthnChallenge(_ context.Context, ch WebAuthnChallenge) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ch.ID == "" {
		ch.ID = randomID("wach")
	}
	s.challenges[ch.ID] = ch
	return nil
}

func (s *MemStore) ConsumeWebAuthnChallenge(_ context.Context, id, kind string, now time.Time) (WebAuthnChallenge, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch, ok := s.challenges[id]
	if !ok || ch.Kind != kind || ch.ConsumedAt != nil || !ch.ExpiresAt.After(now.UTC()) {
		return WebAuthnChallenge{}, ErrNotFound
	}
	ts := now.UTC()
	ch.ConsumedAt = &ts
	s.challenges[id] = ch
	return ch, nil
}

func (s *MemStore) SaveWebAuthnCredential(_ context.Context, cred WebAuthnCredential) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.credentials {
		if bytes.Equal(existing.CredentialID, cred.CredentialID) {
			return ErrAlreadyExists
		}
	}
	if cred.ID == "" {
		cred.ID = randomID("pk")
	}
	cred.AAGUID = nonNilBytes(cred.AAGUID)
	cred.Transports = nonNilStrings(cred.Transports)
	s.credentials[cred.ID] = cred
	return nil
}

func (s *MemStore) ListWebAuthnCredentialsByUser(_ context.Context, userID string) ([]WebAuthnCredential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []WebAuthnCredential{}
	for _, c := range s.credentials {
		if c.UserID == userID {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (s *MemStore) GetWebAuthnCredentialByCredID(_ context.Context, credID []byte) (WebAuthnCredential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.credentials {
		if bytes.Equal(c.CredentialID, credID) {
			return c, nil
		}
	}
	return WebAuthnCredential{}, ErrNotFound
}

func (s *MemStore) UpdateWebAuthnCredentialUsage(_ context.Context, id string, signCount uint32, cloneWarning, backupEligible, backupState bool, usedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.credentials[id]
	if !ok {
		return ErrNotFound
	}
	ts := usedAt.UTC()
	c.SignCount = signCount
	c.CloneWarning = cloneWarning
	c.BackupEligible = backupEligible
	c.BackupState = backupState
	c.LastUsedAt = &ts
	s.credentials[id] = c
	return nil
}

func (s *MemStore) DeleteWebAuthnCredential(_ context.Context, userID, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.credentials[id]
	if !ok || c.UserID != userID {
		return ErrNotFound
	}
	delete(s.credentials, id)
	return nil
}

func (s *MemStore) CreateWebSession(_ context.Context, sess WebSession) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[sess.TokenHash] = sess
	return nil
}

func (s *MemStore) GetWebSession(_ context.Context, tokenHash string, now time.Time) (WebSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[tokenHash]
	if !ok {
		return WebSession{}, ErrNotFound
	}
	if sess.RevokedAt != nil {
		return WebSession{}, ErrRevoked
	}
	if !sess.ExpiresAt.After(now.UTC()) {
		return WebSession{}, ErrExpired
	}
	return sess, nil
}

func (s *MemStore) TouchWebSession(_ context.Context, tokenHash string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[tokenHash]
	if !ok {
		return ErrNotFound
	}
	sess.LastSeenAt = now.UTC()
	s.sessions[tokenHash] = sess
	return nil
}

func (s *MemStore) RevokeWebSession(_ context.Context, tokenHash string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[tokenHash]
	if !ok {
		return nil
	}
	ts := now.UTC()
	sess.RevokedAt = &ts
	s.sessions[tokenHash] = sess
	return nil
}

func (s *MemStore) CreateMagicLink(_ context.Context, ml MagicLink) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.magicLinks[ml.TokenHash] = ml
	return nil
}

func (s *MemStore) ConsumeMagicLink(_ context.Context, tokenHash string, now time.Time) (MagicLink, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ml, ok := s.magicLinks[tokenHash]
	if !ok || ml.ConsumedAt != nil || !ml.ExpiresAt.After(now.UTC()) {
		return MagicLink{}, ErrNotFound
	}
	ts := now.UTC()
	ml.ConsumedAt = &ts
	s.magicLinks[tokenHash] = ml
	return ml, nil
}

func (s *MemStore) CreateInvite(_ context.Context, inv BetaInvite) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	code := strings.TrimSpace(inv.Code)
	if code == "" {
		return ErrInviteInvalid
	}
	if _, exists := s.invites[code]; exists {
		return ErrAlreadyExists
	}
	inv.Code = code
	inv.Email = normalizeEmail(inv.Email)
	if inv.MaxUses <= 0 {
		inv.MaxUses = 1
	}
	if inv.UsesCount < 0 {
		inv.UsesCount = 0
	}
	if inv.ExpiresAt != nil {
		ts := inv.ExpiresAt.UTC()
		inv.ExpiresAt = &ts
	}
	if inv.CreatedAt.IsZero() {
		inv.CreatedAt = time.Now().UTC()
	} else {
		inv.CreatedAt = inv.CreatedAt.UTC()
	}
	s.invites[code] = inv
	return nil
}

func (s *MemStore) validateInviteLocked(code, email string, now time.Time) (BetaInvite, error) {
	trimmed := strings.TrimSpace(code)
	if trimmed == "" {
		return BetaInvite{}, ErrInviteInvalid
	}
	inv, ok := s.invites[trimmed]
	if !ok {
		return BetaInvite{}, ErrNotFound
	}
	if inv.ExpiresAt != nil && !inv.ExpiresAt.After(now.UTC()) {
		return BetaInvite{}, ErrExpired
	}
	if inv.UsesCount >= inv.MaxUses {
		return BetaInvite{}, ErrAlreadyConsumed
	}
	if inv.Email != "" && normalizeEmail(inv.Email) != normalizeEmail(email) {
		return BetaInvite{}, ErrInviteInvalid
	}
	return inv, nil
}

func (s *MemStore) ValidateInvite(_ context.Context, code, email string, now time.Time) (BetaInvite, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.validateInviteLocked(code, email, now)
}

func (s *MemStore) ConsumeInvite(_ context.Context, code, email string, now time.Time) (BetaInvite, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	inv, err := s.validateInviteLocked(code, email, now)
	if err != nil {
		return BetaInvite{}, err
	}
	inv.UsesCount++
	s.invites[inv.Code] = inv
	return inv, nil
}

func (s *MemStore) UpsertOAuthClient(_ context.Context, client OAuthClient) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	client.RedirectURIs = nonNilStrings(client.RedirectURIs)
	client.GrantTypes = nonNilStrings(client.GrantTypes)
	client.ResponseTypes = nonNilStrings(client.ResponseTypes)
	s.oauthClients[client.ClientID] = client
	return nil
}

func (s *MemStore) FindOAuthClientByRegistrationHash(_ context.Context, hash string) (OAuthClient, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var best OAuthClient
	found := false
	for _, c := range s.oauthClients {
		if hash != "" && !c.IsCIMD && c.RegistrationHash == hash && (!found || c.CreatedAt.Before(best.CreatedAt)) {
			best, found = c, true
		}
	}
	if !found {
		return OAuthClient{}, ErrNotFound
	}
	return best, nil
}

func (s *MemStore) GetOAuthClient(_ context.Context, clientID string) (OAuthClient, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.oauthClients[clientID]
	if !ok {
		return OAuthClient{}, ErrNotFound
	}
	return c, nil
}

func (s *MemStore) CreateOAuthAuthCode(_ context.Context, code OAuthAuthCode) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.oauthCodes[code.CodeHash] = code
	if c, ok := s.oauthClients[code.ClientID]; ok && c.LastUsedAt == nil {
		t := code.CreatedAt.UTC()
		c.LastUsedAt = &t
		s.oauthClients[code.ClientID] = c
	}
	return nil
}

func (s *MemStore) ConsumeOAuthAuthCode(_ context.Context, codeHash string, now time.Time) (OAuthAuthCode, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.oauthCodes[codeHash]
	if !ok || c.ConsumedAt != nil || !c.ExpiresAt.After(now.UTC()) {
		return OAuthAuthCode{}, ErrNotFound
	}
	ts := now.UTC()
	c.ConsumedAt = &ts
	s.oauthCodes[codeHash] = c
	return c, nil
}

func (s *MemStore) CreateOAuthRefreshToken(_ context.Context, tok OAuthRefreshToken) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.oauthRefresh[tok.TokenHash] = tok
	return nil
}

func (s *MemStore) RotateOAuthRefreshToken(_ context.Context, oldHash, clientID, resource string, next OAuthRefreshToken, graceWindow time.Duration, now time.Time) (OAuthRefreshToken, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	old, ok := s.oauthRefresh[oldHash]
	if !ok {
		return OAuthRefreshToken{}, ErrNotFound
	}
	// Validate client_id and resource BEFORE rotating so mismatches never burn valid tokens.
	if clientID == "" || old.ClientID != clientID {
		return OAuthRefreshToken{}, ErrClientMismatch
	}
	if resource != "" && strings.TrimRight(resource, "/") != strings.TrimRight(old.Resource, "/") {
		return OAuthRefreshToken{}, ErrResourceMismatch
	}

	ts := now.UTC()
	if old.RevokedAt != nil {
		for k, rt := range s.oauthRefresh {
			if rt.FamilyID == old.FamilyID && rt.RevokedAt == nil {
				rt.RevokedAt = &ts
				s.oauthRefresh[k] = rt
			}
		}
		return OAuthRefreshToken{}, ErrTokenReuseDetected
	}
	if old.RotatedAt != nil {
		if graceWindow > 0 && ts.Sub(*old.RotatedAt) <= graceWindow {
			return OAuthRefreshToken{}, ErrConcurrentRefresh
		}
		for k, rt := range s.oauthRefresh {
			if rt.FamilyID == old.FamilyID && rt.RevokedAt == nil {
				rt.RevokedAt = &ts
				s.oauthRefresh[k] = rt
			}
		}
		return OAuthRefreshToken{}, ErrTokenReuseDetected
	}
	if !old.ExpiresAt.After(ts) {
		return OAuthRefreshToken{}, ErrExpired
	}

	old.RotatedAt = &ts
	s.oauthRefresh[oldHash] = old
	if next.FamilyID == "" {
		next.FamilyID = old.FamilyID
	}
	if next.ClientID == "" {
		next.ClientID = old.ClientID
	}
	if next.UserID == "" {
		next.UserID = old.UserID
	}
	if next.TenantID == "" {
		next.TenantID = old.TenantID
	}
	if next.Scope == "" {
		next.Scope = old.Scope
	}
	if next.Resource == "" {
		next.Resource = old.Resource
	}
	s.oauthRefresh[next.TokenHash] = next
	return old, nil
}

func (s *MemStore) RevokeOAuthRefreshToken(_ context.Context, tokenHash string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rt, ok := s.oauthRefresh[tokenHash]
	if !ok {
		return nil
	}
	ts := now.UTC()
	rt.RevokedAt = &ts
	s.oauthRefresh[tokenHash] = rt
	return nil
}

func (s *MemStore) RevokeOAuthRefreshFamily(_ context.Context, familyID string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ts := now.UTC()
	for k, rt := range s.oauthRefresh {
		if rt.FamilyID == familyID && rt.RevokedAt == nil {
			rt.RevokedAt = &ts
			s.oauthRefresh[k] = rt
		}
	}
	return nil
}

func (s *MemStore) UpsertSubscription(_ context.Context, sub Subscription) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sub.ID == "" {
		if prev, ok := s.subscriptions[sub.TenantID]; ok {
			sub.ID = prev.ID
		} else {
			sub.ID = randomID("sub")
		}
	}
	s.subscriptions[sub.TenantID] = sub
	return nil
}

func (s *MemStore) GetSubscriptionByTenant(_ context.Context, tenantID string) (Subscription, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub, ok := s.subscriptions[tenantID]
	if !ok {
		return Subscription{}, ErrNotFound
	}
	return sub, nil
}

func (s *MemStore) GetSubscriptionByStripeCustomer(_ context.Context, customerID string) (Subscription, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sub := range s.subscriptions {
		if sub.StripeCustomerID == customerID {
			return sub, nil
		}
	}
	return Subscription{}, ErrNotFound
}

func (s *MemStore) GetSubscriptionByStripeSub(_ context.Context, subID string) (Subscription, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sub := range s.subscriptions {
		if sub.StripeSubscriptionID == subID {
			return sub, nil
		}
	}
	return Subscription{}, ErrNotFound
}

func (s *MemStore) BeginStripeEvent(_ context.Context, eventID, eventType string, now time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ts := now.UTC()
	if ev, ok := s.stripeEvents[eventID]; ok {
		if ev.Status == "processed" {
			return true, nil
		}
		if ev.Status == "received" && ts.Sub(ev.ReceivedAt) < 5*time.Minute {
			return true, nil
		}
	}
	s.stripeEvents[eventID] = StripeEvent{
		EventID:    eventID,
		EventType:  eventType,
		ReceivedAt: ts,
		Status:     "received",
	}
	return false, nil
}

func (s *MemStore) FinishStripeEvent(_ context.Context, eventID, status, errMsg string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ev, ok := s.stripeEvents[eventID]
	if !ok {
		return ErrNotFound
	}
	ts := now.UTC()
	ev.Status = status
	ev.Error = errMsg
	ev.ProcessedAt = &ts
	s.stripeEvents[eventID] = ev
	return nil
}

// EnqueueJob deduplicates only against currently 'queued' jobs (matching the partial unique index in Postgres).
func (s *MemStore) EnqueueJob(_ context.Context, job Job) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if job.DedupeKey != "" {
		for _, existing := range s.jobs {
			if existing.DedupeKey == job.DedupeKey && existing.Status == "queued" {
				return false, nil
			}
		}
	}
	if job.ID == "" {
		job.ID = randomID("job")
	}
	if job.Status == "" {
		job.Status = "queued"
	}
	if job.MaxAttempts <= 0 {
		job.MaxAttempts = 3
	}
	if len(job.Payload) == 0 {
		job.Payload = json.RawMessage(`{}`)
	}
	s.jobs[job.ID] = job
	return true, nil
}

func (s *MemStore) ClaimNextJob(_ context.Context, workerID string, kinds []string, leaseTimeout time.Duration, now time.Time) (Job, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	allowed := make(map[string]bool, len(kinds))
	for _, k := range kinds {
		allowed[k] = true
	}
	ts := now.UTC()
	staleBefore := ts.Add(-leaseTimeout)

	var candidates []Job
	for _, j := range s.jobs {
		if len(allowed) > 0 && !allowed[j.Kind] {
			continue
		}
		if j.Status == "queued" && !j.RunAfter.After(ts) {
			candidates = append(candidates, j)
		} else if j.Status == "running" && leaseTimeout > 0 && j.LockedAt != nil && j.LockedAt.Before(staleBefore) && (j.MaxAttempts <= 0 || j.Attempts < j.MaxAttempts) {
			candidates = append(candidates, j)
		}
	}
	if len(candidates) == 0 {
		return Job{}, false, nil
	}
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].RunAfter.Equal(candidates[j].RunAfter) {
			return candidates[i].RunAfter.Before(candidates[j].RunAfter)
		}
		return candidates[i].CreatedAt.Before(candidates[j].CreatedAt)
	})
	chosen := candidates[0]
	chosen.Status = "running"
	chosen.Attempts++
	chosen.LockedAt = &ts
	chosen.LockedBy = workerID
	chosen.UpdatedAt = ts
	s.jobs[chosen.ID] = chosen
	return chosen, true, nil
}

func (s *MemStore) CompleteJob(_ context.Context, jobID string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[jobID]
	if !ok {
		return ErrNotFound
	}
	j.Status = "completed"
	j.UpdatedAt = now.UTC()
	j.LockedAt = nil
	j.LockedBy = ""
	s.jobs[jobID] = j
	return nil
}

func (s *MemStore) FailJob(_ context.Context, jobID string, errMsg string, nextRunAfter time.Time, permanent bool, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[jobID]
	if !ok {
		return ErrNotFound
	}
	j.LastError = errMsg
	j.UpdatedAt = now.UTC()
	j.LockedAt = nil
	j.LockedBy = ""
	switch {
	case permanent || j.Attempts >= j.MaxAttempts:
		j.Status = "failed"
	case j.DedupeKey != "" && s.hasQueuedTwinLocked(j):
		// Same semantics as PGStore: a queued twin supersedes the retry (Vera N1).
		j.Status = "completed"
		j.LastError = "superseded by queued job; last error: " + errMsg
	default:
		j.Status = "queued"
		j.RunAfter = nextRunAfter.UTC()
	}
	s.jobs[jobID] = j
	return nil
}

// GetActiveJob mirrors the PG ordering: a running job wins over a queued twin,
// then the earliest created_at.
func (s *MemStore) GetActiveJob(_ context.Context, tenantID, kind string) (Job, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var best *Job
	for _, j := range s.jobs {
		if j.TenantID != tenantID || j.Kind != kind || (j.Status != "queued" && j.Status != "running") {
			continue
		}
		cand := j
		if best == nil || activeJobLess(cand, *best) {
			best = &cand
		}
	}
	if best == nil {
		return Job{}, false, nil
	}
	return *best, true, nil
}

func activeJobLess(a, b Job) bool {
	ar, br := a.Status == "running", b.Status == "running"
	if ar != br {
		return ar
	}
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.Before(b.CreatedAt)
	}
	return a.ID < b.ID
}

func (s *MemStore) hasQueuedTwinLocked(j Job) bool {
	for id, o := range s.jobs {
		if id != j.ID && o.DedupeKey == j.DedupeKey && o.Status == "queued" {
			return true
		}
	}
	return false
}

func (s *MemStore) CreateCuratorRun(_ context.Context, run CuratorRun) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.curatorRuns = append(s.curatorRuns, run)
	return nil
}

func (s *MemStore) FinishCuratorRun(_ context.Context, run CuratorRun) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.curatorRuns {
		if s.curatorRuns[i].ID == run.ID {
			s.curatorRuns[i] = run
			return nil
		}
	}
	return ErrNotFound
}

func (s *MemStore) GetLatestCompletedCuratorRun(_ context.Context, tenantID string) (CuratorRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.curatorRuns) - 1; i >= 0; i-- {
		r := s.curatorRuns[i]
		if r.TenantID == tenantID && r.Status == "completed" && r.CommitSHA != "" {
			return r, nil
		}
	}
	return CuratorRun{}, ErrNotFound
}

func (s *MemStore) MarkCuratorRunReverted(_ context.Context, tenantID, runID, revertedBySHA string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.curatorRuns) - 1; i >= 0; i-- {
		r := s.curatorRuns[i]
		if r.TenantID != tenantID {
			continue
		}
		if runID != "" && r.ID != runID {
			continue
		}
		if r.Status == "completed" {
			r.Status = "reverted"
			r.RevertedBySHA = revertedBySHA
			s.curatorRuns[i] = r
			return nil
		}
	}
	return ErrNotFound
}

func (s *MemStore) ListCuratorRuns(_ context.Context, tenantID string, limit int) ([]CuratorRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 {
		limit = 20
	}
	out := []CuratorRun{}
	for i := len(s.curatorRuns) - 1; i >= 0; i-- {
		if s.curatorRuns[i].TenantID == tenantID {
			out = append(out, s.curatorRuns[i])
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func cloneImportJob(ij ImportJob) ImportJob {
	if ij.Warnings == nil {
		ij.Warnings = []string{}
	} else {
		cp := make([]string, len(ij.Warnings))
		copy(cp, ij.Warnings)
		ij.Warnings = cp
	}
	if ij.FinishedAt != nil {
		t := *ij.FinishedAt
		ij.FinishedAt = &t
	}
	return ij
}

func (s *MemStore) CreateImportJob(_ context.Context, ij ImportJob) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ij.ID == "" {
		ij.ID = randomID("imp")
	}
	if ij.Status == "" {
		ij.Status = "queued"
	}
	s.importJobs[ij.ID] = cloneImportJob(ij)
	return nil
}

func (s *MemStore) UpdateImportJobProgress(_ context.Context, ij ImportJob) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	prev, ok := s.importJobs[ij.ID]
	if !ok || prev.TenantID != ij.TenantID {
		return ErrNotFound
	}
	prev.Status = ij.Status
	prev.FilesTotal = ij.FilesTotal
	prev.NotesImported = ij.NotesImported
	prev.NotesSkipped = ij.NotesSkipped
	prev.BytesWritten = ij.BytesWritten
	prev.Warnings = nonNilStrings(ij.Warnings)
	prev.ErrorMessage = ij.ErrorMessage
	prev.FinishedAt = ij.FinishedAt
	s.importJobs[ij.ID] = cloneImportJob(prev)
	return nil
}

func (s *MemStore) GetImportJob(_ context.Context, tenantID, id string) (ImportJob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ij, ok := s.importJobs[id]
	if !ok || ij.TenantID != tenantID {
		return ImportJob{}, ErrNotFound
	}
	return cloneImportJob(ij), nil
}

func (s *MemStore) ListImportJobs(_ context.Context, tenantID string, limit int) ([]ImportJob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 {
		limit = 10
	}
	var out []ImportJob
	for _, ij := range s.importJobs {
		if ij.TenantID == tenantID {
			out = append(out, cloneImportJob(ij))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	if out == nil {
		out = []ImportJob{}
	}
	return out, nil
}
