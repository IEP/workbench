package store

import (
	"context"

	"github.com/IEP/workbench/internal/domain"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/store/sqlcdb"
)

// WorkspaceRepo implements domain.WorkspaceRepo: workspaces and memberships in SQLite.
type WorkspaceRepo struct{ db *DB }

var _ domain.WorkspaceRepo = (*WorkspaceRepo)(nil)

// NewWorkspaceRepo returns the repository on db.
func NewWorkspaceRepo(db *DB) *WorkspaceRepo { return &WorkspaceRepo{db: db} }

func toWorkspace(r sqlcdb.Workspace) entities.Workspace {
	return entities.Workspace{ID: r.ID, Slug: r.Slug, Name: r.Name, CreatedAt: r.CreatedAt}
}

func toMembership(r sqlcdb.Membership) entities.Membership {
	role, _ := entities.ParseRole(r.Role)
	return entities.Membership{WorkspaceID: r.WorkspaceID, UserID: r.UserID, Role: role}
}

func (r *WorkspaceRepo) Get(ctx context.Context, id int64) (entities.Workspace, error) {
	row, err := r.db.q(ctx).GetWorkspace(ctx, id)
	return one(row, err, toWorkspace)
}

func (r *WorkspaceRepo) SlugExists(ctx context.Context, slug string) (bool, error) {
	n, err := r.db.q(ctx).CountWorkspacesWithSlug(ctx, slug)
	return n > 0, err
}

func (r *WorkspaceRepo) Create(ctx context.Context, ws entities.Workspace) (int64, error) {
	return r.db.q(ctx).CreateWorkspace(ctx, sqlcdb.CreateWorkspaceParams{
		Slug: ws.Slug, Name: ws.Name, CreatedAt: ws.CreatedAt,
	})
}

func (r *WorkspaceRepo) Update(ctx context.Context, ws entities.Workspace) error {
	return r.db.q(ctx).UpdateWorkspace(ctx, sqlcdb.UpdateWorkspaceParams{
		Slug: ws.Slug, Name: ws.Name, ID: ws.ID,
	})
}

func (r *WorkspaceRepo) Delete(ctx context.Context, id int64) error {
	return r.db.q(ctx).DeleteWorkspace(ctx, id)
}

func (r *WorkspaceRepo) Membership(ctx context.Context, workspaceID, userID int64) (entities.Membership, error) {
	row, err := r.db.q(ctx).GetMembership(ctx, sqlcdb.GetMembershipParams{WorkspaceID: workspaceID, UserID: userID})
	return one(row, err, toMembership)
}

func (r *WorkspaceRepo) MembershipsOfUser(ctx context.Context, userID int64) ([]entities.Membership, error) {
	rows, err := r.db.q(ctx).ListMembershipsOfUser(ctx, userID)
	return all(rows, err, toMembership)
}

func (r *WorkspaceRepo) Members(ctx context.Context, workspaceID int64) ([]entities.Member, error) {
	rows, err := r.db.q(ctx).ListMembers(ctx, workspaceID)
	return all(rows, err, func(m sqlcdb.ListMembersRow) entities.Member {
		role, _ := entities.ParseRole(m.Role)
		return entities.Member{UserID: m.UserID, Username: m.Username, DisplayName: m.DisplayName, Role: role}
	})
}

func (r *WorkspaceRepo) PutMembership(ctx context.Context, m entities.Membership) error {
	return r.db.q(ctx).PutMembership(ctx, sqlcdb.PutMembershipParams{
		WorkspaceID: m.WorkspaceID, UserID: m.UserID, Role: m.Role.String(),
	})
}

func (r *WorkspaceRepo) DeleteMembership(ctx context.Context, workspaceID, userID int64) error {
	return r.db.q(ctx).DeleteMembership(ctx, sqlcdb.DeleteMembershipParams{WorkspaceID: workspaceID, UserID: userID})
}

func (r *WorkspaceRepo) CountOtherOwners(ctx context.Context, workspaceID, excludeUserID int64) (int64, error) {
	return r.db.q(ctx).CountOtherOwners(ctx, sqlcdb.CountOtherOwnersParams{WorkspaceID: workspaceID, UserID: excludeUserID})
}

func (r *WorkspaceRepo) CountOtherMembers(ctx context.Context, workspaceID, excludeUserID int64) (int64, error) {
	return r.db.q(ctx).CountOtherMembers(ctx, sqlcdb.CountOtherMembersParams{WorkspaceID: workspaceID, UserID: excludeUserID})
}
