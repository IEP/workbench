package domain

import (
	"context"
	"time"

	"github.com/IEP/workbench/internal/domain/entities"
)

// UserRepo stores accounts.
type UserRepo interface {
	Get(ctx context.Context, id int64) (entities.User, error)
	ByUsername(ctx context.Context, username string) (entities.User, error)
	ByOIDCSubject(ctx context.Context, subject string) (entities.User, error)
	List(ctx context.Context) ([]entities.User, error)
	Create(ctx context.Context, u entities.User) (int64, error)
	Update(ctx context.Context, u entities.User) error
	Delete(ctx context.Context, id int64) error
	// Active administrators, optionally excluding one user.
	CountActiveAdmins(ctx context.Context, excludeID int64) (int64, error)
	// Enabled accounts that can sign in with a password.
	CountPasswordLogins(ctx context.Context) (int64, error)
}

// SessionRepo stores browser sessions, found by the hash of their token.
type SessionRepo interface {
	Create(ctx context.Context, s entities.Session) (int64, error)
	ByTokenHash(ctx context.Context, hash string) (entities.Session, error)
	Touch(ctx context.Context, id int64, at time.Time) error
	DeleteByTokenHash(ctx context.Context, hash string) error
	// Deletes every session of the user except the one with keepHash (empty: all).
	DeleteForUser(ctx context.Context, userID int64, keepHash string) error
	DeleteExpired(ctx context.Context, now time.Time) error
}

// TokenRepo stores personal access tokens.
type TokenRepo interface {
	Create(ctx context.Context, t entities.APIToken) (int64, error)
	Get(ctx context.Context, id int64) (entities.APIToken, error)
	// Live (unrevoked) tokens of a user, newest first.
	ListActive(ctx context.Context, userID int64) ([]entities.APIToken, error)
	Revoke(ctx context.Context, id int64, at time.Time) error
	RevokeAllForUser(ctx context.Context, userID int64, at time.Time) error
	TouchUsed(ctx context.Context, id int64, at time.Time) error
}

// ProviderKeyRepo stores users' sealed LLM provider keys.
type ProviderKeyRepo interface {
	Create(ctx context.Context, k entities.ProviderKey) (int64, error)
	Get(ctx context.Context, id int64) (entities.ProviderKey, error)
	ListForUser(ctx context.Context, userID int64) ([]entities.ProviderKey, error)
	Delete(ctx context.Context, id int64) error
	// SetKeyEnc stores the sealed key (sealed after insert: the id is part of its associated data).
	SetKeyEnc(ctx context.Context, id int64, keyEnc string) error
}
