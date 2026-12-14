package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/domain"
	"github.com/IEP/workbench/internal/domain/entities"
)

// SessionCookie holds the session token.
const SessionCookie = "wb_session"

const sessionCacheTTL = 30 * time.Second

// Sessions are login sessions. The cookie holds 32 random bytes; the database keeps only their
// SHA-256, so a leaked database doesn't hand out sessions. Lookups are cached briefly to keep the
// database off the request path; logout, disabling a user and password changes evict at once.
type Sessions struct {
	sessions domain.SessionRepo
	users    domain.UserRepo
	ttl      time.Duration

	mu    sync.Mutex
	cache map[string]cachedSession
	// Bumped before and after every revocation and read before every database lookup: a lookup that
	// overlapped a revocation sees a different value afterwards and doesn't cache what it read.
	generation atomic.Int64
}

type cachedSession struct {
	caller   entities.Caller
	expires  time.Time
	cachedAt time.Time
}

// NewSessions keeps sessions for cfg.Multi.SessionTTL.
func NewSessions(sessions domain.SessionRepo, users domain.UserRepo, cfg *config.Config) *Sessions {
	return &Sessions{sessions: sessions, users: users, ttl: cfg.Multi.SessionTTL, cache: map[string]cachedSession{}}
}

// Create starts a session and returns the token for the cookie.
func (s *Sessions) Create(ctx context.Context, userID int64, userAgent string) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(b)
	if len(userAgent) > 200 {
		userAgent = userAgent[:200]
	}
	now := entities.Now()
	_, err := s.sessions.Create(ctx, entities.Session{
		UserID: userID, TokenHash: sha256Hex(token), CreatedAt: now, ExpiresAt: now.Add(s.ttl), LastSeenAt: now,
		UserAgent: null.NewString(userAgent, userAgent != ""),
	})
	return token, err
}

// Lookup is the caller a live session token belongs to; ok is false for anything else.
func (s *Sessions) Lookup(ctx context.Context, token string) (entities.Caller, bool, error) {
	if len(token) < 20 || len(token) > 100 {
		return entities.Caller{}, false, nil
	}
	h := sha256Hex(token)
	now := time.Now()
	s.mu.Lock()
	c, hit := s.cache[h]
	s.mu.Unlock()
	if hit && now.Sub(c.cachedAt) < sessionCacheTTL && c.expires.After(now) {
		return c.caller, true, nil
	}
	gen := s.generation.Load()
	fresh, ok, err := s.load(ctx, h)
	if err != nil || !ok {
		s.mu.Lock()
		delete(s.cache, h)
		s.mu.Unlock()
		return entities.Caller{}, false, err
	}
	if s.generation.Load() != gen {
		// A revocation ran meanwhile and may have missed this entry: don't cache, and re-check.
		fresh, ok, err = s.load(ctx, h)
		return fresh.caller, ok, err
	}
	s.mu.Lock()
	s.cache[h] = fresh
	s.mu.Unlock()
	return fresh.caller, true, nil
}

func (s *Sessions) load(ctx context.Context, hash string) (cachedSession, bool, error) {
	now := entities.Now()
	sess, err := s.sessions.ByTokenHash(ctx, hash)
	if errors.Is(err, entities.ErrNotFound) {
		return cachedSession{}, false, nil
	}
	if err != nil {
		return cachedSession{}, false, err
	}
	if sess.ExpiresAt.Before(now) {
		return cachedSession{}, false, nil
	}
	u, err := s.users.Get(ctx, sess.UserID)
	if errors.Is(err, entities.ErrNotFound) || (err == nil && u.Disabled) {
		return cachedSession{}, false, nil
	}
	if err != nil {
		return cachedSession{}, false, err
	}
	if sess.LastSeenAt.Before(now.Add(-5 * time.Minute)) {
		if err := s.sessions.Touch(ctx, sess.ID, now); err != nil {
			return cachedSession{}, false, err
		}
	}
	caller := entities.Caller{UserID: u.ID, Username: u.Username, Admin: u.Admin}
	return cachedSession{caller: caller, expires: sess.ExpiresAt, cachedAt: time.Now()}, true, nil
}

// Revoke ends one session (logout).
func (s *Sessions) Revoke(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	h := sha256Hex(token)
	s.evict(func(k string, _ cachedSession) bool { return k == h })
	err := s.sessions.DeleteByTokenHash(ctx, h)
	s.evict(func(k string, _ cachedSession) bool { return k == h })
	return err
}

// RevokeAll ends every session of a user (password change, disable, delete), except keepToken's.
func (s *Sessions) RevokeAll(ctx context.Context, userID int64, keepToken string) error {
	keep := ""
	if keepToken != "" {
		keep = sha256Hex(keepToken)
	}
	match := func(k string, c cachedSession) bool { return c.caller.UserID == userID && k != keep }
	s.evict(match)
	err := s.sessions.DeleteForUser(ctx, userID, keep)
	s.evict(match) // again after the delete: catches lookups that read the rows before it
	return err
}

// Forget drops a user's cached sessions so role and admin changes apply on the next request.
func (s *Sessions) Forget(userID int64) {
	s.evict(func(_ string, c cachedSession) bool { return c.caller.UserID == userID })
}

func (s *Sessions) evict(match func(string, cachedSession) bool) {
	s.generation.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, c := range s.cache {
		if match(k, c) {
			delete(s.cache, k)
		}
	}
}

// PurgeExpired deletes expired sessions.
func (s *Sessions) PurgeExpired(ctx context.Context) error {
	now := time.Now()
	s.evict(func(_ string, c cachedSession) bool { return c.expires.Before(now) })
	return s.sessions.DeleteExpired(ctx, entities.Now())
}
