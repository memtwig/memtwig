package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/memtwig/memtwig/cloud/migrations"
)

const (
	pgBetaCapLockKey   int64 = 7429183412
	pgMigrationLockKey int64 = 7429183499
)

// PGStore is the PostgreSQL implementation of ControlPlaneStore backed by pgxpool (pure Go, zero CGO).
type PGStore struct {
	pool *pgxpool.Pool
}

func NewPGStore(ctx context.Context, databaseURL string) (*PGStore, error) {
	if strings.TrimSpace(databaseURL) == "" {
		return nil, errors.New("DATABASE_URL is required")
	}
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse postgres url: %w", err)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect postgres: %w", err)
	}
	return &PGStore{pool: pool}, nil
}

func (s *PGStore) Ping(ctx context.Context) error {
	return s.pool.Ping(ctx)
}

func (s *PGStore) Close() {
	if s != nil && s.pool != nil {
		s.pool.Close()
	}
}

// RunMigrations applies all embedded SQL migrations in lexical order under a PostgreSQL advisory lock.
func (s *PGStore) RunMigrations(ctx context.Context) error {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire migration conn: %w", err)
	}
	defer conn.Release()

	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, pgMigrationLockKey); err != nil {
		return fmt.Errorf("acquire migration lock: %w", err)
	}
	defer func() {
		_, _ = conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, pgMigrationLockKey)
	}()

	entries, err := fs.ReadDir(migrations.FS, ".")
	if err != nil {
		return fmt.Errorf("read embedded migrations: %w", err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)

	for _, name := range names {
		sqlBytes, err := fs.ReadFile(migrations.FS, name)
		if err != nil {
			return fmt.Errorf("read migration %s: %w", name, err)
		}
		if _, err := conn.Exec(ctx, string(sqlBytes)); err != nil {
			return fmt.Errorf("apply migration %s: %w", name, err)
		}
	}
	return nil
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func (s *PGStore) CreateUserWithTenant(ctx context.Context, email, name string, maxTenants int, now time.Time) (User, Tenant, error) {
	norm := normalizeEmail(email)
	if norm == "" {
		return User{}, Tenant{}, ErrNotFound
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return User{}, Tenant{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, pgBetaCapLockKey); err != nil {
		return User{}, Tenant{}, err
	}

	var existingID string
	err = tx.QueryRow(ctx, `SELECT id FROM users WHERE email = $1`, norm).Scan(&existingID)
	if err == nil {
		u, uErr := scanUserRow(tx.QueryRow(ctx,
			`SELECT id, email, name, email_verified_at, created_at, updated_at FROM users WHERE id = $1`, existingID))
		if uErr != nil {
			return User{}, Tenant{}, uErr
		}
		t, tErr := scanTenantRow(tx.QueryRow(ctx,
			`SELECT id, owner_user_id, slug, plan, status, trial_ends_at, dirty_since, last_curated_at, tokens_revoked_before, storage_bytes, created_at, updated_at
			 FROM tenants WHERE owner_user_id = $1`, existingID))
		if tErr != nil {
			return User{}, Tenant{}, tErr
		}
		return u, t, ErrAlreadyExists
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return User{}, Tenant{}, err
	}

	if maxTenants > 0 {
		var activeCount int
		if err := tx.QueryRow(ctx,
			`SELECT COUNT(*) FROM tenants t
			 JOIN users u ON u.id = t.owner_user_id
			 WHERE t.status IN ('active', 'readonly') AND u.email_verified_at IS NOT NULL`,
		).Scan(&activeCount); err != nil {
			return User{}, Tenant{}, err
		}
		if activeCount >= maxTenants {
			return User{}, Tenant{}, ErrBetaCapacityReached
		}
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

	if _, err := tx.Exec(ctx,
		`INSERT INTO users (id, email, name, email_verified_at, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6)`,
		u.ID, u.Email, u.Name, u.EmailVerifiedAt, u.CreatedAt, u.UpdatedAt,
	); err != nil {
		if isUniqueViolation(err) {
			_ = tx.Rollback(ctx)
			if existingU, uErr := s.GetUserByEmail(ctx, norm); uErr == nil {
				if existingT, tErr := s.GetTenantByOwner(ctx, existingU.ID); tErr == nil {
					return existingU, existingT, ErrAlreadyExists
				}
			}
			return User{}, Tenant{}, ErrAlreadyExists
		}
		return User{}, Tenant{}, err
	}

	if _, err := tx.Exec(ctx,
		`INSERT INTO tenants (id, owner_user_id, slug, plan, status, trial_ends_at, created_at, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		t.ID, t.OwnerUserID, t.Slug, t.Plan, t.Status, t.TrialEndsAt, t.CreatedAt, t.UpdatedAt,
	); err != nil {
		return User{}, Tenant{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return User{}, Tenant{}, err
	}
	return u, t, nil
}

func scanUserRow(row pgx.Row) (User, error) {
	var u User
	err := row.Scan(&u.ID, &u.Email, &u.Name, &u.EmailVerifiedAt, &u.CreatedAt, &u.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrNotFound
	}
	return u, err
}

func scanTenantRow(row pgx.Row) (Tenant, error) {
	var t Tenant
	err := row.Scan(
		&t.ID, &t.OwnerUserID, &t.Slug, &t.Plan, &t.Status,
		&t.TrialEndsAt, &t.DirtySince, &t.LastCuratedAt, &t.TokensRevokedBefore, &t.StorageBytes,
		&t.CreatedAt, &t.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Tenant{}, ErrNotFound
	}
	return t, err
}

func (s *PGStore) GetUserByID(ctx context.Context, id string) (User, error) {
	return scanUserRow(s.pool.QueryRow(ctx,
		`SELECT id, email, name, email_verified_at, created_at, updated_at FROM users WHERE id = $1`, id))
}

func (s *PGStore) GetUserByEmail(ctx context.Context, email string) (User, error) {
	return scanUserRow(s.pool.QueryRow(ctx,
		`SELECT id, email, name, email_verified_at, created_at, updated_at FROM users WHERE email = $1`, normalizeEmail(email)))
}

func (s *PGStore) MarkUserEmailVerified(ctx context.Context, userID string, at time.Time) error {
	ct, err := s.pool.Exec(ctx,
		`UPDATE users SET email_verified_at = COALESCE(email_verified_at, $2), updated_at = $2 WHERE id = $1`,
		userID, at.UTC())
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PGStore) PurgeUnverifiedUserAuth(ctx context.Context, userID string, now time.Time) error {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	ts := now.UTC()
	if _, err := tx.Exec(ctx, `DELETE FROM webauthn_credentials WHERE user_id = $1`, userID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE web_sessions SET revoked_at = COALESCE(revoked_at, $2) WHERE user_id = $1`, userID, ts); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE oauth_refresh_tokens SET revoked_at = COALESCE(revoked_at, $2) WHERE user_id = $1`, userID, ts); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE tenants SET tokens_revoked_before = GREATEST(COALESCE(tokens_revoked_before, $2), $2), updated_at = $2 WHERE owner_user_id = $1`, userID, ts); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *PGStore) RevokeAllUserSessionsAndTokens(ctx context.Context, userID string, now time.Time) error {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	ts := now.UTC()
	if _, err := tx.Exec(ctx, `UPDATE web_sessions SET revoked_at = COALESCE(revoked_at, $2) WHERE user_id = $1`, userID, ts); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE oauth_refresh_tokens SET revoked_at = COALESCE(revoked_at, $2) WHERE user_id = $1`, userID, ts); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE tenants SET tokens_revoked_before = GREATEST(COALESCE(tokens_revoked_before, $2), $2), updated_at = $2 WHERE owner_user_id = $1`, userID, ts); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *PGStore) GetTenantByID(ctx context.Context, id string) (Tenant, error) {
	return scanTenantRow(s.pool.QueryRow(ctx,
		`SELECT id, owner_user_id, slug, plan, status, trial_ends_at, dirty_since, last_curated_at, tokens_revoked_before, storage_bytes, created_at, updated_at
		 FROM tenants WHERE id = $1`, id))
}

func (s *PGStore) GetTenantByOwner(ctx context.Context, ownerUserID string) (Tenant, error) {
	return scanTenantRow(s.pool.QueryRow(ctx,
		`SELECT id, owner_user_id, slug, plan, status, trial_ends_at, dirty_since, last_curated_at, tokens_revoked_before, storage_bytes, created_at, updated_at
		 FROM tenants WHERE owner_user_id = $1`, ownerUserID))
}

func (s *PGStore) CountBillableTenants(ctx context.Context) (int, error) {
	var count int
	err := s.pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM tenants t
		 JOIN users u ON u.id = t.owner_user_id
		 WHERE t.status IN ('active', 'readonly') AND u.email_verified_at IS NOT NULL`,
	).Scan(&count)
	return count, err
}

func (s *PGStore) ActivateTrialIfPending(ctx context.Context, tenantID string, now time.Time) error {
	ts := now.UTC()
	trialEnd := ts.Add(DefaultTrialDays * 24 * time.Hour)
	_, err := s.pool.Exec(ctx,
		`UPDATE tenants
		 SET trial_ends_at = $2, updated_at = $3
		 WHERE id = $1 AND plan = 'trial' AND status = 'active' AND trial_ends_at IS NULL`,
		tenantID, trialEnd, ts,
	)
	return err
}

func (s *PGStore) UpdateTenantPlanStatus(ctx context.Context, tenantID, plan, status string, trialEndsAt *time.Time, now time.Time) error {
	ct, err := s.pool.Exec(ctx,
		`UPDATE tenants
		 SET plan = COALESCE(NULLIF($2, ''), plan),
		     status = CASE
		         WHEN status IN ('suspended', 'deleted') AND COALESCE(NULLIF($3, ''), '') NOT IN ('suspended', 'deleted') THEN status
		         ELSE COALESCE(NULLIF($3, ''), status)
		     END,
		     trial_ends_at = COALESCE($4, trial_ends_at),
		     updated_at = $5
		 WHERE id = $1`,
		tenantID, plan, status, trialEndsAt, now.UTC(),
	)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PGStore) UpdateTenantStorageBytes(ctx context.Context, tenantID string, storageBytes int64, now time.Time) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE tenants SET storage_bytes = $2, updated_at = $3 WHERE id = $1`,
		tenantID, storageBytes, now.UTC(),
	)
	return err
}

