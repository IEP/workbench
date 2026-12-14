package auth

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/domain/entities"
)

// LocalUsername is single-user mode's fixed account.
const LocalUsername = "local"

// ViaHeader marks where a request comes from; the CLI sends "cli".
const ViaHeader = "X-Workbench-Via"

// LocalUser holds single-user mode's fixed caller once start-up has created it.
type LocalUser struct {
	caller atomic.Pointer[entities.Caller]
}

// NewLocalUser is empty until Set: single-user mode has no caller before start-up.
func NewLocalUser() *LocalUser { return &LocalUser{} }

// Set makes u the caller of every request (an administrator).
func (l *LocalUser) Set(u entities.User) {
	l.caller.Store(&entities.Caller{UserID: u.ID, Username: u.Username, Admin: true})
}

func (l *LocalUser) get() (entities.Caller, bool) {
	c := l.caller.Load()
	if c == nil {
		return entities.Caller{}, false
	}
	return *c, true
}

// Identity is the single identity seam: every request gets its caller here, and nothing downstream
// knows whether the server runs in single or multi mode.
//
// single: the fixed local user, no credentials. multi: "Authorization: Bearer wbk_…" (a token, limited
// by scope and workspace) or the session cookie. A bearer header that isn't a valid token is anonymous,
// never silently replaced by a cookie.
type Identity struct {
	cfg      *config.Config
	local    *LocalUser
	sessions *Sessions
	tokens   *Tokens
	log      *slog.Logger
}

// NewIdentity authenticates requests as cfg.Mode requires.
func NewIdentity(cfg *config.Config, local *LocalUser, sessions *Sessions, tokens *Tokens, log *slog.Logger) *Identity {
	return &Identity{cfg: cfg, local: local, sessions: sessions, tokens: tokens, log: log}
}

type callerKey struct{}

// Middleware puts the caller (if any) in the request's context.
func (id *Identity) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, ok, err := id.authenticate(r)
		if err != nil {
			id.log.Error("authentication lookup failed", "err", err)
			http.Error(w, `{"error":"Internal error"}`, http.StatusInternalServerError)
			return
		}
		if ok {
			c.Via = entities.ViaUI
			if strings.EqualFold(r.Header.Get(ViaHeader), entities.ViaCLI) {
				c.Via = entities.ViaCLI
			}
			r = r.WithContext(context.WithValue(r.Context(), callerKey{}, c))
		}
		next.ServeHTTP(w, r)
	})
}

func (id *Identity) authenticate(r *http.Request) (entities.Caller, bool, error) {
	if id.cfg.Mode == config.ModeSingle {
		c, ok := id.local.get()
		return c, ok, nil
	}
	if authz := r.Header.Get("Authorization"); len(authz) > 7 && strings.EqualFold(authz[:7], "Bearer ") {
		return id.tokens.Authenticate(r.Context(), authz[7:])
	}
	cookie, err := r.Cookie(SessionCookie)
	if err != nil {
		return entities.Caller{}, false, nil
	}
	return id.sessions.Lookup(r.Context(), cookie.Value)
}

// CallerFrom is the authenticated caller, if any.
func CallerFrom(ctx context.Context) (entities.Caller, bool) {
	c, ok := ctx.Value(callerKey{}).(entities.Caller)
	return c, ok
}

// RequireCaller is the authenticated caller, or an unauthenticated error.
func RequireCaller(ctx context.Context) (entities.Caller, error) {
	if c, ok := CallerFrom(ctx); ok {
		return c, nil
	}
	return entities.Caller{}, apperr.Unauthenticated("Sign in first")
}

// WithCaller is ctx carrying c (background work acting as a user, tests).
func WithCaller(ctx context.Context, c entities.Caller) context.Context {
	return context.WithValue(ctx, callerKey{}, c)
}

// SessionCookieValue is the Set-Cookie value for a session token (empty token and maxAge 0 clear it).
func (id *Identity) SessionCookieValue(token string, maxAgeSeconds int) string {
	v := SessionCookie + "=" + token + "; Path=/; HttpOnly; SameSite=Lax; Max-Age=" + strconv.Itoa(max(0, maxAgeSeconds))
	if id.cfg.Multi.SecureCookie {
		v += "; Secure"
	}
	return v
}
