package identity

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tinwritescode/C3/internal/identity/identitysql"
)

var _ Repository = (*PostgresRepository)(nil)

// PostgresRepository implements Repository using sqlc-generated identitysql.Queries
// and pgx/v5 transactions with advisory locks for race-free OTP verification,
// OIDC account linking, and RFC 9700 refresh-token family serialization.
type PostgresRepository struct {
	pool    *pgxpool.Pool
	queries *identitysql.Queries
}

// NewPostgresRepository constructs a PostgreSQL-backed identity repository.
func NewPostgresRepository(pool *pgxpool.Pool) *PostgresRepository {
	return &PostgresRepository{
		pool:    pool,
		queries: identitysql.New(pool),
	}
}

// UpsertVerifiedEmailUser creates or updates a user verified by direct email ownership.
// If an unverified pre-created account exists (e.g. from an untrusted OIDC IdP), it
// deletes the unverified account (ON DELETE CASCADE removes all untrusted identities,
// refresh tokens, and pending exchange codes) so the verified owner receives a brand-new user_id.
func (r *PostgresRepository) UpsertVerifiedEmailUser(ctx context.Context, u User, _ time.Time) (User, error) {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return User{}, fmt.Errorf("begin verified email upsert tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	qtx := r.queries.WithTx(tx)
	if err := qtx.AcquireAdvisoryXactLock(ctx, "email:"+u.Email); err != nil {
		return User{}, fmt.Errorf("lock user email: %w", err)
	}

	if err := deleteUnverifiedEmailOwnerTx(ctx, qtx, u.Email); err != nil {
		return User{}, err
	}

	row, err := qtx.UpsertUserByEmail(ctx, identitysql.UpsertUserByEmailParams{
		ID:              u.ID,
		Email:           u.Email,
		DisplayName:     u.DisplayName,
		Role:            u.Role,
		EmailVerifiedAt: toPGTime(u.EmailVerifiedAt),
		CreatedAt:       u.CreatedAt,
		UpdatedAt:       u.UpdatedAt,
	})
	if err != nil {
		return User{}, fmt.Errorf("upsert verified user: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return User{}, fmt.Errorf("commit verified user tx: %w", err)
	}
	return toDomainUser(row), nil
}

// deleteUnverifiedEmailOwnerTx removes an unverified pre-created user row (if one exists
// for email) while holding the email advisory lock. PostgreSQL ON DELETE CASCADE removes
// all untrusted user_identities, refresh_tokens, and pending oidc_exchange_codes atomically,
// ensuring the verified owner gets a brand-new user_id isolated from any previously issued JWTs.
func deleteUnverifiedEmailOwnerTx(ctx context.Context, qtx *identitysql.Queries, email string) error {
	existing, err := qtx.GetUserByEmailForUpdate(ctx, email)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return fmt.Errorf("lookup user by email: %w", err)
	}
	if !existing.EmailVerifiedAt.Valid {
		if err := qtx.DeleteUnverifiedUserByID(ctx, existing.ID); err != nil {
			return fmt.Errorf("delete unverified pre-created user: %w", err)
		}
	}
	return nil
}

// GetUserByID fetches a user by UUID.
func (r *PostgresRepository) GetUserByID(ctx context.Context, id uuid.UUID) (User, error) {
	row, err := r.queries.GetUserByID(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return User{}, ErrUserNotFound
		}
		return User{}, fmt.Errorf("select user %s: %w", id, err)
	}
	return toDomainUser(row), nil
}