func (s *PGStore) MarkTenantDirty(ctx context.Context, tenantID string, now time.Time) error {
	ct, err := s.pool.Exec(ctx,
		`UPDATE tenants SET dirty_since = COALESCE(dirty_since, $2), updated_at = $2 WHERE id = $1`,
		tenantID, now.UTC())
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PGStore) ClearTenantDirty(ctx context.Context, tenantID string, startedAt, curatedAt time.Time) error {
	ct, err := s.pool.Exec(ctx,
		`UPDATE tenants
		 SET last_curated_at = $3,
		     dirty_since = CASE WHEN updated_at <= $2 THEN NULL ELSE dirty_since END,
		     updated_at = CASE WHEN updated_at <= $2 THEN $3 ELSE updated_at END
		 WHERE id = $1`,
		tenantID, startedAt.UTC(), curatedAt.UTC())
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PGStore) ListDirtyActiveTenants(ctx context.Context) ([]Tenant, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, owner_user_id, slug, plan, status, trial_ends_at, dirty_since, last_curated_at, tokens_revoked_before, storage_bytes, created_at, updated_at
		 FROM tenants
		 WHERE status = 'active' AND dirty_since IS NOT NULL
		 ORDER BY dirty_since ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Tenant{}
	for rows.Next() {
		var t Tenant
		if err := rows.Scan(
			&t.ID, &t.OwnerUserID, &t.Slug, &t.Plan, &t.Status,
			&t.TrialEndsAt, &t.DirtySince, &t.LastCuratedAt, &t.TokensRevokedBefore, &t.StorageBytes,
			&t.CreatedAt, &t.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *PGStore) ExpireTrials(ctx context.Context, now time.Time) (int, error) {
	ct, err := s.pool.Exec(ctx,
		`UPDATE tenants t
		 SET plan = 'readonly', status = 'readonly', updated_at = $1
		 WHERE t.plan = 'trial'
		   AND t.status = 'active'
		   AND t.trial_ends_at IS NOT NULL
		   AND t.trial_ends_at <= $1
		   AND NOT EXISTS (
		       SELECT 1 FROM subscriptions sub
		       WHERE sub.tenant_id = t.id AND sub.status IN ('active', 'trialing')
		   )`,
		now.UTC(),
	)
	if err != nil {
		return 0, err
	}
	return int(ct.RowsAffected()), nil
}

func (s *PGStore) CleanupExpired(ctx context.Context, now time.Time) error {
	ts := now.UTC()
	queries := []string{
		`DELETE FROM webauthn_challenges WHERE expires_at <= $1`,
		`DELETE FROM magic_links WHERE expires_at <= $1`,
		`DELETE FROM oauth_auth_codes WHERE expires_at <= $1`,
		`DELETE FROM web_sessions WHERE expires_at <= $1 OR revoked_at IS NOT NULL`,
	}
	for _, q := range queries {
		if _, err := s.pool.Exec(ctx, q, ts); err != nil {
			return err
		}
	}
	if _, err := s.pool.Exec(ctx,
		`DELETE FROM users WHERE email_verified_at IS NULL AND created_at < $1`,
		ts.Add(-24*time.Hour),
	); err != nil {
		return err
	}
	// DCR clients never used in an authorization within 24h (Ugo R7: bounds table growth).
	_, err := s.pool.Exec(ctx,
		`DELETE FROM oauth_clients WHERE NOT is_cimd AND last_used_at IS NULL AND created_at < $1`,
		ts.Add(-UnusedOAuthClientTTL),
	)
	return err
}

func (s *PGStore) CreateWebAuthnChallenge(ctx context.Context, ch WebAuthnChallenge) error {
	if ch.ID == "" {
		ch.ID = randomID("wach")
	}
	var uid *string
	if ch.UserID != "" {
		uid = &ch.UserID
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO webauthn_challenges (id, user_id, kind, challenge, session_data, expires_at, created_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		ch.ID, uid, ch.Kind, ch.Challenge, ch.SessionData, ch.ExpiresAt.UTC(), ch.CreatedAt.UTC(),
	)
	return err
}

func (s *PGStore) ConsumeWebAuthnChallenge(ctx context.Context, id, kind string, now time.Time) (WebAuthnChallenge, error) {
	var ch WebAuthnChallenge
	var uid *string
	err := s.pool.QueryRow(ctx,
		`UPDATE webauthn_challenges
		 SET consumed_at = $3
		 WHERE id = $1 AND kind = $2 AND consumed_at IS NULL AND expires_at > $3
		 RETURNING id, user_id, kind, challenge, session_data, expires_at, consumed_at, created_at`,
		id, kind, now.UTC(),
	).Scan(&ch.ID, &uid, &ch.Kind, &ch.Challenge, &ch.SessionData, &ch.ExpiresAt, &ch.ConsumedAt, &ch.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return WebAuthnChallenge{}, ErrNotFound
	}
	if uid != nil {
		ch.UserID = *uid
	}
	return ch, err
}

func (s *PGStore) SaveWebAuthnCredential(ctx context.Context, cred WebAuthnCredential) error {
	if cred.ID == "" {
		cred.ID = randomID("pk")
	}
	transportsJSON, _ := json.Marshal(nonNilStrings(cred.Transports))
	_, err := s.pool.Exec(ctx,
		`INSERT INTO webauthn_credentials (
			id, user_id, credential_id, public_key, attestation_type, aaguid,
			sign_count, clone_warning, transports, backup_eligible, backup_state, label, created_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
		cred.ID, cred.UserID, cred.CredentialID, cred.PublicKey, cred.AttestationType, nonNilBytes(cred.AAGUID),
		int64(cred.SignCount), cred.CloneWarning, transportsJSON, cred.BackupEligible, cred.BackupState, cred.Label, cred.CreatedAt.UTC(),
	)
	if isUniqueViolation(err) {
		return ErrAlreadyExists
	}
	return err
}

func scanWebAuthnCred(scan func(dest ...any) error) (WebAuthnCredential, error) {
	var c WebAuthnCredential
	var signCount int64
	var transportsRaw []byte
	err := scan(
		&c.ID, &c.UserID, &c.CredentialID, &c.PublicKey, &c.AttestationType, &c.AAGUID,
		&signCount, &c.CloneWarning, &transportsRaw, &c.BackupEligible, &c.BackupState,
		&c.Label, &c.CreatedAt, &c.LastUsedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return WebAuthnCredential{}, ErrNotFound
	}
	if err != nil {
		return WebAuthnCredential{}, err
	}
	c.SignCount = uint32(signCount)
	c.Transports = []string{}
	if len(transportsRaw) > 0 {
		_ = json.Unmarshal(transportsRaw, &c.Transports)
	}
	return c, nil
}

func (s *PGStore) ListWebAuthnCredentialsByUser(ctx context.Context, userID string) ([]WebAuthnCredential, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, user_id, credential_id, public_key, attestation_type, aaguid,
		        sign_count, clone_warning, transports, backup_eligible, backup_state, label, created_at, last_used_at
		 FROM webauthn_credentials WHERE user_id = $1 ORDER BY created_at ASC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WebAuthnCredential{}
	for rows.Next() {
		c, err := scanWebAuthnCred(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *PGStore) GetWebAuthnCredentialByCredID(ctx context.Context, credID []byte) (WebAuthnCredential, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT id, user_id, credential_id, public_key, attestation_type, aaguid,
		        sign_count, clone_warning, transports, backup_eligible, backup_state, label, created_at, last_used_at
		 FROM webauthn_credentials WHERE credential_id = $1`, credID)
	return scanWebAuthnCred(row.Scan)
}

func (s *PGStore) UpdateWebAuthnCredentialUsage(ctx context.Context, id string, signCount uint32, cloneWarning, backupEligible, backupState bool, usedAt time.Time) error {
	ct, err := s.pool.Exec(ctx,
		`UPDATE webauthn_credentials
		 SET sign_count = $2, clone_warning = $3, backup_eligible = $4, backup_state = $5, last_used_at = $6
		 WHERE id = $1`,
		id, int64(signCount), cloneWarning, backupEligible, backupState, usedAt.UTC(),
	)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PGStore) DeleteWebAuthnCredential(ctx context.Context, userID, id string) error {
	ct, err := s.pool.Exec(ctx, `DELETE FROM webauthn_credentials WHERE id = $1 AND user_id = $2`, id, userID)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PGStore) CreateWebSession(ctx context.Context, sess WebSession) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO web_sessions (token_hash, user_id, tenant_id, expires_at, created_at, last_seen_at)
		 VALUES ($1, $2, $3, $4, $5, $6)`,
		sess.TokenHash, sess.UserID, sess.TenantID, sess.ExpiresAt.UTC(), sess.CreatedAt.UTC(), sess.LastSeenAt.UTC(),
	)
	return err
}

func (s *PGStore) GetWebSession(ctx context.Context, tokenHash string, now time.Time) (WebSession, error) {
	var sess WebSession
	err := s.pool.QueryRow(ctx,
		`SELECT token_hash, user_id, tenant_id, expires_at, revoked_at, created_at, last_seen_at
		 FROM web_sessions WHERE token_hash = $1`, tokenHash,
	).Scan(&sess.TokenHash, &sess.UserID, &sess.TenantID, &sess.ExpiresAt, &sess.RevokedAt, &sess.CreatedAt, &sess.LastSeenAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return WebSession{}, ErrNotFound
	}
	if err != nil {
		return WebSession{}, err
	}
	if sess.RevokedAt != nil {
		return WebSession{}, ErrRevoked
	}
	if !sess.ExpiresAt.After(now.UTC()) {
		return WebSession{}, ErrExpired
	}
	return sess, nil
}

func (s *PGStore) TouchWebSession(ctx context.Context, tokenHash string, now time.Time) error {
	_, err := s.pool.Exec(ctx, `UPDATE web_sessions SET last_seen_at = $2 WHERE token_hash = $1`, tokenHash, now.UTC())
	return err
}

func (s *PGStore) RevokeWebSession(ctx context.Context, tokenHash string, now time.Time) error {
	_, err := s.pool.Exec(ctx, `UPDATE web_sessions SET revoked_at = COALESCE(revoked_at, $2) WHERE token_hash = $1`, tokenHash, now.UTC())
	return err
}

func (s *PGStore) CreateMagicLink(ctx context.Context, ml MagicLink) error {
	var uid *string
	if ml.UserID != "" {
		uid = &ml.UserID
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO magic_links (token_hash, email, user_id, purpose, invite_code, expires_at, created_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		ml.TokenHash, normalizeEmail(ml.Email), uid, ml.Purpose, strings.TrimSpace(ml.InviteCode), ml.ExpiresAt.UTC(), ml.CreatedAt.UTC(),
	)
	return err
}

func (s *PGStore) ConsumeMagicLink(ctx context.Context, tokenHash string, now time.Time) (MagicLink, error) {
	var ml MagicLink
	var uid *string
	err := s.pool.QueryRow(ctx,
		`UPDATE magic_links
		 SET consumed_at = $2
		 WHERE token_hash = $1 AND consumed_at IS NULL AND expires_at > $2
		 RETURNING token_hash, email, user_id, purpose, invite_code, expires_at, consumed_at, created_at`,
		tokenHash, now.UTC(),
	).Scan(&ml.TokenHash, &ml.Email, &uid, &ml.Purpose, &ml.InviteCode, &ml.ExpiresAt, &ml.ConsumedAt, &ml.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return MagicLink{}, ErrNotFound
	}
	if uid != nil {
		ml.UserID = *uid
	}
	return ml, err
}

func (s *PGStore) CreateInvite(ctx context.Context, inv BetaInvite) error {
	code := strings.TrimSpace(inv.Code)
	if code == "" {
		return ErrInviteInvalid
	}
	maxUses := inv.MaxUses
	if maxUses <= 0 {
		maxUses = 1
	}
	usesCount := inv.UsesCount
	if usesCount < 0 {
		usesCount = 0
	}
	createdAt := inv.CreatedAt.UTC()
	if inv.CreatedAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	var expiresAt *time.Time
	if inv.ExpiresAt != nil {
		ts := inv.ExpiresAt.UTC()
		expiresAt = &ts
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO beta_invites (code, email, max_uses, uses_count, expires_at, note, created_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		code, normalizeEmail(inv.Email), maxUses, usesCount, expiresAt, inv.Note, createdAt,
	)
	if isUniqueViolation(err) {
		return ErrAlreadyExists
	}
	return err
}

func (s *PGStore) ValidateInvite(ctx context.Context, code, email string, now time.Time) (BetaInvite, error) {
	trimmed := strings.TrimSpace(code)
	if trimmed == "" {
		return BetaInvite{}, ErrInviteInvalid
	}
	var inv BetaInvite
	err := s.pool.QueryRow(ctx,
		`SELECT code, email, max_uses, uses_count, expires_at, note, created_at
		 FROM beta_invites WHERE code = $1`, trimmed,
	).Scan(&inv.Code, &inv.Email, &inv.MaxUses, &inv.UsesCount, &inv.ExpiresAt, &inv.Note, &inv.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return BetaInvite{}, ErrNotFound
	}
	if err != nil {
		return BetaInvite{}, err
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

func (s *PGStore) ConsumeInvite(ctx context.Context, code, email string, now time.Time) (BetaInvite, error) {
	trimmed := strings.TrimSpace(code)
	if trimmed == "" {
		return BetaInvite{}, ErrInviteInvalid
	}
	var inv BetaInvite
	err := s.pool.QueryRow(ctx,
		`UPDATE beta_invites
		 SET uses_count = uses_count + 1
		 WHERE code = $1
		   AND uses_count < max_uses
		   AND (expires_at IS NULL OR expires_at > $2)
		   AND (email = '' OR LOWER(email) = $3)
		 RETURNING code, email, max_uses, uses_count, expires_at, note, created_at`,
		trimmed, now.UTC(), normalizeEmail(email),
	).Scan(&inv.Code, &inv.Email, &inv.MaxUses, &inv.UsesCount, &inv.ExpiresAt, &inv.Note, &inv.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return BetaInvite{}, ErrInviteInvalid
	}
	return inv, err
}

func (s *PGStore) UpsertOAuthClient(ctx context.Context, client OAuthClient) error {
	redirJSON, _ := json.Marshal(nonNilStrings(client.RedirectURIs))
	grantsJSON, _ := json.Marshal(nonNilStrings(client.GrantTypes))
	respsJSON, _ := json.Marshal(nonNilStrings(client.ResponseTypes))
	var secretHash, metaURL *string
	if client.ClientSecretHash != "" {
		secretHash = &client.ClientSecretHash
	}
	if client.MetadataURL != "" {
		metaURL = &client.MetadataURL
	}
	var regHash *string
	if client.RegistrationHash != "" {
		regHash = &client.RegistrationHash
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO oauth_clients (
			client_id, client_secret_hash, client_name, redirect_uris, grant_types, response_types,
			token_endpoint_auth_method, scope, is_cimd, metadata_url, created_at, updated_at, registration_hash
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
		ON CONFLICT (client_id) DO UPDATE SET
			client_secret_hash = EXCLUDED.client_secret_hash,
			client_name = EXCLUDED.client_name,
			redirect_uris = EXCLUDED.redirect_uris,
			grant_types = EXCLUDED.grant_types,
			response_types = EXCLUDED.response_types,
			token_endpoint_auth_method = EXCLUDED.token_endpoint_auth_method,
			scope = EXCLUDED.scope,
			is_cimd = EXCLUDED.is_cimd,
			metadata_url = EXCLUDED.metadata_url,
			updated_at = EXCLUDED.updated_at,
			registration_hash = EXCLUDED.registration_hash`,
		client.ClientID, secretHash, client.ClientName, redirJSON, grantsJSON, respsJSON,
		client.TokenEndpointAuthMethod, client.Scope, client.IsCIMD, metaURL,
		client.CreatedAt.UTC(), client.UpdatedAt.UTC(), regHash,
	)
	return err
}

const oauthClientColumns = `client_id, client_secret_hash, client_name, redirect_uris, grant_types, response_types,
		token_endpoint_auth_method, scope, is_cimd, metadata_url, created_at, updated_at, registration_hash, last_used_at`

func scanOAuthClient(row pgx.Row) (OAuthClient, error) {
	var c OAuthClient
	var secretHash, metaURL, regHash *string
	var redirRaw, grantsRaw, respsRaw []byte
	err := row.Scan(
		&c.ClientID, &secretHash, &c.ClientName, &redirRaw, &grantsRaw, &respsRaw,
		&c.TokenEndpointAuthMethod, &c.Scope, &c.IsCIMD, &metaURL, &c.CreatedAt, &c.UpdatedAt,
		&regHash, &c.LastUsedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return OAuthClient{}, ErrNotFound
	}
	if err != nil {
		return OAuthClient{}, err
	}
	if secretHash != nil {
		c.ClientSecretHash = *secretHash
	}
	if metaURL != nil {
		c.MetadataURL = *metaURL
	}
	if regHash != nil {
		c.RegistrationHash = *regHash
	}
	c.RedirectURIs = []string{}
	c.GrantTypes = []string{}
	c.ResponseTypes = []string{}
	_ = json.Unmarshal(redirRaw, &c.RedirectURIs)
	_ = json.Unmarshal(grantsRaw, &c.GrantTypes)
	_ = json.Unmarshal(respsRaw, &c.ResponseTypes)
	return c, nil
}

func (s *PGStore) GetOAuthClient(ctx context.Context, clientID string) (OAuthClient, error) {
	return scanOAuthClient(s.pool.QueryRow(ctx,
		`SELECT `+oauthClientColumns+` FROM oauth_clients WHERE client_id = $1`, clientID))
}

func (s *PGStore) FindOAuthClientByRegistrationHash(ctx context.Context, hash string) (OAuthClient, error) {
	if hash == "" {
		return OAuthClient{}, ErrNotFound
	}
	return scanOAuthClient(s.pool.QueryRow(ctx,
		`SELECT `+oauthClientColumns+` FROM oauth_clients
		 WHERE registration_hash = $1 AND NOT is_cimd
		 ORDER BY created_at ASC LIMIT 1`, hash))
}

func (s *PGStore) CreateOAuthAuthCode(ctx context.Context, code OAuthAuthCode) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO oauth_auth_codes (
			code_hash, client_id, user_id, tenant_id, redirect_uri, scope, resource,
			code_challenge, code_challenge_method, expires_at, created_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
		code.CodeHash, code.ClientID, code.UserID, code.TenantID, code.RedirectURI, code.Scope,
		code.Resource, code.CodeChallenge, code.CodeChallengeMethod, code.ExpiresAt.UTC(), code.CreatedAt.UTC(),
	)
	if err != nil {
		return err
	}
	// First authorization marks the client as used, exempting it from the unused-client cleanup.
	_, err = s.pool.Exec(ctx,
		`UPDATE oauth_clients SET last_used_at = $2 WHERE client_id = $1 AND last_used_at IS NULL`,
		code.ClientID, code.CreatedAt.UTC())
	return err
}

