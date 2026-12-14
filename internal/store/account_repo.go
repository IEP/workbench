package store

import (
	"context"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/domain"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/store/sqlcdb"
)

// UserRepo implements domain.UserRepo: accounts in SQLite.
type UserRepo struct{ db *DB }

var _ domain.UserRepo = (*UserRepo)(nil)

// NewUserRepo returns the repository on db.
func NewUserRepo(db *DB) *UserRepo { return &UserRepo{db: db} }

func toUser(r sqlcdb.AppUser) entities.User {
	return entities.User{
		ID: r.ID, Username: r.Username, DisplayName: r.DisplayName, PasswordHash: r.PasswordHash,
		OIDCSubject: r.OidcSubject, Admin: r.IsAdmin, Disabled: r.Disabled, CreatedAt: r.CreatedAt,
	}
}

func (r *UserRepo) Get(ctx context.Context, id int64) (entities.User, error) {
	row, err := r.db.q(ctx).GetUser(ctx, id)
	return one(row, err, toUser)
}

func (r *UserRepo) ByUsername(ctx context.Context, username string) (entities.User, error) {
	row, err := r.db.q(ctx).GetUserByUsername(ctx, username)
	return one(row, err, toUser)
}

func (r *UserRepo) ByOIDCSubject(ctx context.Context, subject string) (entities.User, error) {
	row, err := r.db.q(ctx).GetUserByOIDCSubject(ctx, null.StringFrom(subject))
	return one(row, err, toUser)
}

func (r *UserRepo) List(ctx context.Context) ([]entities.User, error) {
	rows, err := r.db.q(ctx).ListUsers(ctx)
	return all(rows, err, toUser)
}

func (r *UserRepo) Create(ctx context.Context, u entities.User) (int64, error) {
	return r.db.q(ctx).CreateUser(ctx, sqlcdb.CreateUserParams{
		Username: u.Username, DisplayName: u.DisplayName, PasswordHash: u.PasswordHash,
		OidcSubject: u.OIDCSubject, IsAdmin: u.Admin, Disabled: u.Disabled, CreatedAt: u.CreatedAt,
	})
}

func (r *UserRepo) Update(ctx context.Context, u entities.User) error {
	return r.db.q(ctx).UpdateUser(ctx, sqlcdb.UpdateUserParams{
		DisplayName: u.DisplayName, PasswordHash: u.PasswordHash, OidcSubject: u.OIDCSubject,
		IsAdmin: u.Admin, Disabled: u.Disabled, ID: u.ID,
	})
}

func (r *UserRepo) Delete(ctx context.Context, id int64) error {
	return r.db.q(ctx).DeleteUser(ctx, id)
}

func (r *UserRepo) CountActiveAdmins(ctx context.Context, excludeID int64) (int64, error) {
	return r.db.q(ctx).CountActiveAdmins(ctx, excludeID)
}

func (r *UserRepo) CountPasswordLogins(ctx context.Context) (int64, error) {
	return r.db.q(ctx).CountPasswordLogins(ctx)
}

// SessionRepo implements domain.SessionRepo: browser sessions in SQLite.
type SessionRepo struct{ db *DB }

var _ domain.SessionRepo = (*SessionRepo)(nil)

// NewSessionRepo returns the repository on db.
func NewSessionRepo(db *DB) *SessionRepo { return &SessionRepo{db: db} }

func toSession(r sqlcdb.UserSession) entities.Session {
	return entities.Session{
		ID: r.ID, UserID: r.UserID, TokenHash: r.TokenHash, CreatedAt: r.CreatedAt, ExpiresAt: r.ExpiresAt,
		LastSeenAt: r.LastSeenAt, UserAgent: r.UserAgent,
	}
}

func (r *SessionRepo) Create(ctx context.Context, s entities.Session) (int64, error) {
	return r.db.q(ctx).CreateSession(ctx, sqlcdb.CreateSessionParams{
		UserID: s.UserID, TokenHash: s.TokenHash, CreatedAt: s.CreatedAt, ExpiresAt: s.ExpiresAt,
		LastSeenAt: s.LastSeenAt, UserAgent: s.UserAgent,
	})
}

func (r *SessionRepo) ByTokenHash(ctx context.Context, hash string) (entities.Session, error) {
	row, err := r.db.q(ctx).GetSessionByTokenHash(ctx, hash)
	return one(row, err, toSession)
}

func (r *SessionRepo) Touch(ctx context.Context, id int64, at time.Time) error {
	return r.db.q(ctx).TouchSession(ctx, sqlcdb.TouchSessionParams{LastSeenAt: at, ID: id})
}

func (r *SessionRepo) DeleteByTokenHash(ctx context.Context, hash string) error {
	return r.db.q(ctx).DeleteSessionByTokenHash(ctx, hash)
}

func (r *SessionRepo) DeleteForUser(ctx context.Context, userID int64, keepHash string) error {
	return r.db.q(ctx).DeleteSessionsForUser(ctx, sqlcdb.DeleteSessionsForUserParams{UserID: userID, TokenHash: keepHash})
}

