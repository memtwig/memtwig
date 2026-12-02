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

	oauthClients  map[string]OAuthClient
	oauthCodes    map[string]OAuthAuthCode
	oauthRefresh  map[string]OAuthRefreshToken
	subscriptions map[string]Subscription // keyed by tenant_id
	stripeEvents  map[string]StripeEvent

	jobs        map[string]Job
	jobDedupe   map[string]string // dedupe_key -> job_id
	curatorRuns []CuratorRun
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
		oauthClients:  make(map[string]OAuthClient),
		oauthCodes:    make(map[string]OAuthAuthCode),
		oauthRefresh:  make(map[string]OAuthRefreshToken),
		subscriptions: make(map[string]Subscription),
		stripeEvents:  make(map[string]StripeEvent),
		jobs:          make(map[string]Job),
		jobDedupe:     make(map[string]string),
	}
}

func (s *MemStore) Ping(context.Context) error { return nil }
func (s *MemStore) Close()                     {}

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

	if maxTenants > 0 {
		count := 0
		for _, t := range s.tenants {
			if t.Status == "active" || t.Status == "readonly" {
				count++
			}
		}
		if count >= maxTenants {
			return User{}, Tenant{}, ErrBetaCapacityReached
		}
	}

	trialEnd := now.UTC().Add(DefaultTrialDays * 24 * time.Hour)
	u := User{
		ID:        randomID("usr"),
		Email:     norm,
		Name:      strings.TrimSpace(name),
		CreatedAt: now.UTC(),
		UpdatedAt: now.UTC(),
	}
	t := Tenant{
		ID:          randomID("tnt"),
		OwnerUserID: u.ID,
		Slug:        makeTenantSlug(norm),
		Plan:        "trial",
		Status:      "active",
		TrialEndsAt: &trialEnd,
		CreatedAt:   now.UTC(),
		UpdatedAt:   now.UTC(),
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
	u.EmailVerifiedAt = &ts
	u.UpdatedAt = ts
	s.users[userID] = u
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
	count := 0
	for _, t := range s.tenants {
		if t.Status == "active" || t.Status == "readonly" {
			count++
		}
	}
	return count, nil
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
		t.Status = status
	}
	if trialEndsAt != nil {
		ts := trialEndsAt.UTC()
		t.TrialEndsAt = &ts
	}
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

func (s *MemStore) ClearTenantDirty(_ context.Context, tenantID string, curatedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tenants[tenantID]
	if !ok {
		return ErrNotFound
	}
	ts := curatedAt.UTC()
	t.DirtySince = nil
	t.LastCuratedAt = &ts
	t.UpdatedAt = ts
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
	if !ok || ch.Kind != kind {
		return WebAuthnChallenge{}, ErrNotFound
	}
	if ch.ConsumedAt != nil {
		return WebAuthnChallenge{}, ErrAlreadyConsumed
	}
	if !ch.ExpiresAt.After(now.UTC()) {
		return WebAuthnChallenge{}, ErrExpired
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
	s.credentials[cred.ID] = cred
	return nil
}

func (s *MemStore) ListWebAuthnCredentialsByUser(_ context.Context, userID string) ([]WebAuthnCredential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []WebAuthnCredential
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
	if !ok {
		return MagicLink{}, ErrNotFound
	}
	if ml.ConsumedAt != nil {
		return MagicLink{}, ErrAlreadyConsumed
	}
	if !ml.ExpiresAt.After(now.UTC()) {
		return MagicLink{}, ErrExpired
	}
	ts := now.UTC()
	ml.ConsumedAt = &ts
	s.magicLinks[tokenHash] = ml
	return ml, nil
}

func (s *MemStore) UpsertOAuthClient(_ context.Context, client OAuthClient) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.oauthClients[client.ClientID] = client
	return nil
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
	return nil
}

func (s *MemStore) ConsumeOAuthAuthCode(_ context.Context, codeHash string, now time.Time) (OAuthAuthCode, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.oauthCodes[codeHash]
	if !ok {
		return OAuthAuthCode{}, ErrNotFound
	}
	if c.ConsumedAt != nil {
		return OAuthAuthCode{}, ErrAlreadyConsumed
	}
	if !c.ExpiresAt.After(now.UTC()) {
		return OAuthAuthCode{}, ErrExpired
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

func (s *MemStore) RotateOAuthRefreshToken(_ context.Context, oldHash string, next OAuthRefreshToken, now time.Time) (OAuthRefreshToken, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	old, ok := s.oauthRefresh[oldHash]
	if !ok {
		return OAuthRefreshToken{}, ErrNotFound
	}
	ts := now.UTC()
	if old.RotatedAt != nil || old.RevokedAt != nil {
		// Reuse detection: revoke entire token family.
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
	if ev, ok := s.stripeEvents[eventID]; ok {
		if ev.Status == "processed" || ev.Status == "received" {
			return true, nil
		}
	}
	s.stripeEvents[eventID] = StripeEvent{
		EventID:    eventID,
		EventType:  eventType,
		ReceivedAt: now.UTC(),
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

func (s *MemStore) EnqueueJob(_ context.Context, job Job) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if job.DedupeKey != "" {
		if existingID, ok := s.jobDedupe[job.DedupeKey]; ok {
			if existing, exists := s.jobs[existingID]; exists && (existing.Status == "queued" || existing.Status == "running") {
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
	if job.DedupeKey != "" {
		s.jobDedupe[job.DedupeKey] = job.ID
	}
	return true, nil
}

func (s *MemStore) ClaimNextJob(_ context.Context, workerID string, kinds []string, now time.Time) (Job, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	allowed := make(map[string]bool, len(kinds))
	for _, k := range kinds {
		allowed[k] = true
	}
	var candidates []Job
	for _, j := range s.jobs {
		if j.Status != "queued" {
			continue
		}
		if len(allowed) > 0 && !allowed[j.Kind] {
			continue
		}
		if j.RunAfter.After(now.UTC()) {
			continue
		}
		candidates = append(candidates, j)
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
	ts := now.UTC()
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
	if j.DedupeKey != "" && s.jobDedupe[j.DedupeKey] == jobID {
		delete(s.jobDedupe, j.DedupeKey)
		j.DedupeKey = ""
	}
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
	if permanent || j.Attempts >= j.MaxAttempts {
		j.Status = "failed"
		if j.DedupeKey != "" && s.jobDedupe[j.DedupeKey] == jobID {
			delete(s.jobDedupe, j.DedupeKey)
			j.DedupeKey = ""
		}
	} else {
		j.Status = "queued"
		j.RunAfter = nextRunAfter.UTC()
	}
	s.jobs[jobID] = j
	return nil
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

func (s *MemStore) MarkCuratorRunReverted(_ context.Context, tenantID, commitSHA, revertedBySHA string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.curatorRuns) - 1; i >= 0; i-- {
		r := s.curatorRuns[i]
		if r.TenantID != tenantID {
			continue
		}
		if commitSHA != "" && r.CommitSHA != commitSHA {
			continue
		}
		if r.Status == "completed" {
			r.Status = "reverted"
			r.RevertedBySHA = revertedBySHA
			s.curatorRuns[i] = r
			return nil
		}
	}
	return nil
}

func (s *MemStore) ListCuratorRuns(_ context.Context, tenantID string, limit int) ([]CuratorRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 {
		limit = 20
	}
	var out []CuratorRun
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
