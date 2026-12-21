package cloud

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	DefaultMaxTenants = 40
	DefaultTrialDays  = 14
)

var (
	ErrNotFound            = errors.New("not found")
	ErrAlreadyExists       = errors.New("already exists")
	ErrBetaCapacityReached = errors.New("beta capacity reached")
	ErrAlreadyConsumed     = errors.New("already consumed")
	ErrExpired             = errors.New("expired")
	ErrRevoked             = errors.New("revoked")
	ErrTokenReuseDetected  = errors.New("refresh token reuse detected")
	ErrConcurrentRefresh   = errors.New("concurrent refresh in grace window")
	ErrClientMismatch      = errors.New("client_id mismatch")
	ErrResourceMismatch    = errors.New("resource mismatch")
	ErrInviteInvalid       = errors.New("invalid invite")
)

type User struct {
	ID              string     `json:"id"`
	Email           string     `json:"email"`
	Name            string     `json:"name"`
	EmailVerifiedAt *time.Time `json:"email_verified_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

type Tenant struct {
	ID            string     `json:"id"`
	OwnerUserID   string     `json:"owner_user_id"`
	Slug          string     `json:"slug"`
	Plan          string     `json:"plan"`   // trial, personal, pro, readonly
	Status        string     `json:"status"` // active, readonly, suspended, deleted
	TrialEndsAt         *time.Time `json:"trial_ends_at,omitempty"`
	DirtySince          *time.Time `json:"dirty_since,omitempty"`
	LastCuratedAt       *time.Time `json:"last_curated_at,omitempty"`
	TokensRevokedBefore *time.Time `json:"tokens_revoked_before,omitempty"`
	StorageBytes        int64      `json:"storage_bytes"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

func (t Tenant) IsReadOnly() bool {
	return t.Status == "readonly" || t.Plan == "readonly"
}

func (t Tenant) IsSuspendedOrDeleted() bool {
	return t.Status == "suspended" || t.Status == "deleted"
}

type Subscription struct {
	ID                   string     `json:"id"`
	TenantID             string     `json:"tenant_id"`
	StripeCustomerID     string     `json:"stripe_customer_id"`
	StripeSubscriptionID string     `json:"stripe_subscription_id,omitempty"`
	StripePriceID        string     `json:"stripe_price_id,omitempty"`
	Status               string     `json:"status"`
	CurrentPeriodStart   *time.Time `json:"current_period_start,omitempty"`
	CurrentPeriodEnd     *time.Time `json:"current_period_end,omitempty"`
	CancelAtPeriodEnd    bool       `json:"cancel_at_period_end"`
	CreatedAt            time.Time  `json:"created_at"`
	UpdatedAt            time.Time  `json:"updated_at"`
}

type WebAuthnCredential struct {
	ID              string     `json:"id"`
	UserID          string     `json:"user_id"`
	CredentialID    []byte     `json:"credential_id"`
	PublicKey       []byte     `json:"public_key"`
	AttestationType string     `json:"attestation_type"`
	AAGUID          []byte     `json:"aaguid"`
	SignCount       uint32     `json:"sign_count"`
	CloneWarning    bool       `json:"clone_warning"`
	Transports      []string   `json:"transports"`
	BackupEligible  bool       `json:"backup_eligible"`
	BackupState     bool       `json:"backup_state"`
	Label           string     `json:"label"`
	CreatedAt       time.Time  `json:"created_at"`
	LastUsedAt      *time.Time `json:"last_used_at,omitempty"`
}

type WebAuthnChallenge struct {
	ID          string          `json:"id"`
	UserID      string          `json:"user_id,omitempty"`
	Kind        string          `json:"kind"` // registration, login
	Challenge   string          `json:"challenge"`
	SessionData json.RawMessage `json:"session_data"`
	ExpiresAt   time.Time       `json:"expires_at"`
	ConsumedAt  *time.Time      `json:"consumed_at,omitempty"`
	CreatedAt   time.Time       `json:"created_at"`
}

type WebSession struct {
	TokenHash  string     `json:"token_hash"`
	UserID     string     `json:"user_id"`
	TenantID   string     `json:"tenant_id"`
	ExpiresAt  time.Time  `json:"expires_at"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	LastSeenAt time.Time  `json:"last_seen_at"`
}

type MagicLink struct {
	TokenHash  string     `json:"token_hash"`
	Email      string     `json:"email"`
	UserID     string     `json:"user_id,omitempty"`
	Purpose    string     `json:"purpose"` // signup, login, recovery
	InviteCode string     `json:"invite_code,omitempty"`
	ExpiresAt  time.Time  `json:"expires_at"`
	ConsumedAt *time.Time `json:"consumed_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
}

type BetaInvite struct {
	Code      string     `json:"code"`
	Email     string     `json:"email,omitempty"`
	MaxUses   int        `json:"max_uses"`
	UsesCount int        `json:"uses_count"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	Note      string     `json:"note,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
}

type OAuthClient struct {
	ClientID                string   `json:"client_id"`
	ClientSecretHash        string   `json:"client_secret_hash,omitempty"`
	ClientName              string   `json:"client_name"`
	RedirectURIs            []string `json:"redirect_uris"`
	GrantTypes              []string `json:"grant_types"`
	ResponseTypes           []string `json:"response_types"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
	Scope                   string   `json:"scope"`
	IsCIMD                  bool     `json:"is_cimd"`
	MetadataURL             string   `json:"metadata_url,omitempty"`
	// RegistrationHash identifies identical DCR registrations so they reuse one row (Ugo R7).
	RegistrationHash string     `json:"-"`
	LastUsedAt       *time.Time `json:"-"` // set when the client first gets an auth code
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

type OAuthAuthCode struct {
	CodeHash            string     `json:"code_hash"`
	ClientID            string     `json:"client_id"`
	UserID              string     `json:"user_id"`
	TenantID            string     `json:"tenant_id"`
	RedirectURI         string     `json:"redirect_uri"`
	Scope               string     `json:"scope"`
	Resource            string     `json:"resource"`
	CodeChallenge       string     `json:"code_challenge"`
	CodeChallengeMethod string     `json:"code_challenge_method"`
	ExpiresAt           time.Time  `json:"expires_at"`
	ConsumedAt          *time.Time `json:"consumed_at,omitempty"`
	CreatedAt           time.Time  `json:"created_at"`
}

type OAuthRefreshToken struct {
	TokenHash string     `json:"token_hash"`
	FamilyID  string     `json:"family_id"`
	ClientID  string     `json:"client_id"`
	UserID    string     `json:"user_id"`
	TenantID  string     `json:"tenant_id"`
	Scope     string     `json:"scope"`
	Resource  string     `json:"resource"`
	ExpiresAt time.Time  `json:"expires_at"`
	RotatedAt *time.Time `json:"rotated_at,omitempty"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
}

type StripeEvent struct {
	EventID     string     `json:"event_id"`
	EventType   string     `json:"event_type"`
	ReceivedAt  time.Time  `json:"received_at"`
	ProcessedAt *time.Time `json:"processed_at,omitempty"`
	Status      string     `json:"status"` // received, processed, failed
	Error       string     `json:"error,omitempty"`
}

type Job struct {
	ID          string          `json:"id"`
	TenantID    string          `json:"tenant_id"`
	Kind        string          `json:"kind"` // embed, curate, export, github_sync, import
	Payload     json.RawMessage `json:"payload"`
	Status      string          `json:"status"` // queued, running, completed, failed
	Attempts    int             `json:"attempts"`
	MaxAttempts int             `json:"max_attempts"`
	RunAfter    time.Time       `json:"run_after"`
	LockedAt    *time.Time      `json:"locked_at,omitempty"`
	LockedBy    string          `json:"locked_by,omitempty"`
	LastError   string          `json:"last_error,omitempty"`
	DedupeKey   string          `json:"dedupe_key,omitempty"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

type CuratorRun struct {
	ID              string     `json:"id"`
	TenantID        string     `json:"tenant_id"`
	Status          string     `json:"status"` // running, completed, failed, reverted
	StartedAt       time.Time  `json:"started_at"`
	FinishedAt      *time.Time `json:"finished_at,omitempty"`
	CommitSHA       string     `json:"commit_sha,omitempty"`
	RevertedBySHA   string     `json:"reverted_by_sha,omitempty"`
	NotesTouched    int        `json:"notes_touched"`
	ProposalsOpened int        `json:"proposals_opened"`
	TokensIn        int        `json:"tokens_in"`
	TokensOut       int        `json:"tokens_out"`
	CostMicroUSD    int64      `json:"cost_microusd"`
	SummaryMD       string     `json:"summary_md,omitempty"`
	ErrorMessage    string     `json:"error_message,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
}

type ImportJob struct {
	ID            string     `json:"id"`
	TenantID      string     `json:"tenant_id"`
	JobID         string     `json:"job_id,omitempty"`
	SourceKind    string     `json:"source_kind"`
	Filename      string     `json:"filename"`
	Status        string     `json:"status"` // queued, running, completed, failed
	FilesTotal    int        `json:"files_total"`
	NotesImported int        `json:"notes_imported"`
	NotesSkipped  int        `json:"notes_skipped"`
	BytesWritten  int64      `json:"bytes_written"`
	Warnings      []string   `json:"warnings"`
	ErrorMessage  string     `json:"error_message,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	FinishedAt    *time.Time `json:"finished_at,omitempty"`
}

// ControlPlaneStore abstracts the shared PostgreSQL control plane (and an in-memory implementation for tests).
type ControlPlaneStore interface {
	Ping(ctx context.Context) error
	Close()

	// Users & Tenants (with atomic beta capacity cap over verified tenants; trial starts on first chat connect)
	CreateUserWithTenant(ctx context.Context, email, name string, maxTenants int, now time.Time) (User, Tenant, error)
	GetUserByID(ctx context.Context, id string) (User, error)
	GetUserByEmail(ctx context.Context, email string) (User, error)
	MarkUserEmailVerified(ctx context.Context, userID string, at time.Time) error
	PurgeUnverifiedUserAuth(ctx context.Context, userID string, now time.Time) error
	RevokeAllUserSessionsAndTokens(ctx context.Context, userID string, now time.Time) error
	GetTenantByID(ctx context.Context, id string) (Tenant, error)
	GetTenantByOwner(ctx context.Context, ownerUserID string) (Tenant, error)
	CountBillableTenants(ctx context.Context) (int, error)
	ActivateTrialIfPending(ctx context.Context, tenantID string, now time.Time) error
	UpdateTenantPlanStatus(ctx context.Context, tenantID, plan, status string, trialEndsAt *time.Time, now time.Time) error
	UpdateTenantStorageBytes(ctx context.Context, tenantID string, storageBytes int64, now time.Time) error
	MarkTenantDirty(ctx context.Context, tenantID string, now time.Time) error
	ClearTenantDirty(ctx context.Context, tenantID string, startedAt, curatedAt time.Time) error
	ListDirtyActiveTenants(ctx context.Context) ([]Tenant, error)
	ExpireTrials(ctx context.Context, now time.Time) (int, error)
	CleanupExpired(ctx context.Context, now time.Time) error

	// WebAuthn Passkeys
	CreateWebAuthnChallenge(ctx context.Context, ch WebAuthnChallenge) error
	ConsumeWebAuthnChallenge(ctx context.Context, id, kind string, now time.Time) (WebAuthnChallenge, error)
	SaveWebAuthnCredential(ctx context.Context, cred WebAuthnCredential) error
	ListWebAuthnCredentialsByUser(ctx context.Context, userID string) ([]WebAuthnCredential, error)
	GetWebAuthnCredentialByCredID(ctx context.Context, credID []byte) (WebAuthnCredential, error)
	UpdateWebAuthnCredentialUsage(ctx context.Context, id string, signCount uint32, cloneWarning, backupEligible, backupState bool, usedAt time.Time) error
	DeleteWebAuthnCredential(ctx context.Context, userID, id string) error

	// Web Sessions & Magic Links
	CreateWebSession(ctx context.Context, sess WebSession) error
	GetWebSession(ctx context.Context, tokenHash string, now time.Time) (WebSession, error)
	TouchWebSession(ctx context.Context, tokenHash string, now time.Time) error
	RevokeWebSession(ctx context.Context, tokenHash string, now time.Time) error
	CreateMagicLink(ctx context.Context, ml MagicLink) error
	ConsumeMagicLink(ctx context.Context, tokenHash string, now time.Time) (MagicLink, error)

	// Closed-beta Invites
	CreateInvite(ctx context.Context, inv BetaInvite) error
	ValidateInvite(ctx context.Context, code, email string, now time.Time) (BetaInvite, error)
	ConsumeInvite(ctx context.Context, code, email string, now time.Time) (BetaInvite, error)

	// OAuth 2.1
	UpsertOAuthClient(ctx context.Context, client OAuthClient) error
	GetOAuthClient(ctx context.Context, clientID string) (OAuthClient, error)
	// FindOAuthClientByRegistrationHash returns a DCR client registered with identical metadata.
	FindOAuthClientByRegistrationHash(ctx context.Context, hash string) (OAuthClient, error)
	CreateOAuthAuthCode(ctx context.Context, code OAuthAuthCode) error
	ConsumeOAuthAuthCode(ctx context.Context, codeHash string, now time.Time) (OAuthAuthCode, error)
	CreateOAuthRefreshToken(ctx context.Context, tok OAuthRefreshToken) error
	RotateOAuthRefreshToken(ctx context.Context, oldHash, clientID, resource string, next OAuthRefreshToken, graceWindow time.Duration, now time.Time) (OAuthRefreshToken, error)
	RevokeOAuthRefreshToken(ctx context.Context, tokenHash string, now time.Time) error
	RevokeOAuthRefreshFamily(ctx context.Context, familyID string, now time.Time) error

	// Billing & Stripe idempotency
	UpsertSubscription(ctx context.Context, sub Subscription) error
	GetSubscriptionByTenant(ctx context.Context, tenantID string) (Subscription, error)
	GetSubscriptionByStripeCustomer(ctx context.Context, customerID string) (Subscription, error)
	GetSubscriptionByStripeSub(ctx context.Context, subID string) (Subscription, error)
	BeginStripeEvent(ctx context.Context, eventID, eventType string, now time.Time) (alreadyProcessed bool, err error)
	FinishStripeEvent(ctx context.Context, eventID, status, errMsg string, now time.Time) error

	// Jobs & Curator Runs
	EnqueueJob(ctx context.Context, job Job) (bool, error)
	ClaimNextJob(ctx context.Context, workerID string, kinds []string, leaseTimeout time.Duration, now time.Time) (Job, bool, error)
	CompleteJob(ctx context.Context, jobID string, now time.Time) error
	FailJob(ctx context.Context, jobID string, errMsg string, nextRunAfter time.Time, permanent bool, now time.Time) error
	// GetActiveJob returns the earliest queued-or-running job of kind for a tenant
	// (running wins over queued), or ok=false when none is in flight.
	GetActiveJob(ctx context.Context, tenantID, kind string) (Job, bool, error)
	CreateCuratorRun(ctx context.Context, run CuratorRun) error
	FinishCuratorRun(ctx context.Context, run CuratorRun) error
	GetLatestCompletedCuratorRun(ctx context.Context, tenantID string) (CuratorRun, error)
	MarkCuratorRunReverted(ctx context.Context, tenantID, runID, revertedBySHA string) error
	ListCuratorRuns(ctx context.Context, tenantID string, limit int) ([]CuratorRun, error)

	// Cold-start Imports
	CreateImportJob(ctx context.Context, ij ImportJob) error
	UpdateImportJobProgress(ctx context.Context, ij ImportJob) error
	GetImportJob(ctx context.Context, tenantID, id string) (ImportJob, error)
	ListImportJobs(ctx context.Context, tenantID string, limit int) ([]ImportJob, error)
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func randomID(prefix string) string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	if prefix == "" {
		return hex.EncodeToString(b[:])
	}
	return prefix + "_" + hex.EncodeToString(b[:])
}

func randomToken(numBytes int) string {
	if numBytes <= 0 {
		numBytes = 32
	}
	b := make([]byte, numBytes)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func makeTenantSlug(email string) string {
	local := strings.SplitN(normalizeEmail(email), "@", 2)[0]
	var b strings.Builder
	for _, r := range local {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else if r == '-' || r == '_' || r == '.' {
			b.WriteByte('-')
		}
		if b.Len() >= 24 {
			break
		}
	}
	base := strings.Trim(b.String(), "-")
	if base == "" {
		base = "u"
	}
	var suffix [4]byte
	_, _ = rand.Read(suffix[:])
	return fmt.Sprintf("%s-%s", base, hex.EncodeToString(suffix[:]))
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func nonNilBytes(b []byte) []byte {
	if b == nil {
		return []byte{}
	}
	return b
}