func (s *PGStore) ConsumeOAuthAuthCode(ctx context.Context, codeHash string, now time.Time) (OAuthAuthCode, error) {
	var c OAuthAuthCode
	err := s.pool.QueryRow(ctx,
		`UPDATE oauth_auth_codes
		 SET consumed_at = $2
		 WHERE code_hash = $1 AND consumed_at IS NULL AND expires_at > $2
		 RETURNING code_hash, client_id, user_id, tenant_id, redirect_uri, scope, resource,
		           code_challenge, code_challenge_method, expires_at, consumed_at, created_at`,
		codeHash, now.UTC(),
	).Scan(
		&c.CodeHash, &c.ClientID, &c.UserID, &c.TenantID, &c.RedirectURI, &c.Scope, &c.Resource,
		&c.CodeChallenge, &c.CodeChallengeMethod, &c.ExpiresAt, &c.ConsumedAt, &c.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return OAuthAuthCode{}, ErrNotFound
	}
	return c, err
}

func (s *PGStore) CreateOAuthRefreshToken(ctx context.Context, tok OAuthRefreshToken) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO oauth_refresh_tokens (
			token_hash, family_id, client_id, user_id, tenant_id, scope, resource, expires_at, created_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		tok.TokenHash, tok.FamilyID, tok.ClientID, tok.UserID, tok.TenantID,
		tok.Scope, tok.Resource, tok.ExpiresAt.UTC(), tok.CreatedAt.UTC(),
	)
	return err
}

