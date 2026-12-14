package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain"
	"github.com/IEP/workbench/internal/domain/entities"
)

// TokenPrefix starts every personal access token.
const TokenPrefix = "wbk_"

var tokenFormat = regexp.MustCompile(`^wbk_(\d{1,18})_([A-Za-z0-9_-]{43})$`)

const tokenCacheTTL = 30 * time.Second

// Tokens are personal access tokens: wbk_<id>_<secret>. The id finds the row; the secret is checked
// against its stored SHA-256 in constant time. Lookups are cached briefly (revocations and user changes
// evict at once).
type Tokens struct {
	tokens     domain.TokenRepo
	users      domain.UserRepo
	workspaces domain.WorkspaceRepo

	mu         sync.Mutex
	cache      map[string]cachedToken
	generation atomic.Int64
}

type cachedToken struct {
	caller entities.Caller
	at     time.Time
}

// NewTokens is the token service; tokens bound to a workspace are checked against memberships.
func NewTokens(tokens domain.TokenRepo, users domain.UserRepo, workspaces domain.WorkspaceRepo) *Tokens {
	return &Tokens{tokens: tokens, users: users, workspaces: workspaces, cache: map[string]cachedToken{}}
}

// NewToken is a token request.
type NewToken struct {
	Name  string
	Scope string
	// Zero: every workspace of the user.
	WorkspaceID int64
	// Zero: never expires.
	ExpiresInDays int
}

// Create makes a token and returns it with its value (shown once).
func (t *Tokens) Create(ctx context.Context, userID int64, req NewToken) (entities.APIToken, string, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" || len([]rune(name)) > 80 {
		return entities.APIToken{}, "", apperr.Invalid("Give the token a name (up to 80 characters)")
	}
	scope := entities.TokenScope(strings.ToLower(strings.TrimSpace(req.Scope)))
	if scope == "" {
		scope = entities.ScopeRead
	}
	if scope != entities.ScopeRead && scope != entities.ScopeWrite && scope != entities.ScopeAdmin {
		return entities.APIToken{}, "", apperr.Invalid("scope must be read, write or admin")
	}
	if req.ExpiresInDays != 0 && (req.ExpiresInDays < 1 || req.ExpiresInDays > 3650) {
		return entities.APIToken{}, "", apperr.Invalid("expiresInDays must be 1–3650")
	}
	if req.WorkspaceID != 0 {
		if _, err := t.workspaces.Membership(ctx, req.WorkspaceID, userID); errors.Is(err, entities.ErrNotFound) {
			return entities.APIToken{}, "", apperr.NotFound("Workspace not found")
		} else if err != nil {
			return entities.APIToken{}, "", err
		}
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return entities.APIToken{}, "", err
	}
	secret := base64.RawURLEncoding.EncodeToString(b)
	now := entities.Now()
	tok := entities.APIToken{
		UserID: userID, Name: name, SecretHash: sha256Hex(secret), Scope: scope,
		WorkspaceID: null.NewInt(req.WorkspaceID, req.WorkspaceID != 0), CreatedAt: now,
	}
	if req.ExpiresInDays != 0 {
		tok.ExpiresAt = null.TimeFrom(now.AddDate(0, 0, req.ExpiresInDays))
	}
	id, err := t.tokens.Create(ctx, tok)
	if err != nil {
		return entities.APIToken{}, "", err
	}
	tok.ID = id
	return tok, fmt.Sprintf("%s%d_%s", TokenPrefix, id, secret), nil
}

// List is the user's unrevoked tokens, newest first (expired ones included; secrets aren't stored).
func (t *Tokens) List(ctx context.Context, userID int64) ([]entities.APIToken, error) {
	return t.tokens.ListActive(ctx, userID)
}

// Revoke revokes one of the user's tokens; it stops working at once.
func (t *Tokens) Revoke(ctx context.Context, userID, tokenID int64) error {
	tok, err := t.tokens.Get(ctx, tokenID)
	if errors.Is(err, entities.ErrNotFound) || (err == nil && (tok.UserID != userID || tok.RevokedAt.Valid)) {
		return apperr.NotFound("Token not found")
	}
	if err != nil {
		return err
	}
	if err := t.tokens.Revoke(ctx, tokenID, entities.Now()); err != nil {
		return err
	}
	t.EvictAll()
	return nil
}

// Authenticate is the caller a live token belongs to; ok is false for anything that isn't one.
func (t *Tokens) Authenticate(ctx context.Context, value string) (entities.Caller, bool, error) {
	value = strings.TrimSpace(value)
	m := tokenFormat.FindStringSubmatch(value)
	if m == nil {
		return entities.Caller{}, false, nil
	}
	key := sha256Hex(value)
	t.mu.Lock()
	c, hit := t.cache[key]
	t.mu.Unlock()
	if hit && time.Since(c.at) < tokenCacheTTL {
		return c.caller, true, nil
	}
	gen := t.generation.Load()
	id, _ := strconv.ParseInt(m[1], 10, 64)
	tok, err := t.tokens.Get(ctx, id)
	if errors.Is(err, entities.ErrNotFound) {
		return entities.Caller{}, false, nil
	}
	if err != nil {
		return entities.Caller{}, false, err
	}
	now := entities.Now()
	if tok.RevokedAt.Valid || (tok.ExpiresAt.Valid && tok.ExpiresAt.Time.Before(now)) {
		return entities.Caller{}, false, nil
	}
	if subtle.ConstantTimeCompare([]byte(tok.SecretHash), []byte(sha256Hex(m[2]))) != 1 {
		return entities.Caller{}, false, nil
	}
	u, err := t.users.Get(ctx, tok.UserID)
	if errors.Is(err, entities.ErrNotFound) || (err == nil && u.Disabled) {
		return entities.Caller{}, false, nil
	}
	if err != nil {
		return entities.Caller{}, false, err
	}
	if !tok.LastUsedAt.Valid || tok.LastUsedAt.Time.Before(now.Add(-5*time.Minute)) {
		if err := t.tokens.TouchUsed(ctx, tok.ID, now); err != nil {
			return entities.Caller{}, false, err
		}
	}
	caller := entities.Caller{
		UserID: u.ID, Username: u.Username, Admin: u.Admin, RoleCap: tok.Scope.RoleCap(),
		WorkspaceID: tok.WorkspaceID.Int64, ViaToken: true,
	}
	if t.generation.Load() == gen {
		t.mu.Lock()
		t.cache[key] = cachedToken{caller: caller, at: time.Now()}
		t.mu.Unlock()
	}
	return caller, true, nil
}

// RevokeAll revokes every token of a user (an administrator reset their password: treat it as a
// compromise).
func (t *Tokens) RevokeAll(ctx context.Context, userID int64) error {
	err := t.tokens.RevokeAllForUser(ctx, userID, entities.Now())
	t.EvictAll()
	return err
}

// EvictAll drops every cached token, after any token or user change (cheap: the cache only saves
// database reads).
func (t *Tokens) EvictAll() {
	t.generation.Add(1)
	t.mu.Lock()
	clear(t.cache)
	t.mu.Unlock()
}
