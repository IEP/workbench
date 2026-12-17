// Package workspace holds workspaces, their members and roles, and what each role may do with the
// workspace's database.
package workspace

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
	"github.com/IEP/workbench/internal/tx"
)

// storage is where a workspace's data lives (*duck.Engine): its database is created on first use and
// removed with the workspace.
type storage interface {
	Remove(workspaceID int64) error
	Usage(ctx context.Context, workspaceID int64) (duck.Usage, error)
}

// Service manages workspaces and their members, and decides what a caller may do in a workspace.
type Service struct {
	tx         tx.Runner
	workspaces domain.WorkspaceRepo
	users      domain.UserRepo
	storage    storage
	log        *slog.Logger
}

// NewService is the workspace service; a deleted workspace's database goes with it.
func NewService(tx tx.Runner, workspaces domain.WorkspaceRepo, users domain.UserRepo, engine *duck.Engine, log *slog.Logger) *Service {
	return newService(tx, workspaces, users, engine, log)
}

func newService(tx tx.Runner, workspaces domain.WorkspaceRepo, users domain.UserRepo, st storage, log *slog.Logger) *Service {
	return &Service{tx: tx, workspaces: workspaces, users: users, storage: st, log: log}
}

// Usage is what the caller's workspace takes on disk, and the memory its database holds now. Any
// member may see it.
func (s *Service) Usage(ctx context.Context, access entities.WorkspaceAccess) (duck.Usage, error) {
	return s.storage.Usage(ctx, access.WorkspaceID())
}

// WithRole is a workspace and the role the caller may act with there.
type WithRole struct {
	Workspace entities.Workspace
	Role      entities.Role
}

// ListFor is the caller's workspaces, with the role they may act with (a token's scope caps it).
func (s *Service) ListFor(ctx context.Context, caller entities.Caller) ([]WithRole, error) {
	ms, err := s.workspaces.MembershipsOfUser(ctx, caller.UserID)
	if err != nil {
		return nil, err
	}
	out := make([]WithRole, 0, len(ms))
	for _, m := range ms {
		if !caller.MayUse(m.WorkspaceID) {
			continue
		}
		ws, err := s.workspaces.Get(ctx, m.WorkspaceID)
		if err != nil {
			return nil, err
		}
		out = append(out, WithRole{Workspace: ws, Role: caller.Effective(m.Role)})
	}
	return out, nil
}

// Require resolves a workspace and checks the caller may act in it with at least minimum: the
// membership role, capped by a token's scope. Non-members (and tokens bound elsewhere) get not found,
// so ids don't leak.
func (s *Service) Require(ctx context.Context, workspaceID int64, caller entities.Caller, minimum entities.Role) (entities.WorkspaceAccess, error) {
	notFound := apperr.NotFound("Workspace not found")
	if !caller.MayUse(workspaceID) {
		return entities.WorkspaceAccess{}, notFound
	}
	ws, err := s.workspaces.Get(ctx, workspaceID)
	if err != nil {
		return entities.WorkspaceAccess{}, orNotFound(err, notFound)
	}
	m, err := s.workspaces.Membership(ctx, workspaceID, caller.UserID)
	if err != nil {
		return entities.WorkspaceAccess{}, orNotFound(err, notFound)
	}
	role := caller.Effective(m.Role)
	if !role.AtLeast(minimum) {
		if caller.ViaToken && m.Role.AtLeast(minimum) {
			return entities.WorkspaceAccess{}, apperr.Forbidden("This token's scope doesn't allow that (requires %s)", minimum)
		}
		return entities.WorkspaceAccess{}, apperr.Forbidden("Requires role %s in this workspace", minimum)
	}
	via := caller.Via
	if via == "" {
		via = entities.ViaUI
	}
	return entities.WorkspaceAccess{Workspace: ws, UserID: caller.UserID, Role: role, Via: via}, nil
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// CreateFor creates a workspace owned by userID. Any signed-in user may create one.
func (s *Service) CreateFor(ctx context.Context, userID int64, name string) (entities.Workspace, error) {
	n, err := workspaceName(name)
	if err != nil {
		return entities.Workspace{}, err
	}
	base := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(n), "-"), "-")
	if base == "" {
		base = "workspace"
	}
	return s.create(ctx, n, base, userID)
}