func (s *PGStore) RotateOAuthRefreshToken(ctx context.Context, oldHash, clientID, resource string, next OAuthRefreshToken, graceWindow time.Duration, now time.Time) (OAuthRefreshToken, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return OAuthRefreshToken{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var old OAuthRefreshToken
	err = tx.QueryRow(ctx,
		`SELECT token_hash, family_id, client_id, user_id, tenant_id, scope, resource, expires_at, rotated_at, revoked_at, created_at
		 FROM oauth_refresh_tokens WHERE token_hash = $1 FOR UPDATE`, oldHash,
	).Scan(
		&old.TokenHash, &old.FamilyID, &old.ClientID, &old.UserID, &old.TenantID,
		&old.Scope, &old.Resource, &old.ExpiresAt, &old.RotatedAt, &old.RevokedAt, &old.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return OAuthRefreshToken{}, ErrNotFound
	}
	if err != nil {
		return OAuthRefreshToken{}, err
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
		if _, err := tx.Exec(ctx,
			`UPDATE oauth_refresh_tokens SET revoked_at = COALESCE(revoked_at, $2) WHERE family_id = $1`,
			old.FamilyID, ts,
		); err != nil {
			return OAuthRefreshToken{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return OAuthRefreshToken{}, err
		}
		return OAuthRefreshToken{}, ErrTokenReuseDetected
	}
	if old.RotatedAt != nil {
		if graceWindow > 0 && ts.Sub(*old.RotatedAt) <= graceWindow {
			return OAuthRefreshToken{}, ErrConcurrentRefresh
		}
		if _, err := tx.Exec(ctx,
			`UPDATE oauth_refresh_tokens SET revoked_at = COALESCE(revoked_at, $2) WHERE family_id = $1`,
			old.FamilyID, ts,
		); err != nil {
			return OAuthRefreshToken{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return OAuthRefreshToken{}, err
		}
		return OAuthRefreshToken{}, ErrTokenReuseDetected
	}
	if !old.ExpiresAt.After(ts) {
		return OAuthRefreshToken{}, ErrExpired
	}

	if _, err := tx.Exec(ctx, `UPDATE oauth_refresh_tokens SET rotated_at = $2 WHERE token_hash = $1`, oldHash, ts); err != nil {
		return OAuthRefreshToken{}, err
	}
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
	if _, err := tx.Exec(ctx,
		`INSERT INTO oauth_refresh_tokens (
			token_hash, family_id, client_id, user_id, tenant_id, scope, resource, expires_at, created_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		next.TokenHash, next.FamilyID, next.ClientID, next.UserID, next.TenantID,
		next.Scope, next.Resource, next.ExpiresAt.UTC(), next.CreatedAt.UTC(),
	); err != nil {
		return OAuthRefreshToken{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return OAuthRefreshToken{}, err
	}
	return old, nil
}

func (s *PGStore) RevokeOAuthRefreshToken(ctx context.Context, tokenHash string, now time.Time) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE oauth_refresh_tokens SET revoked_at = COALESCE(revoked_at, $2) WHERE token_hash = $1`,
		tokenHash, now.UTC())
	return err
}

func (s *PGStore) RevokeOAuthRefreshFamily(ctx context.Context, familyID string, now time.Time) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE oauth_refresh_tokens SET revoked_at = COALESCE(revoked_at, $2) WHERE family_id = $1`,
		familyID, now.UTC())
	return err
}

func (s *PGStore) UpsertSubscription(ctx context.Context, sub Subscription) error {
	if sub.ID == "" {
		sub.ID = randomID("sub")
	}
	var stripeSubID *string
	if sub.StripeSubscriptionID != "" {
		stripeSubID = &sub.StripeSubscriptionID
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO subscriptions (
			id, tenant_id, stripe_customer_id, stripe_subscription_id, stripe_price_id,
			status, current_period_start, current_period_end, cancel_at_period_end, created_at, updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
		ON CONFLICT (tenant_id) DO UPDATE SET
			stripe_customer_id = EXCLUDED.stripe_customer_id,
			stripe_subscription_id = COALESCE(EXCLUDED.stripe_subscription_id, subscriptions.stripe_subscription_id),
			stripe_price_id = COALESCE(NULLIF(EXCLUDED.stripe_price_id, ''), subscriptions.stripe_price_id),
			status = EXCLUDED.status,
			current_period_start = COALESCE(EXCLUDED.current_period_start, subscriptions.current_period_start),
			current_period_end = COALESCE(EXCLUDED.current_period_end, subscriptions.current_period_end),
			cancel_at_period_end = EXCLUDED.cancel_at_period_end,
			updated_at = EXCLUDED.updated_at`,
		sub.ID, sub.TenantID, sub.StripeCustomerID, stripeSubID, sub.StripePriceID,
		sub.Status, sub.CurrentPeriodStart, sub.CurrentPeriodEnd, sub.CancelAtPeriodEnd,
		sub.CreatedAt.UTC(), sub.UpdatedAt.UTC(),
	)
	return err
}

func scanSubRow(row pgx.Row) (Subscription, error) {
	var sub Subscription
	var stripeSubID *string
	err := row.Scan(
		&sub.ID, &sub.TenantID, &sub.StripeCustomerID, &stripeSubID, &sub.StripePriceID,
		&sub.Status, &sub.CurrentPeriodStart, &sub.CurrentPeriodEnd, &sub.CancelAtPeriodEnd,
		&sub.CreatedAt, &sub.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Subscription{}, ErrNotFound
	}
	if stripeSubID != nil {
		sub.StripeSubscriptionID = *stripeSubID
	}
	return sub, err
}

func (s *PGStore) GetSubscriptionByTenant(ctx context.Context, tenantID string) (Subscription, error) {
	return scanSubRow(s.pool.QueryRow(ctx,
		`SELECT id, tenant_id, stripe_customer_id, stripe_subscription_id, stripe_price_id,
		        status, current_period_start, current_period_end, cancel_at_period_end, created_at, updated_at
		 FROM subscriptions WHERE tenant_id = $1`, tenantID))
}

func (s *PGStore) GetSubscriptionByStripeCustomer(ctx context.Context, customerID string) (Subscription, error) {
	return scanSubRow(s.pool.QueryRow(ctx,
		`SELECT id, tenant_id, stripe_customer_id, stripe_subscription_id, stripe_price_id,
		        status, current_period_start, current_period_end, cancel_at_period_end, created_at, updated_at
		 FROM subscriptions WHERE stripe_customer_id = $1`, customerID))
}

func (s *PGStore) GetSubscriptionByStripeSub(ctx context.Context, subID string) (Subscription, error) {
	return scanSubRow(s.pool.QueryRow(ctx,
		`SELECT id, tenant_id, stripe_customer_id, stripe_subscription_id, stripe_price_id,
		        status, current_period_start, current_period_end, cancel_at_period_end, created_at, updated_at
		 FROM subscriptions WHERE stripe_subscription_id = $1`, subID))
}

// BeginStripeEvent atomically claims an event for processing, allowing safe retries on failed
// or crashed-in-received (>5m stale) events.
func (s *PGStore) BeginStripeEvent(ctx context.Context, eventID, eventType string, now time.Time) (bool, error) {
	var claimedID string
	err := s.pool.QueryRow(ctx,
		`INSERT INTO stripe_events (event_id, event_type, received_at, status, error)
		 VALUES ($1, $2, $3, 'received', '')
		 ON CONFLICT (event_id) DO UPDATE
		 SET status = 'received', error = '', received_at = $3
		 WHERE stripe_events.status = 'failed'
		    OR (stripe_events.status = 'received' AND stripe_events.received_at < $3 - INTERVAL '5 minutes')
		 RETURNING event_id`,
		eventID, eventType, now.UTC(),
	).Scan(&claimedID)
	if errors.Is(err, pgx.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, nil
}

func (s *PGStore) FinishStripeEvent(ctx context.Context, eventID, status, errMsg string, now time.Time) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE stripe_events SET status = $2, error = $3, processed_at = $4 WHERE event_id = $1`,
		eventID, status, errMsg, now.UTC())
	return err
}

func (s *PGStore) EnqueueJob(ctx context.Context, job Job) (bool, error) {
	if job.ID == "" {
		job.ID = randomID("job")
	}
	if job.MaxAttempts <= 0 {
		job.MaxAttempts = 3
	}
	if len(job.Payload) == 0 {
		job.Payload = json.RawMessage(`{}`)
	}
	var dedupe *string
	if job.DedupeKey != "" {
		dedupe = &job.DedupeKey
	}
	ct, err := s.pool.Exec(ctx,
		`INSERT INTO jobs (id, tenant_id, kind, payload, status, attempts, max_attempts, run_after, dedupe_key, created_at, updated_at)
		 VALUES ($1,$2,$3,$4,'queued',0,$5,$6,$7,$8,$9)
		 ON CONFLICT (dedupe_key) WHERE status = 'queued' AND dedupe_key IS NOT NULL DO NOTHING`,
		job.ID, job.TenantID, job.Kind, job.Payload, job.MaxAttempts, job.RunAfter.UTC(), dedupe, job.CreatedAt.UTC(), job.UpdatedAt.UTC(),
	)
	if err != nil {
		return false, err
	}
	return ct.RowsAffected() == 1, nil
}

func (s *PGStore) ClaimNextJob(ctx context.Context, workerID string, kinds []string, leaseTimeout time.Duration, now time.Time) (Job, bool, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return Job{}, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	ts := now.UTC()
	staleBefore := ts.Add(-leaseTimeout)

	var j Job
	var dedupe, lockedBy *string
	err = tx.QueryRow(ctx,
		`WITH next_job AS (
			SELECT id FROM jobs
			WHERE (
				(status = 'queued' AND run_after <= $1)
				OR (status = 'running' AND locked_at IS NOT NULL AND locked_at < $4 AND (max_attempts <= 0 OR attempts < max_attempts))
			)
			  AND ($2::text[] IS NULL OR array_length($2::text[], 1) IS NULL OR kind = ANY($2::text[]))
			ORDER BY run_after ASC, created_at ASC
			FOR UPDATE SKIP LOCKED
			LIMIT 1
		)
		UPDATE jobs
		SET status = 'running',
		    attempts = attempts + 1,
		    locked_at = $1,
		    locked_by = $3,
		    updated_at = $1
		FROM next_job
		WHERE jobs.id = next_job.id
		RETURNING jobs.id, jobs.tenant_id, jobs.kind, jobs.payload, jobs.status,
		          jobs.attempts, jobs.max_attempts, jobs.run_after, jobs.locked_at, jobs.locked_by,
		          jobs.last_error, jobs.dedupe_key, jobs.created_at, jobs.updated_at`,
		ts, kinds, workerID, staleBefore,
	).Scan(
		&j.ID, &j.TenantID, &j.Kind, &j.Payload, &j.Status,
		&j.Attempts, &j.MaxAttempts, &j.RunAfter, &j.LockedAt, &lockedBy,
		&j.LastError, &dedupe, &j.CreatedAt, &j.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Job{}, false, nil
	}
	if err != nil {
		return Job{}, false, err
	}
	if lockedBy != nil {
		j.LockedBy = *lockedBy
	}
	if dedupe != nil {
		j.DedupeKey = *dedupe
	}
	if err := tx.Commit(ctx); err != nil {
		return Job{}, false, err
	}
	return j, true, nil
}

func (s *PGStore) CompleteJob(ctx context.Context, jobID string, now time.Time) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE jobs SET status = 'completed', locked_at = NULL, locked_by = NULL, updated_at = $2 WHERE id = $1`,
		jobID, now.UTC())
	return err
}