// ResolveOrCreateOIDCUser atomically resolves an existing (issuer, subject) identity
// or creates/links the user by email according to the issuer trust policy.
func (r *PostgresRepository) ResolveOrCreateOIDCUser(ctx context.Context, candidate User, ident UserIdentity, allowAutoLinkByEmail bool) (User, error) {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return User{}, fmt.Errorf("begin oidc user tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	qtx := r.queries.WithTx(tx)
	if err := qtx.AcquireAdvisoryXactLock(ctx, "email:"+candidate.Email); err != nil {
		return User{}, fmt.Errorf("lock oidc email: %w", err)
	}

	// 1. Prefer existing immutable (issuer, sub) link per OIDC Core §5.7.
	existingUser, err := qtx.GetUserByIssuerSubject(ctx, identitysql.GetUserByIssuerSubjectParams{
		Issuer:          ident.Issuer,
		ProviderSubject: ident.ProviderSubject,
	})
	if err == nil {
		if _, linkErr := qtx.LinkUserIdentity(ctx, identitysql.LinkUserIdentityParams{
			ID:              ident.ID,
			UserID:          existingUser.ID,
			Provider:        ident.Provider,
			Issuer:          ident.Issuer,
			ProviderSubject: ident.ProviderSubject,
			Email:           ident.Email,
			CreatedAt:       ident.CreatedAt,
		}); linkErr != nil {
			return User{}, fmt.Errorf("refresh oidc identity link: %w", linkErr)
		}
		if err := tx.Commit(ctx); err != nil {
			return User{}, fmt.Errorf("commit oidc existing user tx: %w", err)
		}
		return toDomainUser(existingUser), nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return User{}, fmt.Errorf("lookup oidc identity: %w", err)
	}

	// 2. Enforce issuer email-linking trust policy atomically.
	//    When allowAutoLinkByEmail is false, insert ONLY if the email does not exist
	//    (ON CONFLICT DO NOTHING) and leave email_verified_at NULL so a later verified
	//    Passwordless login by the real owner can safely reclaim the email.
	var userRow identitysql.User
	if allowAutoLinkByEmail {
		// Reclaim any pre-created unverified account from an untrusted IdP before upserting.
		if err := deleteUnverifiedEmailOwnerTx(ctx, qtx, candidate.Email); err != nil {
			return User{}, err
		}
		userRow, err = qtx.UpsertUserByEmail(ctx, identitysql.UpsertUserByEmailParams{
			ID:              candidate.ID,
			Email:           candidate.Email,
			DisplayName:     candidate.DisplayName,
			Role:            candidate.Role,
			EmailVerifiedAt: toPGTime(candidate.EmailVerifiedAt),
			CreatedAt:       candidate.CreatedAt,
			UpdatedAt:       candidate.UpdatedAt,
		})
		if err != nil {
			return User{}, fmt.Errorf("upsert oidc user: %w", err)
		}
	} else {
		userRow, err = qtx.InsertUserIfEmailNotExists(ctx, identitysql.InsertUserIfEmailNotExistsParams{
			ID:              candidate.ID,
			Email:           candidate.Email,
			DisplayName:     candidate.DisplayName,
			Role:            candidate.Role,
			EmailVerifiedAt: pgtype.Timestamptz{}, // Untrusted IdP does not assert authoritative email ownership.
			CreatedAt:       candidate.CreatedAt,
			UpdatedAt:       candidate.UpdatedAt,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return User{}, ErrEmailLinkRequiresVerification
			}
			return User{}, fmt.Errorf("insert oidc user: %w", err)
		}
	}

	linked, err := qtx.LinkUserIdentity(ctx, identitysql.LinkUserIdentityParams{
		ID:              ident.ID,
		UserID:          userRow.ID,
		Provider:        ident.Provider,
		Issuer:          ident.Issuer,
		ProviderSubject: ident.ProviderSubject,
		Email:           ident.Email,
		CreatedAt:       ident.CreatedAt,
	})
	if err != nil {
		return User{}, fmt.Errorf("link oidc identity: %w", err)
	}
	if linked.UserID != userRow.ID {
		return User{}, fmt.Errorf("oidc identity %s already linked to a different user", ident.Issuer)
	}

	if err := tx.Commit(ctx); err != nil {
		return User{}, fmt.Errorf("commit oidc link tx: %w", err)
	}
	return toDomainUser(userRow), nil
}

// ListUserIdentities lists all OIDC identities linked to userID.
func (r *PostgresRepository) ListUserIdentities(ctx context.Context, userID uuid.UUID) ([]UserIdentity, error) {
	rows, err := r.queries.ListUserIdentitiesByUserID(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list identities for user %s: %w", userID, err)
	}
	out := make([]UserIdentity, 0, len(rows))
	for _, row := range rows {
		out = append(out, toDomainIdentity(row))
	}
	return out, nil
}

// CreateAuthChallenge serializes per email, enforces resend cooldown without
// invalidating an active recent code, invalidates older challenges, and inserts ch.
func (r *PostgresRepository) CreateAuthChallenge(ctx context.Context, ch AuthChallenge, resendCooldown time.Duration) error {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin auth challenge tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	qtx := r.queries.WithTx(tx)
	if err := qtx.AcquireAdvisoryXactLock(ctx, "pw-email:"+ch.Email); err != nil {
		return fmt.Errorf("lock passwordless email: %w", err)
	}

	if resendCooldown > 0 {
		existing, err := qtx.GetLatestActiveChallengeByEmailForUpdate(ctx, ch.Email)
		if err == nil {
			if existing.ExpiresAt.After(ch.CreatedAt) && ch.CreatedAt.Sub(existing.CreatedAt) < resendCooldown {
				return ErrResendCooldown
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("check active challenge cooldown: %w", err)
		}
	}

	if err := qtx.InvalidateActiveChallengesByEmail(ctx, identitysql.InvalidateActiveChallengesByEmailParams{
		Email:      ch.Email,
		ConsumedAt: pgtype.Timestamptz{Time: ch.CreatedAt, Valid: true},
	}); err != nil {
		return fmt.Errorf("invalidate prior auth challenges: %w", err)
	}
	if err := qtx.CreateAuthChallenge(ctx, identitysql.CreateAuthChallengeParams{
		ID:             ch.ID,
		Email:          ch.Email,
		OtpHash:        ch.OTPHash,
		MagicTokenHash: ch.MagicTokenHash,
		MaxAttempts:    ch.MaxAttempts,
		ExpiresAt:      ch.ExpiresAt,
		CreatedAt:      ch.CreatedAt,
	}); err != nil {
		return fmt.Errorf("insert auth challenge: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit auth challenge tx: %w", err)
	}
	return nil
}

// DeleteAuthChallenge deletes a challenge by ID (best-effort rollback on mail dispatch failure).
func (r *PostgresRepository) DeleteAuthChallenge(ctx context.Context, id uuid.UUID) error {
	if err := r.queries.DeleteAuthChallengeByID(ctx, id); err != nil {
		return fmt.Errorf("delete auth challenge: %w", err)
	}
	return nil
}

// VerifyAndConsumeOTP locks the active challenge row FOR UPDATE, verifies expiry,
// attempt cap, and digest, and either increments attempts or marks consumed in ONE tx.
func (r *PostgresRepository) VerifyAndConsumeOTP(ctx context.Context, email string, checkDigest func(ch AuthChallenge) bool, now time.Time) (AuthChallenge, error) {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return AuthChallenge{}, fmt.Errorf("begin otp verify tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	qtx := r.queries.WithTx(tx)
	row, err := qtx.GetLatestActiveChallengeByEmailForUpdate(ctx, email)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return AuthChallenge{}, ErrInvalidOTPCode
		}
		return AuthChallenge{}, fmt.Errorf("lock latest auth challenge: %w", err)
	}

	ch := toDomainChallenge(row)
	if !ch.ExpiresAt.After(now) {
		return AuthChallenge{}, ErrInvalidOTPCode
	}
	if ch.Attempts >= ch.MaxAttempts {
		return AuthChallenge{}, ErrTooManyAttempts
	}

	if !checkDigest(ch) {
		res, incErr := qtx.IncrementChallengeAttempts(ctx, ch.ID)
		if incErr != nil {
			return AuthChallenge{}, fmt.Errorf("increment challenge attempts: %w", incErr)
		}
		if err := tx.Commit(ctx); err != nil {
			return AuthChallenge{}, fmt.Errorf("commit otp attempt increment: %w", err)
		}
		if res.Attempts >= res.MaxAttempts {
			return AuthChallenge{}, ErrTooManyAttempts
		}
		return AuthChallenge{}, ErrInvalidOTPCode
	}

	affected, err := qtx.ConsumeAuthChallenge(ctx, identitysql.ConsumeAuthChallengeParams{
		ID:         ch.ID,
		ConsumedAt: pgtype.Timestamptz{Time: now, Valid: true},
	})
	if err != nil {
		return AuthChallenge{}, fmt.Errorf("consume auth challenge: %w", err)
	}
	if affected != 1 {
		return AuthChallenge{}, ErrInvalidOTPCode
	}
	if err := tx.Commit(ctx); err != nil {
		return AuthChallenge{}, fmt.Errorf("commit otp consumption: %w", err)
	}
	t := now
	ch.ConsumedAt = &t
	return ch, nil
}

// ConsumeAuthChallengeByMagicHash atomically consumes a challenge matching magicHash.
func (r *PostgresRepository) ConsumeAuthChallengeByMagicHash(ctx context.Context, magicHash string, now time.Time) (AuthChallenge, error) {
	row, err := r.queries.ConsumeAuthChallengeByMagicHash(ctx, identitysql.ConsumeAuthChallengeByMagicHashParams{
		MagicTokenHash: magicHash,
		ConsumedAt:     pgtype.Timestamptz{Time: now, Valid: true},
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return AuthChallenge{}, ErrInvalidMagicToken
		}
		return AuthChallenge{}, fmt.Errorf("consume magic link challenge: %w", err)
	}
	return toDomainChallenge(row), nil
}

// SaveOIDCState persists a server-side CSRF state, browser binding hash, nonce, and PKCE verifier.
func (r *PostgresRepository) SaveOIDCState(ctx context.Context, state OIDCState) error {
	if err := r.queries.InsertOIDCState(ctx, identitysql.InsertOIDCStateParams{
		StateHash:          state.StateHash,
		Provider:           state.Provider,
		BrowserBindingHash: state.BrowserBindingHash,
		Nonce:              state.Nonce,
		PkceVerifier:       state.PKCEVerifier,
		RedirectTo:         state.RedirectTo,
		ExpiresAt:          state.ExpiresAt,
		CreatedAt:          state.CreatedAt,
	}); err != nil {
		return fmt.Errorf("insert oidc state: %w", err)
	}
	return nil
}

// ConsumeOIDCState atomically deletes the matching state row and rejects expired states.
func (r *PostgresRepository) ConsumeOIDCState(ctx context.Context, stateHash, provider string, now time.Time) (OIDCState, error) {
	row, err := r.queries.ConsumeOIDCState(ctx, identitysql.ConsumeOIDCStateParams{
		StateHash: stateHash,
		Provider:  provider,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return OIDCState{}, ErrInvalidOIDCState
		}
		return OIDCState{}, fmt.Errorf("consume oidc state: %w", err)
	}
	if !row.ExpiresAt.After(now) {
		return OIDCState{}, ErrInvalidOIDCState
	}
	return OIDCState{
		StateHash:          row.StateHash,
		Provider:           row.Provider,
		BrowserBindingHash: row.BrowserBindingHash,
		Nonce:              row.Nonce,
		PKCEVerifier:       row.PkceVerifier,
		RedirectTo:         row.RedirectTo,
		ExpiresAt:          row.ExpiresAt,
		CreatedAt:          row.CreatedAt,
	}, nil
}

// SaveOIDCExchangeCode stores a 60s single-use SPA handoff code bound to browserBindingHash.
func (r *PostgresRepository) SaveOIDCExchangeCode(ctx context.Context, code OIDCExchangeCode) error {
	if err := r.queries.InsertOIDCExchangeCode(ctx, identitysql.InsertOIDCExchangeCodeParams{
		CodeHash:           code.CodeHash,
		UserID:             code.UserID,
		BrowserBindingHash: code.BrowserBindingHash,
		ExpiresAt:          code.ExpiresAt,
		CreatedAt:          code.CreatedAt,
	}); err != nil {
		return fmt.Errorf("insert oidc exchange code: %w", err)
	}
	return nil
}

// ConsumeOIDCExchangeCode atomically consumes a single-use handoff code bound to browserBindingHash.
func (r *PostgresRepository) ConsumeOIDCExchangeCode(ctx context.Context, codeHash, browserBindingHash string, now time.Time) (User, error) {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return User{}, fmt.Errorf("begin exchange code tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	qtx := r.queries.WithTx(tx)
	row, err := qtx.ConsumeOIDCExchangeCode(ctx, codeHash)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return User{}, ErrInvalidExchangeCode
		}
		return User{}, fmt.Errorf("consume oidc exchange code: %w", err)
	}
	if !row.ExpiresAt.After(now) || subtle.ConstantTimeCompare([]byte(row.BrowserBindingHash), []byte(browserBindingHash)) != 1 {
		// Commit deletion of the expired/invalidated code before returning invalid.
		_ = tx.Commit(ctx)
		return User{}, ErrInvalidExchangeCode
	}
	userRow, err := qtx.GetUserByID(ctx, row.UserID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return User{}, ErrInvalidExchangeCode
		}
		return User{}, fmt.Errorf("load exchange code user: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return User{}, fmt.Errorf("commit exchange code tx: %w", err)
	}
	return toDomainUser(userRow), nil
}