// create makes a workspace in two steps:
//
//  1. reserve: store the row and commit. The id is now never reused (the table is AUTOINCREMENT, and
//     the reservation is committed, so a later rollback can't hand it out again). Its database lives
//     in a directory named after the id, so a reused id could adopt another workspace's data. Without
//     members, the workspace is invisible.
//  2. publish: add the owner, which makes it visible.
//
// The database itself is created on first use. When step 2 fails, the row is removed again. create
// commits on its own, so it must not be called inside a transaction.
func (s *Service) create(ctx context.Context, name, baseSlug string, ownerID int64) (entities.Workspace, error) {
	var ws entities.Workspace
	err := s.tx.Execute(ctx, func(ctx context.Context) error {
		slug, err := s.freeSlug(ctx, baseSlug)
		if err != nil {
			return err
		}
		ws = entities.Workspace{Slug: slug, Name: name, CreatedAt: entities.Now()}
		ws.ID, err = s.workspaces.Create(ctx, ws)
		return err
	})
	if err != nil {
		return entities.Workspace{}, err
	}
	err = s.workspaces.PutMembership(ctx, entities.Membership{WorkspaceID: ws.ID, UserID: ownerID, Role: entities.RoleOwner})
	if err != nil {
		s.discard(ctx, ws)
		return entities.Workspace{}, err
	}
	return ws, nil
}

// freeSlug is base, or base-2, base-3… whichever no workspace has yet.
func (s *Service) freeSlug(ctx context.Context, base string) (string, error) {
	slug := base
	for k := 2; ; k++ {
		taken, err := s.workspaces.SlugExists(ctx, slug)
		if err != nil || !taken {
			return slug, err
		}
		slug = fmt.Sprintf("%s-%d", base, k)
	}
}

// discard removes a reserved workspace whose creation failed: its database (if anything opened it),
// then its row. Its id is never given to another workspace, so this is safe whenever it runs. Best
// effort: the caller already has an error to report, and a leftover member-less row is invisible.
func (s *Service) discard(ctx context.Context, ws entities.Workspace) {
	ctx = context.WithoutCancel(ctx)
	if err := s.storage.Remove(ws.ID); err != nil {
		s.log.Warn("remove the database of a workspace that wasn't created", "workspace", ws.ID, "err", err)
		return // keep the row: it names what's left on disk
	}
	if err := s.workspaces.Delete(ctx, ws.ID); err != nil {
		s.log.Warn("remove a workspace that wasn't created", "workspace", ws.ID, "err", err)
	}
}

// Rename renames the workspace; its slug and data stay.
func (s *Service) Rename(ctx context.Context, access entities.WorkspaceAccess, name string) (entities.Workspace, error) {
	n, err := workspaceName(name)
	if err != nil {
		return entities.Workspace{}, err
	}
	ws := access.Workspace
	ws.Name = n
	return ws, s.workspaces.Update(ctx, ws)
}

// Delete removes the workspace with everything in it: tables, analyses, notebooks, connections.
func (s *Service) Delete(ctx context.Context, access entities.WorkspaceAccess) error {
	if err := s.storage.Remove(access.WorkspaceID()); err != nil {
		return fmt.Errorf("remove the workspace's database: %w", err)
	}
	return s.workspaces.Delete(ctx, access.WorkspaceID())
}

// Members are sorted owners first, then by username.
func (s *Service) Members(ctx context.Context, access entities.WorkspaceAccess) ([]entities.Member, error) {
	ms, err := s.workspaces.Members(ctx, access.WorkspaceID())
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(ms, func(a, b entities.Member) int {
		return cmp.Or(cmp.Compare(b.Role, a.Role), strings.Compare(a.Username, b.Username))
	})
	return ms, nil
}

// AddMember gives an existing account a role in the workspace.
func (s *Service) AddMember(ctx context.Context, access entities.WorkspaceAccess, username string, role entities.Role) (entities.Member, error) {
	if role == 0 {
		return entities.Member{}, apperr.Invalid("role is required")
	}
	var out entities.Member
	err := s.tx.Execute(ctx, func(ctx context.Context) error {
		u, err := s.users.ByUsername(ctx, strings.ToLower(strings.TrimSpace(username)))
		if err != nil {
			return orNotFound(err, apperr.NotFound("No user named '%s'", username))
		}
		if _, err := s.workspaces.Membership(ctx, access.WorkspaceID(), u.ID); err == nil {
			return apperr.Conflict("%s is already a member", u.Username)
		} else if !errors.Is(err, entities.ErrNotFound) {
			return err
		}
		out = entities.Member{UserID: u.ID, Username: u.Username, DisplayName: u.DisplayName, Role: role}
		return s.workspaces.PutMembership(ctx, entities.Membership{WorkspaceID: access.WorkspaceID(), UserID: u.ID, Role: role})
	})
	return out, err
}