func (s *PGStore) FailJob(ctx context.Context, jobID string, errMsg string, nextRunAfter time.Time, permanent bool, now time.Time) error {
	if permanent {
		_, err := s.pool.Exec(ctx,
			`UPDATE jobs SET status = 'failed', last_error = $2, locked_at = NULL, locked_by = NULL, updated_at = $3 WHERE id = $1`,
			jobID, errMsg, now.UTC())
		return err
	}
	// A retryable job goes back to queued unless another queued job already holds the
	// same dedupe_key (enqueued while this one ran): then it is superseded and closed as
	// completed, since the queued twin does the same work. Without this the UPDATE hit
	// uq_jobs_dedupe_queued (23505) and the job stayed running until the lease expired
	// (Vera N1). A concurrent enqueue can still race the EXISTS check, so retry once.
	const q = `UPDATE jobs j
		 SET status = CASE
		         WHEN j.attempts >= j.max_attempts THEN 'failed'
		         WHEN j.dedupe_key IS NOT NULL AND EXISTS (
		              SELECT 1 FROM jobs o WHERE o.dedupe_key = j.dedupe_key AND o.status = 'queued' AND o.id <> j.id)
		              THEN 'completed'
		         ELSE 'queued' END,
		     last_error = CASE
		         WHEN j.attempts < j.max_attempts AND j.dedupe_key IS NOT NULL AND EXISTS (
		              SELECT 1 FROM jobs o WHERE o.dedupe_key = j.dedupe_key AND o.status = 'queued' AND o.id <> j.id)
		              THEN 'superseded by queued job; last error: ' || $2
		         ELSE $2 END,
		     run_after = $3,
		     locked_at = NULL,
		     locked_by = NULL,
		     updated_at = $4
		 WHERE j.id = $1`
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		_, err = s.pool.Exec(ctx, q, jobID, errMsg, nextRunAfter.UTC(), now.UTC())
		var pgErr *pgconn.PgError
		if err == nil || !errors.As(err, &pgErr) || pgErr.Code != "23505" {
			return err
		}
	}
	return err
}