// CreateRefreshToken inserts a new hashed refresh token.
func (r *PostgresRepository) CreateRefreshToken(ctx context.Context, tok RefreshToken) error {
	if err := r.queries.InsertRefreshToken(ctx, identitysql.InsertRefreshTokenParams{
		ID:        tok.ID,
		FamilyID:  tok.FamilyID,
		UserID:    tok.UserID,
		TokenHash: tok.TokenHash,
		ExpiresAt: tok.ExpiresAt,
		CreatedAt: tok.CreatedAt,
	}); err != nil {
		return fmt.Errorf("insert refresh token: %w", err)
	}
	return nil
}

// RotateRefreshToken serializes all mutations for a token family via a transaction-scoped
// PostgreSQL advisory lock on family_id so concurrent rotations and revocations never race
// under READ COMMITTED.
func (r *PostgresRepository) RotateRefreshToken(ctx context.Context, oldTokenHash string, nextTok RefreshToken, now time.Time) (User, RefreshToken, error) {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return User{}, RefreshToken{}, fmt.Errorf("begin refresh tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	qtx := r.queries.WithTx(tx)
	familyID, err := qtx.GetRefreshTokenFamilyByHash(ctx, oldTokenHash)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return User{}, RefreshToken{}, ErrInvalidRefreshToken
		}
		return User{}, RefreshToken{}, fmt.Errorf("lookup refresh token family: %w", err)
	}

	// Acquire family-level lock BEFORE reading mutable state so concurrent T2->T3 rotations
	// and T1 reuse/logout revocations are strictly serialized.
	if err := qtx.AcquireAdvisoryXactLock(ctx, "rt-family:"+familyID.String()); err != nil {
		return User{}, RefreshToken{}, fmt.Errorf("lock refresh family: %w", err)
	}

	existing, err := qtx.GetRefreshTokenByHashForUpdate(ctx, oldTokenHash)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return User{}, RefreshToken{}, ErrInvalidRefreshToken
		}
		return User{}, RefreshToken{}, fmt.Errorf("lock refresh token: %w", err)
	}

	// RFC 9700 reuse detection: presenting an already-ROTATED token revokes the entire family.
	if existing.ReplacedByID.Valid {
		if err := qtx.RevokeRefreshTokenFamily(ctx, identitysql.RevokeRefreshTokenFamilyParams{
			FamilyID:  existing.FamilyID,
			RevokedAt: pgtype.Timestamptz{Time: now, Valid: true},
		}); err != nil {
			return User{}, RefreshToken{}, fmt.Errorf("revoke compromised refresh family: %w", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return User{}, RefreshToken{}, fmt.Errorf("commit refresh family revocation: %w", err)
		}
		return User{}, RefreshToken{}, ErrRefreshTokenReused
	}

	// Normally logged-out or expired token -> invalid without raising a reuse compromise alert.
	if existing.RevokedAt.Valid || !existing.ExpiresAt.After(now) {
		return User{}, RefreshToken{}, ErrInvalidRefreshToken
	}

	userRow, err := qtx.GetUserByID(ctx, existing.UserID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return User{}, RefreshToken{}, ErrInvalidRefreshToken
		}
		return User{}, RefreshToken{}, fmt.Errorf("load user for refresh: %w", err)
	}

	nextTok.FamilyID = existing.FamilyID
	nextTok.UserID = existing.UserID
	if err := qtx.InsertRefreshToken(ctx, identitysql.InsertRefreshTokenParams{
		ID:        nextTok.ID,
		FamilyID:  nextTok.FamilyID,
		UserID:    nextTok.UserID,
		TokenHash: nextTok.TokenHash,
		ExpiresAt: nextTok.ExpiresAt,
		CreatedAt: nextTok.CreatedAt,
	}); err != nil {
		return User{}, RefreshToken{}, fmt.Errorf("insert rotated refresh token: %w", err)
	}

	if err := qtx.MarkRefreshTokenRotated(ctx, identitysql.MarkRefreshTokenRotatedParams{
		ID:           existing.ID,
		RevokedAt:    pgtype.Timestamptz{Time: now, Valid: true},
		ReplacedByID: pgtype.UUID{Bytes: nextTok.ID, Valid: true},
	}); err != nil {
		return User{}, RefreshToken{}, fmt.Errorf("mark refresh token rotated: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return User{}, RefreshToken{}, fmt.Errorf("commit refresh rotation: %w", err)
	}

	return toDomainUser(userRow), nextTok, nil
}