func (r *SessionRepo) DeleteExpired(ctx context.Context, now time.Time) error {
	return r.db.q(ctx).DeleteExpiredSessions(ctx, now)
}

// TokenRepo implements domain.TokenRepo: personal access tokens in SQLite.
type TokenRepo struct{ db *DB }

var _ domain.TokenRepo = (*TokenRepo)(nil)

// NewTokenRepo returns the repository on db.
func NewTokenRepo(db *DB) *TokenRepo { return &TokenRepo{db: db} }

func toToken(r sqlcdb.ApiToken) entities.APIToken {
	return entities.APIToken{
		ID: r.ID, UserID: r.UserID, Name: r.Name, SecretHash: r.SecretHash, Scope: entities.TokenScope(r.Scope),
		WorkspaceID: r.WorkspaceID, CreatedAt: r.CreatedAt, ExpiresAt: r.ExpiresAt, LastUsedAt: r.LastUsedAt,
		RevokedAt: r.RevokedAt,
	}
}

func (r *TokenRepo) Create(ctx context.Context, t entities.APIToken) (int64, error) {
	return r.db.q(ctx).CreateToken(ctx, sqlcdb.CreateTokenParams{
		UserID: t.UserID, Name: t.Name, SecretHash: t.SecretHash, Scope: string(t.Scope),
		WorkspaceID: t.WorkspaceID, CreatedAt: t.CreatedAt, ExpiresAt: t.ExpiresAt,
	})
}

func (r *TokenRepo) Get(ctx context.Context, id int64) (entities.APIToken, error) {
	row, err := r.db.q(ctx).GetToken(ctx, id)
	return one(row, err, toToken)
}

func (r *TokenRepo) ListActive(ctx context.Context, userID int64) ([]entities.APIToken, error) {
	rows, err := r.db.q(ctx).ListActiveTokens(ctx, userID)
	return all(rows, err, toToken)
}

func (r *TokenRepo) Revoke(ctx context.Context, id int64, at time.Time) error {
	return r.db.q(ctx).RevokeToken(ctx, sqlcdb.RevokeTokenParams{RevokedAt: null.TimeFrom(at), ID: id})
}

func (r *TokenRepo) RevokeAllForUser(ctx context.Context, userID int64, at time.Time) error {
	return r.db.q(ctx).RevokeTokensForUser(ctx, sqlcdb.RevokeTokensForUserParams{RevokedAt: null.TimeFrom(at), UserID: userID})
}

func (r *TokenRepo) TouchUsed(ctx context.Context, id int64, at time.Time) error {
	return r.db.q(ctx).TouchToken(ctx, sqlcdb.TouchTokenParams{LastUsedAt: null.TimeFrom(at), ID: id})
}

// ProviderKeyRepo implements domain.ProviderKeyRepo: LLM provider keys in SQLite.
type ProviderKeyRepo struct{ db *DB }

var _ domain.ProviderKeyRepo = (*ProviderKeyRepo)(nil)

// NewProviderKeyRepo returns the repository on db.
func NewProviderKeyRepo(db *DB) *ProviderKeyRepo { return &ProviderKeyRepo{db: db} }

func toProviderKey(r sqlcdb.ProviderKey) entities.ProviderKey {
	return entities.ProviderKey{
		ID: r.ID, UserID: r.UserID, Provider: entities.Provider(r.Provider), Label: r.Label, Model: r.Model,
		BaseURL: r.BaseUrl, KeyEnc: r.KeyEnc, KeyLast4: r.KeyLast4, CreatedAt: r.CreatedAt,
	}
}

func (r *ProviderKeyRepo) Create(ctx context.Context, k entities.ProviderKey) (int64, error) {
	return r.db.q(ctx).CreateProviderKey(ctx, sqlcdb.CreateProviderKeyParams{
		UserID: k.UserID, Provider: string(k.Provider), Label: k.Label, Model: k.Model, BaseUrl: k.BaseURL,
		KeyEnc: k.KeyEnc, KeyLast4: k.KeyLast4, CreatedAt: k.CreatedAt,
	})
}

func (r *ProviderKeyRepo) Get(ctx context.Context, id int64) (entities.ProviderKey, error) {
	row, err := r.db.q(ctx).GetProviderKey(ctx, id)
	return one(row, err, toProviderKey)
}

func (r *ProviderKeyRepo) ListForUser(ctx context.Context, userID int64) ([]entities.ProviderKey, error) {
	rows, err := r.db.q(ctx).ListProviderKeys(ctx, userID)
	return all(rows, err, toProviderKey)
}

func (r *ProviderKeyRepo) Delete(ctx context.Context, id int64) error {
	return r.db.q(ctx).DeleteProviderKey(ctx, id)
}

func (r *ProviderKeyRepo) SetKeyEnc(ctx context.Context, id int64, keyEnc string) error {
	return r.db.q(ctx).SetProviderKeyEnc(ctx, sqlcdb.SetProviderKeyEncParams{KeyEnc: keyEnc, ID: id})
}