// GetActiveJob returns the in-flight job for a tenant+kind: running wins over queued,
// then earliest created_at (mirrors MemStore.GetActiveJob).
func (s *PGStore) GetActiveJob(ctx context.Context, tenantID, kind string) (Job, bool, error) {
	var j Job
	var payload []byte
	var dedupe, lockedBy *string
	err := s.pool.QueryRow(ctx,
		`SELECT id, tenant_id, kind, payload, status, attempts, max_attempts, run_after,
		        locked_at, locked_by, last_error, dedupe_key, created_at, updated_at
		 FROM jobs
		 WHERE tenant_id = $1 AND kind = $2 AND status IN ('queued', 'running')
		 ORDER BY CASE status WHEN 'running' THEN 0 ELSE 1 END, created_at ASC, id ASC
		 LIMIT 1`,
		tenantID, kind,
	).Scan(
		&j.ID, &j.TenantID, &j.Kind, &payload, &j.Status,
		&j.Attempts, &j.MaxAttempts, &j.RunAfter, &j.LockedAt, &lockedBy,
		&j.LastError, &dedupe, &j.CreatedAt, &j.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Job{}, false, nil
	}
	if err != nil {
		return Job{}, false, err
	}
	j.Payload = payload
	if lockedBy != nil {
		j.LockedBy = *lockedBy
	}
	if dedupe != nil {
		j.DedupeKey = *dedupe
	}
	return j, true, nil
}