// RevokeRefreshTokenFamilyByHash serializes on family_id and revokes every token in the session family.
func (r *PostgresRepository) RevokeRefreshTokenFamilyByHash(ctx context.Context, tokenHash string, now time.Time) error {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin logout tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	qtx := r.queries.WithTx(tx)
	familyID, err := qtx.GetRefreshTokenFamilyByHash(ctx, tokenHash)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return fmt.Errorf("lookup refresh token for logout: %w", err)
	}

	if err := qtx.AcquireAdvisoryXactLock(ctx, "rt-family:"+familyID.String()); err != nil {
		return fmt.Errorf("lock refresh family for logout: %w", err)
	}

	if err := qtx.RevokeRefreshTokenFamily(ctx, identitysql.RevokeRefreshTokenFamilyParams{
		FamilyID:  familyID,
		RevokedAt: pgtype.Timestamptz{Time: now, Valid: true},
	}); err != nil {
		return fmt.Errorf("revoke refresh token family: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit logout revocation: %w", err)
	}
	return nil
}

func toPGTime(t *time.Time) pgtype.Timestamptz {
	if t == nil {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: *t, Valid: true}
}

func fromPGTime(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time
	return &v
}

func toDomainUser(row identitysql.User) User {
	return User{
		ID:              row.ID,
		Email:           row.Email,
		DisplayName:     row.DisplayName,
		Role:            row.Role,
		EmailVerifiedAt: fromPGTime(row.EmailVerifiedAt),
		CreatedAt:       row.CreatedAt,
		UpdatedAt:       row.UpdatedAt,
	}
}

func toDomainIdentity(row identitysql.UserIdentity) UserIdentity {
	return UserIdentity{
		ID:              row.ID,
		UserID:          row.UserID,
		Provider:        row.Provider,
		Issuer:          row.Issuer,
		ProviderSubject: row.ProviderSubject,
		Email:           row.Email,
		CreatedAt:       row.CreatedAt,
	}
}

func toDomainChallenge(row identitysql.AuthChallenge) AuthChallenge {
	return AuthChallenge{
		ID:             row.ID,
		Email:          row.Email,
		OTPHash:        row.OtpHash,
		MagicTokenHash: row.MagicTokenHash,
		Attempts:       row.Attempts,
		MaxAttempts:    row.MaxAttempts,
		ExpiresAt:      row.ExpiresAt,
		ConsumedAt:     fromPGTime(row.ConsumedAt),
		CreatedAt:      row.CreatedAt,
	}
}
