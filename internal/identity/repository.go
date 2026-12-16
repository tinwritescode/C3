package identity

import (
	"context"
	"crypto/subtle"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Repository is the consumer-owned persistence seam for the identity domain.
// Service depends only on this interface; PostgresRepository and MemoryRepository
// implement it identically so all auth flows are testable without Postgres.
type Repository interface {
	// UpsertVerifiedEmailUser atomically creates or updates a user verified by direct
	// email ownership (Passwordless). If an unverified pre-created account exists
	// (e.g. from an untrusted OIDC IdP), it purges untrusted OIDC identities and
	// revokes existing refresh tokens before verifying the email (pre-account-hijacking defense).
	UpsertVerifiedEmailUser(ctx context.Context, user User, now time.Time) (User, error)
	GetUserByID(ctx context.Context, id uuid.UUID) (User, error)
	// ResolveOrCreateOIDCUser atomically resolves an existing (issuer, subject) link,
	// or creates/links the user by verified email when allowAutoLinkByEmail permits it.
	// If an account with the email already exists and allowAutoLinkByEmail is false,
	// returns ErrEmailLinkRequiresVerification.
	ResolveOrCreateOIDCUser(ctx context.Context, user User, ident UserIdentity, allowAutoLinkByEmail bool) (User, error)
	ListUserIdentities(ctx context.Context, userID uuid.UUID) ([]UserIdentity, error)

	// CreateAuthChallenge atomically checks the per-email resend cooldown (returning
	// ErrResendCooldown without invalidating the active challenge if too recent),
	// invalidates any prior active challenge for ch.Email, and inserts ch.
	CreateAuthChallenge(ctx context.Context, ch AuthChallenge, resendCooldown time.Duration) error
	DeleteAuthChallenge(ctx context.Context, id uuid.UUID) error
	// VerifyAndConsumeOTP atomically locks the active challenge for email, verifies
	// expiry/attempt cap/HMAC digest, and either increments attempts or marks consumed
	// inside a single transaction (zero TOCTOU race).
	VerifyAndConsumeOTP(ctx context.Context, email string, checkDigest func(ch AuthChallenge) bool, now time.Time) (AuthChallenge, error)
	ConsumeAuthChallengeByMagicHash(ctx context.Context, magicHash string, now time.Time) (AuthChallenge, error)

	SaveOIDCState(ctx context.Context, state OIDCState) error
	ConsumeOIDCState(ctx context.Context, stateHash, provider string, now time.Time) (OIDCState, error)

	SaveOIDCExchangeCode(ctx context.Context, code OIDCExchangeCode) error
	ConsumeOIDCExchangeCode(ctx context.Context, codeHash, browserBindingHash string, now time.Time) (User, error)

	CreateRefreshToken(ctx context.Context, tok RefreshToken) error
	// RotateRefreshToken serializes mutations by family_id, revokes the entire family
	// when a previously rotated token is replayed (ErrRefreshTokenReused), rejects
	// normally logged-out tokens (ErrInvalidRefreshToken), or rotates atomically.
	RotateRefreshToken(ctx context.Context, oldTokenHash string, nextTok RefreshToken, now time.Time) (User, RefreshToken, error)
	RevokeRefreshTokenFamilyByHash(ctx context.Context, tokenHash string, now time.Time) error
}

// MemoryRepository is a thread-safe in-memory Repository implementation for fast unit tests.
type MemoryRepository struct {
	mu            sync.Mutex
	users         map[uuid.UUID]User
	usersByMail   map[string]uuid.UUID
	identities    map[string]UserIdentity // key: issuer + "\n" + subject
	challenges    map[uuid.UUID]AuthChallenge
	oidcStates    map[string]OIDCState        // key: stateHash
	exchangeCodes map[string]OIDCExchangeCode // key: codeHash
	refreshToks   map[string]RefreshToken
}

// NewMemoryRepository constructs an empty thread-safe MemoryRepository.
func NewMemoryRepository() *MemoryRepository {
	return &MemoryRepository{
		users:         make(map[uuid.UUID]User),
		usersByMail:   make(map[string]uuid.UUID),
		identities:    make(map[string]UserIdentity),
		challenges:    make(map[uuid.UUID]AuthChallenge),
		oidcStates:    make(map[string]OIDCState),
		exchangeCodes: make(map[string]OIDCExchangeCode),
		refreshToks:   make(map[string]RefreshToken),
	}
}

// UpsertVerifiedEmailUser creates or updates a user verified by direct email ownership.
// If an unverified pre-created account exists (e.g. from an untrusted OIDC IdP), it
// deletes the unverified account (cascading all identities, refresh tokens, and pending
// exchange codes) so the verified owner receives a brand-new user_id.
func (r *MemoryRepository) UpsertVerifiedEmailUser(_ context.Context, u User, _ time.Time) (User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.deleteUnverifiedByEmailLocked(u.Email)
	return r.upsertUserLocked(u), nil
}

func (r *MemoryRepository) deleteUnverifiedByEmailLocked(email string) {
	existingID, ok := r.usersByMail[email]
	if !ok {
		return
	}
	existing := r.users[existingID]
	if existing.EmailVerifiedAt != nil {
		return
	}
	// Mirror PostgreSQL ON DELETE CASCADE: remove the unverified user and every
	// credential/identity belonging to it so old JWTs, refresh tokens, and exchange
	// codes can never access the verified owner's brand-new user_id.
	delete(r.users, existingID)
	delete(r.usersByMail, email)
	for k, ident := range r.identities {
		if ident.UserID == existingID {
			delete(r.identities, k)
		}
	}
	for h, tok := range r.refreshToks {
		if tok.UserID == existingID {
			delete(r.refreshToks, h)
		}
	}
	for h, code := range r.exchangeCodes {
		if code.UserID == existingID {
			delete(r.exchangeCodes, h)
		}
	}
}

func (r *MemoryRepository) upsertUserLocked(u User) User {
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
		return existing
	}
	r.users[u.ID] = u
	r.usersByMail[u.Email] = u.ID
	return u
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

// ResolveOrCreateOIDCUser resolves an existing (issuer, subject) link or creates/links the user safely.
func (r *MemoryRepository) ResolveOrCreateOIDCUser(_ context.Context, candidate User, ident UserIdentity, allowAutoLinkByEmail bool) (User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	k := ident.Issuer + "\n" + ident.ProviderSubject
	if existingIdent, ok := r.identities[k]; ok {
		existingIdent.Provider = ident.Provider
		existingIdent.Email = ident.Email
		r.identities[k] = existingIdent
		u, exists := r.users[existingIdent.UserID]
		if !exists {
			return User{}, ErrUserNotFound
		}
		return u, nil
	}

	if !allowAutoLinkByEmail {
		if _, emailExists := r.usersByMail[candidate.Email]; emailExists {
			return User{}, ErrEmailLinkRequiresVerification
		}
		candidate.EmailVerifiedAt = nil
	} else {
		// Trusted authoritative OIDC provider reclaims any pre-created unverified account cleanly.
		r.deleteUnverifiedByEmailLocked(candidate.Email)
	}

	user := r.upsertUserLocked(candidate)
	ident.UserID = user.ID
	r.identities[k] = ident
	return user, nil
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

// CreateAuthChallenge enforces resend cooldown, invalidates prior unconsumed challenges for ch.Email, and stores ch.
func (r *MemoryRepository) CreateAuthChallenge(_ context.Context, ch AuthChallenge, resendCooldown time.Duration) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if resendCooldown > 0 {
		for _, existing := range r.challenges {
			if existing.Email == ch.Email && existing.ConsumedAt == nil &&
				existing.ExpiresAt.After(ch.CreatedAt) &&
				ch.CreatedAt.Sub(existing.CreatedAt) < resendCooldown {
				return ErrResendCooldown
			}
		}
	}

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

// DeleteAuthChallenge deletes a challenge by ID (used to roll back on failed email delivery).
func (r *MemoryRepository) DeleteAuthChallenge(_ context.Context, id uuid.UUID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.challenges, id)
	return nil
}

// VerifyAndConsumeOTP atomically verifies and consumes the active OTP challenge for email.
func (r *MemoryRepository) VerifyAndConsumeOTP(_ context.Context, email string, checkDigest func(ch AuthChallenge) bool, now time.Time) (AuthChallenge, error) {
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
	if latest == nil || !latest.ExpiresAt.After(now) {
		return AuthChallenge{}, ErrInvalidOTPCode
	}
	if latest.Attempts >= latest.MaxAttempts {
		return AuthChallenge{}, ErrTooManyAttempts
	}

	if !checkDigest(*latest) {
		latest.Attempts++
		r.challenges[latest.ID] = *latest
		if latest.Attempts >= latest.MaxAttempts {
			return AuthChallenge{}, ErrTooManyAttempts
		}
		return AuthChallenge{}, ErrInvalidOTPCode
	}

	t := now
	latest.ConsumedAt = &t
	r.challenges[latest.ID] = *latest
	return *latest, nil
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

// SaveOIDCState persists a server-side CSRF state, browser binding hash, nonce, and PKCE verifier.
func (r *MemoryRepository) SaveOIDCState(_ context.Context, state OIDCState) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.oidcStates[state.StateHash] = state
	return nil
}

// ConsumeOIDCState atomically retrieves and deletes a matching OIDC state, rejecting expired ones.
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

// SaveOIDCExchangeCode stores a short-lived single-use SPA handoff code.
func (r *MemoryRepository) SaveOIDCExchangeCode(_ context.Context, code OIDCExchangeCode) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.exchangeCodes[code.CodeHash] = code
	return nil
}

