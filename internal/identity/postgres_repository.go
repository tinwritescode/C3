package identity

import (
	"context"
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
// and pgx/v5 transactions for atomic refresh-token rotation and family revocation.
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

// UpsertUserByEmail creates or updates a user keyed by normalized email.
func (r *PostgresRepository) UpsertUserByEmail(ctx context.Context, u User) (User, error) {
	row, err := r.queries.UpsertUserByEmail(ctx, identitysql.UpsertUserByEmailParams{
		ID:              u.ID,
		Email:           u.Email,
		DisplayName:     u.DisplayName,
		Role:            u.Role,
		EmailVerifiedAt: toPGTime(u.EmailVerifiedAt),
		CreatedAt:       u.CreatedAt,
		UpdatedAt:       u.UpdatedAt,
	})
	if err != nil {
		return User{}, fmt.Errorf("upsert user %s: %w", u.Email, err)
	}
	return toDomainUser(row), nil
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

// GetUserByOIDCIdentity resolves the owning User for a linked (provider, subject) pair.
func (r *PostgresRepository) GetUserByOIDCIdentity(ctx context.Context, provider, subject string) (User, error) {
	ident, err := r.queries.GetUserIdentityByProviderSubject(ctx, identitysql.GetUserIdentityByProviderSubjectParams{
		Provider:        provider,
		ProviderSubject: subject,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return User{}, ErrUserNotFound
		}
		return User{}, fmt.Errorf("select identity %s/%s: %w", provider, subject, err)
	}
	return r.GetUserByID(ctx, ident.UserID)
}

// LinkUserIdentity associates an external OIDC identity with a User.
func (r *PostgresRepository) LinkUserIdentity(ctx context.Context, ident UserIdentity) (UserIdentity, error) {
	row, err := r.queries.LinkUserIdentity(ctx, identitysql.LinkUserIdentityParams{
		ID:              ident.ID,
		UserID:          ident.UserID,
		Provider:        ident.Provider,
		ProviderSubject: ident.ProviderSubject,
		Email:           ident.Email,
		CreatedAt:       ident.CreatedAt,
	})
	if err != nil {
		return UserIdentity{}, fmt.Errorf("link identity %s: %w", ident.Provider, err)
	}
	return toDomainIdentity(row), nil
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

// CreateAuthChallenge invalidates prior unconsumed challenges for ch.Email and stores ch in one transaction.
func (r *PostgresRepository) CreateAuthChallenge(ctx context.Context, ch AuthChallenge) error {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin auth challenge tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	qtx := r.queries.WithTx(tx)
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

// GetLatestActiveChallengeByEmail returns the most recent unconsumed challenge for email.
func (r *PostgresRepository) GetLatestActiveChallengeByEmail(ctx context.Context, email string) (AuthChallenge, error) {
	row, err := r.queries.GetLatestActiveChallengeByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return AuthChallenge{}, ErrInvalidOTPCode
		}
		return AuthChallenge{}, fmt.Errorf("select latest auth challenge: %w", err)
	}
	return toDomainChallenge(row), nil
}

// IncrementChallengeAttempts increments failed OTP attempts on an active challenge.
func (r *PostgresRepository) IncrementChallengeAttempts(ctx context.Context, id uuid.UUID) (int32, int32, error) {
	res, err := r.queries.IncrementChallengeAttempts(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, 0, ErrInvalidOTPCode
		}
		return 0, 0, fmt.Errorf("increment challenge attempts: %w", err)
	}
	return res.Attempts, res.MaxAttempts, nil
}

// ConsumeAuthChallenge atomically marks an unexpired, unexhausted challenge consumed.
func (r *PostgresRepository) ConsumeAuthChallenge(ctx context.Context, id uuid.UUID, now time.Time) (bool, error) {
	affected, err := r.queries.ConsumeAuthChallenge(ctx, identitysql.ConsumeAuthChallengeParams{
		ID:         id,
		ConsumedAt: pgtype.Timestamptz{Time: now, Valid: true},
	})
	if err != nil {
		return false, fmt.Errorf("consume auth challenge: %w", err)
	}
	return affected == 1, nil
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

// SaveOIDCState persists a server-side CSRF state, nonce, and PKCE verifier.
func (r *PostgresRepository) SaveOIDCState(ctx context.Context, state OIDCState) error {
	if err := r.queries.InsertOIDCState(ctx, identitysql.InsertOIDCStateParams{
		StateHash:    state.StateHash,
		Provider:     state.Provider,
		Nonce:        state.Nonce,
		PkceVerifier: state.PKCEVerifier,
		RedirectTo:   state.RedirectTo,
		ExpiresAt:    state.ExpiresAt,
		CreatedAt:    state.CreatedAt,
	}); err != nil {
		return fmt.Errorf("insert oidc state: %w", err)
	}
	return nil
}

// ConsumeOIDCState atomically retrieves and deletes a matching unexpired OIDC state.
func (r *PostgresRepository) ConsumeOIDCState(ctx context.Context, stateHash, provider string, now time.Time) (OIDCState, error) {
	row, err := r.queries.ConsumeOIDCState(ctx, identitysql.ConsumeOIDCStateParams{
		StateHash: stateHash,
		Provider:  provider,
		ExpiresAt: now,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return OIDCState{}, ErrInvalidOIDCState
		}
		return OIDCState{}, fmt.Errorf("consume oidc state: %w", err)
	}
	return OIDCState{
		StateHash:    row.StateHash,
		Provider:     row.Provider,
		Nonce:        row.Nonce,
		PKCEVerifier: row.PkceVerifier,
		RedirectTo:   row.RedirectTo,
		ExpiresAt:    row.ExpiresAt,
		CreatedAt:    row.CreatedAt,
	}, nil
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

// RotateRefreshToken atomically rotates a valid token or revokes its entire family on reuse.
func (r *PostgresRepository) RotateRefreshToken(ctx context.Context, oldTokenHash string, nextTok RefreshToken, now time.Time) (User, RefreshToken, error) {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return User{}, RefreshToken{}, fmt.Errorf("begin refresh tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	qtx := r.queries.WithTx(tx)
	existing, err := qtx.GetRefreshTokenByHashForUpdate(ctx, oldTokenHash)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return User{}, RefreshToken{}, ErrInvalidRefreshToken
		}
		return User{}, RefreshToken{}, fmt.Errorf("lock refresh token: %w", err)
	}

	// RFC 9700 reuse detection: presenting a previously rotated or revoked token
	// revokes the entire session family and commits the revocation before returning.
	if existing.RevokedAt.Valid || existing.ReplacedByID.Valid {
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

	if !existing.ExpiresAt.After(now) {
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

// RevokeRefreshTokenFamilyByHash revokes every token in the session family owning tokenHash.
func (r *PostgresRepository) RevokeRefreshTokenFamilyByHash(ctx context.Context, tokenHash string, now time.Time) error {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin logout tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	qtx := r.queries.WithTx(tx)
	existing, err := qtx.GetRefreshTokenByHashForUpdate(ctx, tokenHash)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return fmt.Errorf("lookup refresh token for logout: %w", err)
	}

	if err := qtx.RevokeRefreshTokenFamily(ctx, identitysql.RevokeRefreshTokenFamilyParams{
		FamilyID:  existing.FamilyID,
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
