package auth

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/emailallow"
)

// Claims identify someone signed in through the OpenID Connect provider.
type Claims struct {
	Issuer            string
	Subject           string
	PreferredUsername string
	Email             string
	EmailVerified     bool
	Name              string
}

var (
	nonUsername    = regexp.MustCompile(`[^a-z0-9._-]+`)
	leadingNonWord = regexp.MustCompile(`^[^a-z0-9]+`)
)

// ResolveOIDC maps a provider identity to an account by issuer + subject only. Never by username or
// email: that would let whoever can pick a name or address at the provider take over an account.
func (a *Accounts) ResolveOIDC(ctx context.Context, c Claims) (entities.User, error) {
	if c.Issuer == "" || c.Subject == "" {
		return entities.User{}, apperr.Forbidden("The sign-in provider didn't identify you")
	}
	if err := a.checkEmail(c); err != nil {
		return entities.User{}, err
	}
	key := c.Issuer + "|" + c.Subject
	var out entities.User
	err := a.tx.Execute(ctx, func(ctx context.Context) error {
		u, err := a.users.ByOIDCSubject(ctx, key)
		if err == nil {
			if u.Disabled {
				return apperr.Forbidden("This account is disabled")
			}
			out = u
			return nil
		}
		if !errors.Is(err, entities.ErrNotFound) {
			return err
		}
		if !a.cfg.OIDC.AutoCreate {
			return apperr.Forbidden("No workbench account is linked to this sign-in; ask an administrator")
		}
		name, err := a.freeUsername(ctx, usernameBase(c))
		if err != nil {
			return err
		}
		display := strings.TrimSpace(c.Name)
		if display == "" {
			display = name
		}
		out = entities.User{Username: name, DisplayName: display, OIDCSubject: null.StringFrom(key), CreatedAt: entities.Now()}
		out.ID, err = a.users.Create(ctx, out)
		return err
	})
	return out, err
}

// checkEmail applies oidc.allowed_emails. The refusal doesn't list the entries: they may name people.
func (a *Accounts) checkEmail(c Claims) error {
	list, err := emailallow.Parse(a.cfg.OIDC.EmailAllowlist())
	if err != nil {
		return err // config validation refuses bad entries at start, so this is only a safeguard
	}
	if list.Empty() || (c.EmailVerified && list.Allows(c.Email)) {
		return nil
	}
	return apperr.Forbidden("This account isn't allowed to sign in here; ask an administrator")
}

func usernameBase(c Claims) string {
	raw := "user"
	if c.PreferredUsername != "" {
		raw = c.PreferredUsername
	} else if c.Email != "" {
		raw, _, _ = strings.Cut(c.Email, "@")
	}
	s := leadingNonWord.ReplaceAllString(nonUsername.ReplaceAllString(strings.ToLower(raw), "-"), "")
	if len(s) < 2 {
		s = "user-" + s
	}
	if len(s) > 34 {
		s = s[:34]
	}
	return s
}

func (a *Accounts) freeUsername(ctx context.Context, base string) (string, error) {
	for i := 1; ; i++ {
		candidate := base
		if i > 1 {
			candidate = fmt.Sprintf("%s-%d", base, i)
		}
		_, err := a.users.ByUsername(ctx, candidate)
		if errors.Is(err, entities.ErrNotFound) {
			return candidate, nil
		}
		if err != nil {
			return "", err
		}
	}
}
