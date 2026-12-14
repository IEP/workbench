package auth

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/config"
	"github.com/IEP/workbench/internal/domain"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/tx"
)

var usernameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,39}$`)

// Accounts are local accounts: created by administrators, password-authenticated, or linked to an
// organization sign-in.
type Accounts struct {
	tx         tx.Runner
	users      domain.UserRepo
	workspaces domain.WorkspaceRepo
	sessions   *Sessions
	tokens     *Tokens
	throttle   *LoginThrottle
	cfg        *config.Config
}

// NewAccounts is the account service; account changes end sessions and tokens as they require.
func NewAccounts(tx tx.Runner, users domain.UserRepo, workspaces domain.WorkspaceRepo, sessions *Sessions,
	tokens *Tokens, throttle *LoginThrottle, cfg *config.Config,
) *Accounts {
	return &Accounts{tx: tx, users: users, workspaces: workspaces, sessions: sessions, tokens: tokens, throttle: throttle, cfg: cfg}
}

// NormalizeUsername lowercases and checks a username.
func NormalizeUsername(username string) (string, error) {
	u := strings.ToLower(strings.TrimSpace(username))
	if !usernameRe.MatchString(u) {
		return "", apperr.Invalid("Usernames are 2–40 characters: lowercase letters, digits, '.', '_' or '-'")
	}
	return u, nil
}

// Get is an account by id (entities.ErrNotFound when there's none).
func (a *Accounts) Get(ctx context.Context, id int64) (entities.User, error) {
	return a.users.Get(ctx, id)
}

// List is every account by username, disabled ones included.
func (a *Accounts) List(ctx context.Context) ([]entities.User, error) { return a.users.List(ctx) }

// NewUser is an account to create.
type NewUser struct {
	Username    string
	DisplayName string
	Password    string
	Admin       bool
}

// Create makes a password account after checking the username and password. Usernames are unique.
func (a *Accounts) Create(ctx context.Context, req NewUser) (entities.User, error) {
	username, err := NormalizeUsername(req.Username)
	if err != nil {
		return entities.User{}, err
	}
	if err := RequireStrongPassword(req.Password); err != nil {
		return entities.User{}, err
	}
	hash, err := HashPassword(req.Password)
	if err != nil {
		return entities.User{}, err
	}
	display := strings.TrimSpace(req.DisplayName)
	if display == "" {
		display = username
	}
	u := entities.User{
		Username: username, DisplayName: display, PasswordHash: null.StringFrom(hash), Admin: req.Admin,
		CreatedAt: entities.Now(),
	}
	err = a.tx.Execute(ctx, func(ctx context.Context) error {
		if _, err := a.users.ByUsername(ctx, username); err == nil {
			return apperr.Conflict("Username '%s' is taken", username)
		} else if !errors.Is(err, entities.ErrNotFound) {
			return err
		}
		u.ID, err = a.users.Create(ctx, u)
		return err
	})
	return u, err
}

// UserPatch changes an account; unset fields stay as they are.
type UserPatch struct {
	DisplayName null.String
	Admin       null.Bool
	Disabled    null.Bool
	Password    null.String
}

// Update changes another account as an administrator (actingUserID). Nobody can demote or disable
// themselves, and one administrator always remains. A new password ends the user's sessions and
// revokes their tokens.
func (a *Accounts) Update(ctx context.Context, actingUserID, userID int64, p UserPatch) (entities.User, error) {
	hash := ""
	if p.Password.Valid {
		if err := RequireStrongPassword(p.Password.String); err != nil {
			return entities.User{}, err
		}
		var err error
		if hash, err = HashPassword(p.Password.String); err != nil {
			return entities.User{}, err
		}
	}
	var u entities.User
	err := a.tx.Execute(ctx, func(ctx context.Context) error {
		var err error
		u, err = a.users.Get(ctx, userID)
		if errors.Is(err, entities.ErrNotFound) {
			return apperr.NotFound("User not found")
		} else if err != nil {
			return err
		}
		if userID == actingUserID && ((p.Admin.Valid && !p.Admin.Bool) || p.Disabled.ValueOrZero()) {
			return apperr.Invalid("You can't remove your own admin rights or disable yourself")
		}
		if p.Admin.Valid && !p.Admin.Bool && u.Admin {
			n, err := a.users.CountActiveAdmins(ctx, 0)
			if err != nil {
				return err
			}
			if n <= 1 {
				return apperr.Invalid("Keep at least one administrator")
			}
		}
		if d := strings.TrimSpace(p.DisplayName.String); p.DisplayName.Valid && d != "" {
			u.DisplayName = d
		}
		u.Admin = p.Admin.ValueOr(u.Admin)
		u.Disabled = p.Disabled.ValueOr(u.Disabled)
		if hash != "" {
			u.PasswordHash = null.StringFrom(hash)
		}
		return a.users.Update(ctx, u)
	})
	if err != nil {
		return entities.User{}, err
	}
	if hash != "" || p.Disabled.ValueOrZero() {
		err = a.sessions.RevokeAll(ctx, userID, "")
	} else {
		a.sessions.Forget(userID)
	}
	if hash != "" {
		// An administrator's reset usually answers a compromise: tokens go too.
		err = errors.Join(err, a.tokens.RevokeAll(ctx, userID))
	} else {
		a.tokens.EvictAll() // admin and disabled changes apply to tokens at once
	}
	return u, err
}

// Delete removes an account. Refused while it's the only owner of a workspace that has other members.
func (a *Accounts) Delete(ctx context.Context, actingUserID, userID int64) error {
	if userID == actingUserID {
		return apperr.Invalid("You can't delete your own account")
	}
	err := a.tx.Execute(ctx, func(ctx context.Context) error {
		u, err := a.users.Get(ctx, userID)
		if errors.Is(err, entities.ErrNotFound) {
			return apperr.NotFound("User not found")
		} else if err != nil {
			return err
		}
		if u.Admin {
			n, err := a.users.CountActiveAdmins(ctx, userID)
			if err != nil {
				return err
			}
			if n == 0 {
				return apperr.Invalid("Keep at least one administrator")
			}
		}
		ms, err := a.workspaces.MembershipsOfUser(ctx, userID)
		if err != nil {
			return err
		}
		for _, m := range ms {
			if m.Role != entities.RoleOwner {
				continue
			}
			owners, err := a.workspaces.CountOtherOwners(ctx, m.WorkspaceID, userID)
			if err != nil {
				return err
			}
			others, err := a.workspaces.CountOtherMembers(ctx, m.WorkspaceID, userID)
			if err != nil {
				return err
			}
			if owners == 0 && others > 0 {
				return apperr.Conflict("This user is the only owner of a shared workspace; make someone else owner first")
			}
		}
		return a.users.Delete(ctx, userID)
	})
	if err != nil {
		return err
	}
	a.tokens.EvictAll()
	return a.sessions.RevokeAll(ctx, userID, "")
}

// ChangeOwnPassword needs the current password. The user's other sessions end.
func (a *Accounts) ChangeOwnPassword(ctx context.Context, userID int64, current, next, keepToken string) error {
	if err := RequireStrongPassword(next); err != nil {
		return err
	}
	hash, err := HashPassword(next)
	if err != nil {
		return err
	}
	err = a.tx.Execute(ctx, func(ctx context.Context) error {
		u, err := a.users.Get(ctx, userID)
		if err != nil && !errors.Is(err, entities.ErrNotFound) {
			return err
		}
		if err != nil || !VerifyPassword(u.PasswordHash.String, current) {
			return apperr.Invalid("The current password is wrong")
		}
		u.PasswordHash = null.StringFrom(hash)
		return a.users.Update(ctx, u)
	})
	if err != nil {
		return err
	}
	return a.sessions.RevokeAll(ctx, userID, keepToken)
}

// Login checks a password sign-in and starts a session, returning its token. The same limit and the
// same answers apply whether or not the account exists: no existence oracle.
func (a *Accounts) Login(ctx context.Context, username, password, address, userAgent string) (string, error) {
	if a.cfg.Mode != config.ModeMulti {
		return "", apperr.Invalid("This server runs in single-user mode: no login needed")
	}
	name := strings.ToLower(strings.TrimSpace(username))
	u, err := a.users.ByUsername(ctx, name)
	if err != nil && !errors.Is(err, entities.ErrNotFound) {
		return "", err
	}
	if !a.throttle.TryAttempt(name, address, time.Now()) {
		return "", apperr.TooManyRequests("Too many failed sign-ins. Try again in 15 minutes.")
	}
	// Always run the hash check, so unknown usernames take as long as wrong passwords.
	if !VerifyPassword(u.PasswordHash.String, password) || u.Disabled {
		return "", apperr.Unauthenticated("Wrong username or password")
	}
	a.throttle.Succeeded(name, address)
	return a.sessions.Create(ctx, u.ID, userAgent)
}

// BootstrapAdmin creates the configured administrator when no account can sign in yet (multi-user
// mode's first start). It returns the new user, or ok false when accounts already exist.
func (a *Accounts) BootstrapAdmin(ctx context.Context) (entities.User, bool, error) {
	n, err := a.users.CountPasswordLogins(ctx)
	if err != nil || n > 0 {
		return entities.User{}, false, err
	}
	m := a.cfg.Multi
	if m.BootstrapAdmin == "" || m.BootstrapPassword == "" {
		return entities.User{}, false, fmt.Errorf("multi-user mode has no accounts yet: set multi.bootstrap_admin and " +
			"multi.bootstrap_password (or WORKBENCH_MULTI_BOOTSTRAP_ADMIN / _PASSWORD) for the first start")
	}
	u, err := a.Create(ctx, NewUser{Username: m.BootstrapAdmin, DisplayName: "Administrator", Password: m.BootstrapPassword, Admin: true})
	return u, err == nil, err
}