// ConsumeOIDCExchangeCode atomically consumes a single-use exchange code bound to browserBindingHash.
func (r *MemoryRepository) ConsumeOIDCExchangeCode(_ context.Context, codeHash, browserBindingHash string, now time.Time) (User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	rec, ok := r.exchangeCodes[codeHash]
	if !ok {
		return User{}, ErrInvalidExchangeCode
	}
	delete(r.exchangeCodes, codeHash)
	if !rec.ExpiresAt.After(now) {
		return User{}, ErrInvalidExchangeCode
	}
	if subtle.ConstantTimeCompare([]byte(rec.BrowserBindingHash), []byte(browserBindingHash)) != 1 {
		return User{}, ErrInvalidExchangeCode
	}
	u, exists := r.users[rec.UserID]
	if !exists {
		return User{}, ErrInvalidExchangeCode
	}
	return u, nil
}

// CreateRefreshToken inserts a new hashed refresh token.
func (r *MemoryRepository) CreateRefreshToken(_ context.Context, tok RefreshToken) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.refreshToks[tok.TokenHash] = tok
	return nil
}

// RotateRefreshToken atomically rotates a valid token, revokes its entire family on reuse,
// or rejects normally logged-out/expired tokens.
func (r *MemoryRepository) RotateRefreshToken(_ context.Context, oldTokenHash string, nextTok RefreshToken, now time.Time) (User, RefreshToken, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	existing, ok := r.refreshToks[oldTokenHash]
	if !ok {
		return User{}, RefreshToken{}, ErrInvalidRefreshToken
	}

	// RFC 9700 reuse detection: presenting an already-ROTATED token indicates replay/theft.
	if existing.ReplacedByID != nil {
		for h, tok := range r.refreshToks {
			if tok.FamilyID == existing.FamilyID && tok.RevokedAt == nil {
				t := now
				tok.RevokedAt = &t
				r.refreshToks[h] = tok
			}
		}
		return User{}, RefreshToken{}, ErrRefreshTokenReused
	}

	// Cleanly logged-out or expired token (not rotated) -> standard invalid refresh token.
	if existing.RevokedAt != nil || !existing.ExpiresAt.After(now) {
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