func (s *PGStore) CreateCuratorRun(ctx context.Context, run CuratorRun) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO curator_runs (
			id, tenant_id, status, started_at, finished_at, commit_sha, reverted_by_sha,
			notes_touched, proposals_opened, tokens_in, tokens_out, cost_microusd, summary_md, error_message, created_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)`,
		run.ID, run.TenantID, run.Status, run.StartedAt.UTC(), run.FinishedAt, run.CommitSHA, run.RevertedBySHA,
		run.NotesTouched, run.ProposalsOpened, run.TokensIn, run.TokensOut, run.CostMicroUSD,
		run.SummaryMD, run.ErrorMessage, run.CreatedAt.UTC(),
	)
	return err
}

func (s *PGStore) FinishCuratorRun(ctx context.Context, run CuratorRun) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE curator_runs
		 SET status = $2, finished_at = $3, commit_sha = $4, notes_touched = $5,
		     proposals_opened = $6, tokens_in = $7, tokens_out = $8, cost_microusd = $9,
		     summary_md = $10, error_message = $11
		 WHERE id = $1`,
		run.ID, run.Status, run.FinishedAt, run.CommitSHA, run.NotesTouched,
		run.ProposalsOpened, run.TokensIn, run.TokensOut, run.CostMicroUSD,
		run.SummaryMD, run.ErrorMessage,
	)
	return err
}

