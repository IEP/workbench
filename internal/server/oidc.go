package server

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/auth"
	"github.com/IEP/workbench/internal/config"
)

// oidcPath is where sign-in starts and where the provider sends the browser back: register
// https://<host>/api/auth/oidc/login as the redirect URI.
const (
	oidcPath   = "/api/auth/oidc/login"
	flowCookie = "wb_oidc_flow"
	flowTTL    = 10 * time.Minute
)

// OIDC is sign-in through the organization's OpenID Connect provider: code flow with PKCE, a state and
// a nonce, kept in a short-lived cookie limited to the sign-in path. After it, the user gets a normal
// workbench session; the provider's tokens aren't kept.
type OIDC struct {
	cfg      *config.Config
	accounts *auth.Accounts
	sessions *auth.Sessions
	identity *auth.Identity
	log      *slog.Logger

	mu       sync.Mutex
	provider *oidc.Provider // discovered on first use, so a provider that's down doesn't stop the server
}

// NewOIDCRoute serves oidcPath: it starts the sign-in, and finishes it when the provider sends the
// browser back. It answers 404 unless multi-user mode has an OIDC provider configured.
func NewOIDCRoute(cfg *config.Config, accounts *auth.Accounts, sessions *auth.Sessions, identity *auth.Identity, log *slog.Logger) Route {
	o := &OIDC{cfg: cfg, accounts: accounts, sessions: sessions, identity: identity, log: log}
	return Route{Pattern: "GET " + oidcPath, Handler: o}
}

func (o *OIDC) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if o.cfg.Mode != config.ModeMulti || !o.cfg.OIDC.Enabled() {
		WriteError(w, apperr.NotFound("Organization sign-in isn't configured"), o.log)
		return
	}
	if r.URL.Query().Has("code") || r.URL.Query().Has("error") {
		o.callback(w, r)
		return
	}
	o.start(w, r)
}

func (o *OIDC) oauth(ctx context.Context, r *http.Request) (*oauth2.Config, *oidc.Provider, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.provider == nil {
		p, err := oidc.NewProvider(ctx, o.cfg.OIDC.Issuer)
		if err != nil {
			return nil, nil, apperr.Unavailable("The sign-in provider can't be reached: %v", err)
		}
		o.provider = p
	}
	return &oauth2.Config{
		ClientID:     o.cfg.OIDC.ClientID,
		ClientSecret: o.cfg.OIDC.ClientSecret,
		Endpoint:     o.provider.Endpoint(),
		RedirectURL:  baseURL(r, o.cfg) + oidcPath,
		Scopes:       []string{oidc.ScopeOpenID, "email", "profile"},
	}, o.provider, nil
}

func (o *OIDC) start(w http.ResponseWriter, r *http.Request) {
	conf, _, err := o.oauth(r.Context(), r)
	if err != nil {
		WriteError(w, err, o.log)
		return
	}
	state, nonce, verifier := random(), random(), oauth2.GenerateVerifier()
	// Secure follows multi.secure_cookie, like the session cookie: off for plain-HTTP deployments.
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // G124: Secure is the operator's multi.secure_cookie setting
		Name: flowCookie, Value: state + "." + nonce + "." + verifier, Path: "/api/auth/oidc",
		MaxAge: int(flowTTL.Seconds()), HttpOnly: true, Secure: o.cfg.Multi.SecureCookie, SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, conf.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)), http.StatusFound)
}

func (o *OIDC) callback(w http.ResponseWriter, r *http.Request) {
	// Deletes the flow cookie: it carries no value, so the attributes that protect one don't matter.
	expired := &http.Cookie{Name: flowCookie, Path: "/api/auth/oidc", MaxAge: -1, HttpOnly: true} //nolint:gosec // G124: an expired cookie with no value
	http.SetCookie(w, expired)
	if e := r.URL.Query().Get("error"); e != "" {
		WriteError(w, apperr.Forbidden("Sign-in was refused by the provider: %s", e), o.log)
		return
	}
	c, err := r.Cookie(flowCookie)
	parts := strings.Split(valueOr(c, err), ".")
	if len(parts) != 3 || parts[0] != r.URL.Query().Get("state") {
		WriteError(w, apperr.Invalid("The sign-in expired or came from elsewhere; start again"), o.log)
		return
	}
	nonce, verifier := parts[1], parts[2]
	conf, provider, err := o.oauth(r.Context(), r)
	if err != nil {
		WriteError(w, err, o.log)
		return
	}
	tok, err := conf.Exchange(r.Context(), r.URL.Query().Get("code"), oauth2.VerifierOption(verifier))
	if err != nil {
		WriteError(w, apperr.Forbidden("The sign-in provider didn't accept the sign-in: %v", err), o.log)
		return
	}
	raw, ok := tok.Extra("id_token").(string)
	if !ok {
		WriteError(w, apperr.Forbidden("The sign-in provider sent no ID token"), o.log)
		return
	}
	idToken, err := provider.Verifier(&oidc.Config{ClientID: o.cfg.OIDC.ClientID}).Verify(r.Context(), raw)
	if err != nil || idToken.Nonce != nonce {
		WriteError(w, apperr.Forbidden("The sign-in couldn't be verified"), o.log)
		return
	}
	var claims struct {
		PreferredUsername string `json:"preferred_username"`
		Email             string `json:"email"`
		EmailVerified     any    `json:"email_verified"`
		Name              string `json:"name"`
	}
	if err := idToken.Claims(&claims); err != nil {
		WriteError(w, err, o.log)
		return
	}
	u, err := o.accounts.ResolveOIDC(r.Context(), auth.Claims{
		Issuer: idToken.Issuer, Subject: idToken.Subject, PreferredUsername: claims.PreferredUsername,
		Email: claims.Email, EmailVerified: truthy(claims.EmailVerified), Name: claims.Name,
	})
	if err != nil {
		WriteError(w, err, o.log)
		return
	}
	token, err := o.sessions.Create(r.Context(), u.ID, r.UserAgent())
	if err != nil {
		WriteError(w, err, o.log)
		return
	}
	w.Header().Add("Set-Cookie", o.identity.SessionCookieValue(token, int(o.cfg.Multi.SessionTTL.Seconds())))
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// truthy reads email_verified, which some providers send as a string.
func truthy(v any) bool {
	switch b := v.(type) {
	case bool:
		return b
	case string:
		return strings.EqualFold(b, "true")
	}
	return false
}

func valueOr(c *http.Cookie, err error) string {
	if errors.Is(err, http.ErrNoCookie) || c == nil {
		return ""
	}
	return c.Value
}

func random() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
