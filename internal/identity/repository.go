package identity

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Repository is the consumer-owned persistence seam for the identity domain.
// Service depends only on this interface; PostgresRepository and MemoryRepository
// implement it identically so all auth flows are testable without Postgres.
type Repository interface {
	UpsertUserByEmail(ctx context.Context, user User) (User, error)
	GetUserByID(ctx context.Context, id uuid.UUID) (User, error)
	GetUserByOIDCIdentity(ctx context.Context, provider, subject string) (User, error)
	LinkUserIdentity(ctx context.Context, ident UserIdentity) (UserIdentity, error)
	ListUserIdentities(ctx context.Context, userID uuid.UUID) ([]UserIdentity, error)

	CreateAuthChallenge(ctx context.Context, ch AuthChallenge) error
	GetLatestActiveChallengeByEmail(ctx context.Context, email string) (AuthChallenge, error)
	IncrementChallengeAttempts(ctx context.Context, id uuid.UUID) (attempts int32, maxAttempts int32, err error)
	ConsumeAuthChallenge(ctx context.Context, id uuid.UUID, now time.Time) (bool, error)
	ConsumeAuthChallengeByMagicHash(ctx context.Context, magicHash string, now time.Time) (AuthChallenge, error)

	SaveOIDCState(ctx context.Context, state OIDCState) error
	ConsumeOIDCState(ctx context.Context, stateHash, provider string, now time.Time) (OIDCState, error)

	CreateRefreshToken(ctx context.Context, tok RefreshToken) error
	// RotateRefreshToken atomically verifies oldTokenHash, revokes the entire
	// token family if reuse is detected (returning ErrRefreshTokenReused), or
	// marks the old token rotated and inserts nextTok inside one transaction.
	RotateRefreshToken(ctx context.Context, oldTokenHash string, nextTok RefreshToken, now time.Time) (User, RefreshToken, error)
	RevokeRefreshTokenFamilyByHash(ctx context.Context, tokenHash string, now time.Time) error
}

// MemoryRepository is a thread-safe in-memory Repository implementation for fast unit tests.
type MemoryRepository struct {
	mu          sync.Mutex
	users       map[uuid.UUID]User
	usersByMail map[string]uuid.UUID
	identities  map[string]UserIdentity // key: provider + "\n" + subject
	challenges  map[uuid.UUID]AuthChallenge
	oidcStates  map[string]OIDCState // key: stateHash
	refreshToks map[string]RefreshToken
}

// NewMemoryRepository constructs an empty thread-safe MemoryRepository.
func NewMemoryRepository() *MemoryRepository {
	return &MemoryRepository{
		users:       make(map[uuid.UUID]User),
		usersByMail: make(map[string]uuid.UUID),
		identities:  make(map[string]UserIdentity),
		challenges:  make(map[uuid.UUID]AuthChallenge),
		oidcStates:  make(map[string]OIDCState),
		refreshToks: make(map[string]RefreshToken),
	}
}

// UpsertUserByEmail creates or updates a user keyed by normalized email.
func (r *MemoryRepository) UpsertUserByEmail(_ context.Context, u User) (User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if existingID, ok := r.usersByMail[u.Email]; ok {
		existing := r.users[existingID]
		if u.DisplayName != "" {
			existing.DisplayName = u.DisplayName
		}
		if existing.EmailVerifiedAt == nil && u.EmailVerifiedAt != nil {
			t := *u.EmailVerifiedAt
			existing.EmailVerifiedAt = &t
		}
		existing.UpdatedAt = u.UpdatedAt
		r.users[existingID] = existing
		return existing, nil
	}

	r.users[u.ID] = u
	r.usersByMail[u.Email] = u.ID
	return u, nil
}

// GetUserByID fetches a user by UUID.
func (r *MemoryRepository) GetUserByID(_ context.Context, id uuid.UUID) (User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	u, ok := r.users[id]
	if !ok {
		return User{}, ErrUserNotFound
	}
	return u, nil
}

// GetUserByOIDCIdentity resolves the owning User for a linked (provider, subject) pair.
func (r *MemoryRepository) GetUserByOIDCIdentity(_ context.Context, provider, subject string) (User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	ident, ok := r.identities[provider+"\n"+subject]
	if !ok {
		return User{}, ErrUserNotFound
	}
	u, ok := r.users[ident.UserID]
	if !ok {
		return User{}, ErrUserNotFound
	}
	return u, nil
}

// LinkUserIdentity associates an external OIDC identity with a User.
func (r *MemoryRepository) LinkUserIdentity(_ context.Context, ident UserIdentity) (UserIdentity, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	k := ident.Provider + "\n" + ident.ProviderSubject
	if existing, ok := r.identities[k]; ok {
		existing.Email = ident.Email
		r.identities[k] = existing
		return existing, nil
	}
	r.identities[k] = ident
	return ident, nil
}

// ListUserIdentities lists all OIDC identities linked to userID.
func (r *MemoryRepository) ListUserIdentities(_ context.Context, userID uuid.UUID) ([]UserIdentity, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	out := make([]UserIdentity, 0)
	for _, ident := range r.identities {
		if ident.UserID == userID {
			out = append(out, ident)
		}
	}
	return out, nil
}

// CreateAuthChallenge invalidates any prior unconsumed challenges for ch.Email and stores ch.
func (r *MemoryRepository) CreateAuthChallenge(_ context.Context, ch AuthChallenge) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	for id, existing := range r.challenges {
		if existing.Email == ch.Email && existing.ConsumedAt == nil {
			t := ch.CreatedAt
			existing.ConsumedAt = &t
			r.challenges[id] = existing
		}
	}
	r.challenges[ch.ID] = ch
	return nil
}