func (s *PGStore) GetLatestCompletedCuratorRun(ctx context.Context, tenantID string) (CuratorRun, error) {
	var r CuratorRun
	err := s.pool.QueryRow(ctx,
		`SELECT id, tenant_id, status, started_at, finished_at, commit_sha, reverted_by_sha,
		        notes_touched, proposals_opened, tokens_in, tokens_out, cost_microusd, summary_md, error_message, created_at
		 FROM curator_runs
		 WHERE tenant_id = $1 AND status = 'completed' AND commit_sha <> ''
		 ORDER BY created_at DESC LIMIT 1`,
		tenantID,
	).Scan(
		&r.ID, &r.TenantID, &r.Status, &r.StartedAt, &r.FinishedAt, &r.CommitSHA, &r.RevertedBySHA,
		&r.NotesTouched, &r.ProposalsOpened, &r.TokensIn, &r.TokensOut, &r.CostMicroUSD,
		&r.SummaryMD, &r.ErrorMessage, &r.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return CuratorRun{}, ErrNotFound
	}
	return r, err
}

func (s *PGStore) MarkCuratorRunReverted(ctx context.Context, tenantID, runID, revertedBySHA string) error {
	var ct pgconn.CommandTag
	var err error
	if runID != "" {
		ct, err = s.pool.Exec(ctx,
			`UPDATE curator_runs SET status = 'reverted', reverted_by_sha = $3
			 WHERE tenant_id = $1 AND id = $2 AND status = 'completed'`,
			tenantID, runID, revertedBySHA)
	} else {
		ct, err = s.pool.Exec(ctx,
			`UPDATE curator_runs SET status = 'reverted', reverted_by_sha = $2
			 WHERE id = (
				SELECT id FROM curator_runs
				WHERE tenant_id = $1 AND status = 'completed'
				ORDER BY created_at DESC LIMIT 1
			 )`,
			tenantID, revertedBySHA)
	}
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PGStore) ListCuratorRuns(ctx context.Context, tenantID string, limit int) ([]CuratorRun, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id, tenant_id, status, started_at, finished_at, commit_sha, reverted_by_sha,
		        notes_touched, proposals_opened, tokens_in, tokens_out, cost_microusd, summary_md, error_message, created_at
		 FROM curator_runs WHERE tenant_id = $1 ORDER BY created_at DESC LIMIT $2`,
		tenantID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CuratorRun{}
	for rows.Next() {
		var r CuratorRun
		if err := rows.Scan(
			&r.ID, &r.TenantID, &r.Status, &r.StartedAt, &r.FinishedAt, &r.CommitSHA, &r.RevertedBySHA,
			&r.NotesTouched, &r.ProposalsOpened, &r.TokensIn, &r.TokensOut, &r.CostMicroUSD,
			&r.SummaryMD, &r.ErrorMessage, &r.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *PGStore) CreateImportJob(ctx context.Context, ij ImportJob) error {
	if ij.ID == "" {
		ij.ID = randomID("imp")
	}
	if ij.Status == "" {
		ij.Status = "queued"
	}
	warningsJSON, err := json.Marshal(nonNilStrings(ij.Warnings))
	if err != nil {
		return err
	}
	var jobID *string
	if ij.JobID != "" {
		jobID = &ij.JobID
	}
	_, err = s.pool.Exec(ctx,
		`INSERT INTO import_jobs (
			id, tenant_id, job_id, source_kind, filename, status,
			files_total, notes_imported, notes_skipped, bytes_written,
			warnings, error_message, created_at, finished_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`,
		ij.ID, ij.TenantID, jobID, ij.SourceKind, ij.Filename, ij.Status,
		ij.FilesTotal, ij.NotesImported, ij.NotesSkipped, ij.BytesWritten,
		warningsJSON, ij.ErrorMessage, ij.CreatedAt.UTC(), ij.FinishedAt,
	)
	return err
}

func (s *PGStore) UpdateImportJobProgress(ctx context.Context, ij ImportJob) error {
	warningsJSON, err := json.Marshal(nonNilStrings(ij.Warnings))
	if err != nil {
		return err
	}
	ct, err := s.pool.Exec(ctx,
		`UPDATE import_jobs
		 SET status = $3,
		     files_total = $4,
		     notes_imported = $5,
		     notes_skipped = $6,
		     bytes_written = $7,
		     warnings = $8,
		     error_message = $9,
		     finished_at = $10
		 WHERE tenant_id = $1 AND id = $2`,
		ij.TenantID, ij.ID, ij.Status,
		ij.FilesTotal, ij.NotesImported, ij.NotesSkipped, ij.BytesWritten,
		warningsJSON, ij.ErrorMessage, ij.FinishedAt,
	)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func scanImportJobRow(row pgx.Row) (ImportJob, error) {
	var ij ImportJob
	var jobID *string
	var warningsRaw []byte
	err := row.Scan(
		&ij.ID, &ij.TenantID, &jobID, &ij.SourceKind, &ij.Filename, &ij.Status,
		&ij.FilesTotal, &ij.NotesImported, &ij.NotesSkipped, &ij.BytesWritten,
		&warningsRaw, &ij.ErrorMessage, &ij.CreatedAt, &ij.FinishedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return ImportJob{}, ErrNotFound
	}
	if err != nil {
		return ImportJob{}, err
	}
	if jobID != nil {
		ij.JobID = *jobID
	}
	if len(warningsRaw) > 0 {
		_ = json.Unmarshal(warningsRaw, &ij.Warnings)
	}
	ij.Warnings = nonNilStrings(ij.Warnings)
	return ij, nil
}

func (s *PGStore) GetImportJob(ctx context.Context, tenantID, id string) (ImportJob, error) {
	return scanImportJobRow(s.pool.QueryRow(ctx,
		`SELECT id, tenant_id, job_id, source_kind, filename, status,
		        files_total, notes_imported, notes_skipped, bytes_written,
		        warnings, error_message, created_at, finished_at
		 FROM import_jobs WHERE tenant_id = $1 AND id = $2`,
		tenantID, id))
}

func (s *PGStore) ListImportJobs(ctx context.Context, tenantID string, limit int) ([]ImportJob, error) {
	if limit <= 0 {
		limit = 10
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id, tenant_id, job_id, source_kind, filename, status,
		        files_total, notes_imported, notes_skipped, bytes_written,
		        warnings, error_message, created_at, finished_at
		 FROM import_jobs WHERE tenant_id = $1 ORDER BY created_at DESC LIMIT $2`,
		tenantID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ImportJob{}
	for rows.Next() {
		ij, err := scanImportJobRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ij)
	}
	return out, rows.Err()
}