// SetRole changes a member's role. The last owner can't be demoted.
func (s *Service) SetRole(ctx context.Context, access entities.WorkspaceAccess, userID int64, role entities.Role) (entities.Member, error) {
	if role == 0 {
		return entities.Member{}, apperr.Invalid("role is required")
	}
	var out entities.Member
	err := s.tx.Execute(ctx, func(ctx context.Context) error {
		m, err := s.workspaces.Membership(ctx, access.WorkspaceID(), userID)
		if err != nil {
			return orNotFound(err, apperr.NotFound("Not a member"))
		}
		if m.Role == entities.RoleOwner && role != entities.RoleOwner {
			if err := s.requireAnotherOwner(ctx, access.WorkspaceID(), userID); err != nil {
				return err
			}
		}
		u, err := s.users.Get(ctx, userID)
		if err != nil {
			return err
		}
		m.Role = role
		out = entities.Member{UserID: u.ID, Username: u.Username, DisplayName: u.DisplayName, Role: role}
		return s.workspaces.PutMembership(ctx, m)
	})
	return out, err
}

// RemoveMember takes a member out of the workspace. Owners remove anyone; every member may remove
// themselves (leave). The last owner can't go.
func (s *Service) RemoveMember(ctx context.Context, access entities.WorkspaceAccess, userID int64) error {
	if access.Role != entities.RoleOwner && access.UserID != userID {
		return apperr.Forbidden("Only owners can remove other members")
	}
	return s.tx.Execute(ctx, func(ctx context.Context) error {
		m, err := s.workspaces.Membership(ctx, access.WorkspaceID(), userID)
		if err != nil {
			return orNotFound(err, apperr.NotFound("Not a member"))
		}
		if m.Role == entities.RoleOwner {
			if err := s.requireAnotherOwner(ctx, access.WorkspaceID(), userID); err != nil {
				return err
			}
		}
		return s.workspaces.DeleteMembership(ctx, access.WorkspaceID(), userID)
	})
}

func (s *Service) requireAnotherOwner(ctx context.Context, workspaceID, userID int64) error {
	n, err := s.workspaces.CountOtherOwners(ctx, workspaceID, userID)
	if err != nil {
		return err
	}
	if n == 0 {
		return apperr.Invalid("A workspace needs at least one owner: make someone else owner first")
	}
	return nil
}

// EnsureLocalUser makes sure single-user mode's fixed user and its default workspace exist, and
// returns the user. Idempotent. Existing workspaces are provisioned lazily on first use.
func (s *Service) EnsureLocalUser(ctx context.Context, username string) (entities.User, error) {
	var (
		user         entities.User
		hasWorkspace bool
	)
	err := s.tx.Execute(ctx, func(ctx context.Context) error {
		u, err := s.users.ByUsername(ctx, username)
		if errors.Is(err, entities.ErrNotFound) {
			u = entities.User{Username: username, DisplayName: "Local user", Admin: true, CreatedAt: entities.Now()}
			u.ID, err = s.users.Create(ctx, u)
		}
		if err != nil {
			return err
		}
		user = u
		ms, err := s.workspaces.MembershipsOfUser(ctx, u.ID)
		hasWorkspace = len(ms) > 0
		return err
	})
	if err != nil || hasWorkspace {
		return user, err
	}
	if _, err := s.create(ctx, "Default", "default", user.ID); err != nil {
		return entities.User{}, err
	}
	return user, nil
}

func workspaceName(name string) (string, error) {
	n := strings.TrimSpace(name)
	if n == "" || len([]rune(n)) > 80 {
		return "", apperr.Invalid("Give the workspace a name (up to 80 characters)")
	}
	return n, nil
}

// orNotFound replaces a missing row with the caller-facing error.
func orNotFound(err error, nf *apperr.Error) error {
	if errors.Is(err, entities.ErrNotFound) {
		return nf
	}
	return err
}