// GetLatestActiveChallengeByEmail returns the most recent unconsumed challenge for email.
func (r *MemoryRepository) GetLatestActiveChallengeByEmail(_ context.Context, email string) (AuthChallenge, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	var latest *AuthChallenge
	for _, ch := range r.challenges {
		if ch.Email != email || ch.ConsumedAt != nil {
			continue
		}
		if latest == nil || ch.CreatedAt.After(latest.CreatedAt) {
			cp := ch
			latest = &cp
		}
	}
	if latest == nil {
		return AuthChallenge{}, ErrInvalidOTPCode
	}
	return *latest, nil
}

// IncrementChallengeAttempts increments failed OTP attempts on an active challenge.
func (r *MemoryRepository) IncrementChallengeAttempts(_ context.Context, id uuid.UUID) (int32, int32, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	ch, ok := r.challenges[id]
	if !ok || ch.ConsumedAt != nil {
		return 0, 0, ErrInvalidOTPCode
	}
	ch.Attempts++
	r.challenges[id] = ch
	return ch.Attempts, ch.MaxAttempts, nil
}

// ConsumeAuthChallenge atomically marks an unexpired, unexhausted challenge consumed.
func (r *MemoryRepository) ConsumeAuthChallenge(_ context.Context, id uuid.UUID, now time.Time) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	ch, ok := r.challenges[id]
	if !ok || ch.ConsumedAt != nil || !ch.ExpiresAt.After(now) || ch.Attempts >= ch.MaxAttempts {
		return false, nil
	}
	t := now
	ch.ConsumedAt = &t
	r.challenges[id] = ch
	return true, nil
}

// ConsumeAuthChallengeByMagicHash atomically consumes a challenge matching magicHash.
func (r *MemoryRepository) ConsumeAuthChallengeByMagicHash(_ context.Context, magicHash string, now time.Time) (AuthChallenge, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	for id, ch := range r.challenges {
		if ch.MagicTokenHash != magicHash {
			continue
		}
		if ch.ConsumedAt != nil || !ch.ExpiresAt.After(now) {
			return AuthChallenge{}, ErrInvalidMagicToken
		}
		t := now
		ch.ConsumedAt = &t
		r.challenges[id] = ch
		return ch, nil
	}
	return AuthChallenge{}, ErrInvalidMagicToken
}

// SaveOIDCState persists a server-side CSRF state, nonce, and PKCE verifier.
func (r *MemoryRepository) SaveOIDCState(_ context.Context, state OIDCState) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.oidcStates[state.StateHash] = state
	return nil
}

// ConsumeOIDCState atomically retrieves and deletes a matching unexpired OIDC state.
func (r *MemoryRepository) ConsumeOIDCState(_ context.Context, stateHash, provider string, now time.Time) (OIDCState, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	st, ok := r.oidcStates[stateHash]
	if !ok || st.Provider != provider {
		return OIDCState{}, ErrInvalidOIDCState
	}
	delete(r.oidcStates, stateHash)
	if !st.ExpiresAt.After(now) {
		return OIDCState{}, ErrInvalidOIDCState
	}
	return st, nil
}

// CreateRefreshToken inserts a new hashed refresh token.
func (r *MemoryRepository) CreateRefreshToken(_ context.Context, tok RefreshToken) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.refreshToks[tok.TokenHash] = tok
	return nil
}

// RotateRefreshToken atomically rotates a valid token or revokes its entire family on reuse.
func (r *MemoryRepository) RotateRefreshToken(_ context.Context, oldTokenHash string, nextTok RefreshToken, now time.Time) (User, RefreshToken, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	existing, ok := r.refreshToks[oldTokenHash]
	if !ok {
		return User{}, RefreshToken{}, ErrInvalidRefreshToken
	}

	// RFC 9700 reuse detection: presenting an already-rotated or revoked refresh token
	// indicates theft or replay -> immediately revoke the entire token family.
	if existing.RevokedAt != nil || existing.ReplacedByID != nil {
		for h, tok := range r.refreshToks {
			if tok.FamilyID == existing.FamilyID && tok.RevokedAt == nil {
				t := now
				tok.RevokedAt = &t
				r.refreshToks[h] = tok
			}
		}
		return User{}, RefreshToken{}, ErrRefreshTokenReused
	}

	if !existing.ExpiresAt.After(now) {
		return User{}, RefreshToken{}, ErrInvalidRefreshToken
	}

	u, ok := r.users[existing.UserID]
	if !ok {
		return User{}, RefreshToken{}, ErrInvalidRefreshToken
	}

	nextTok.FamilyID = existing.FamilyID
	nextTok.UserID = existing.UserID
	r.refreshToks[nextTok.TokenHash] = nextTok

	revokedAt := now
	replacedBy := nextTok.ID
	existing.RevokedAt = &revokedAt
	existing.ReplacedByID = &replacedBy
	r.refreshToks[oldTokenHash] = existing

	return u, nextTok, nil
}

// RevokeRefreshTokenFamilyByHash revokes every token in the session family owning tokenHash.
func (r *MemoryRepository) RevokeRefreshTokenFamilyByHash(_ context.Context, tokenHash string, now time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	existing, ok := r.refreshToks[tokenHash]
	if !ok {
		return nil
	}
	for h, tok := range r.refreshToks {
		if tok.FamilyID == existing.FamilyID && tok.RevokedAt == nil {
			t := now
			tok.RevokedAt = &t
			r.refreshToks[h] = tok
		}
	}
	return nil
}
