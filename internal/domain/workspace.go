package domain

import (
	"context"

	"github.com/IEP/workbench/internal/domain/entities"
)

// WorkspaceRepo stores workspaces and who belongs to them.
type WorkspaceRepo interface {
	Get(ctx context.Context, id int64) (entities.Workspace, error)
	SlugExists(ctx context.Context, slug string) (bool, error)
	// Create stores ws and returns its id.
	Create(ctx context.Context, ws entities.Workspace) (int64, error)
	Update(ctx context.Context, ws entities.Workspace) error
	Delete(ctx context.Context, id int64) error

	Membership(ctx context.Context, workspaceID, userID int64) (entities.Membership, error)
	MembershipsOfUser(ctx context.Context, userID int64) ([]entities.Membership, error)
	Members(ctx context.Context, workspaceID int64) ([]entities.Member, error)
	PutMembership(ctx context.Context, m entities.Membership) error
	DeleteMembership(ctx context.Context, workspaceID, userID int64) error
	// Owners of the workspace other than excludeUserID.
	CountOtherOwners(ctx context.Context, workspaceID, excludeUserID int64) (int64, error)
	// Members of the workspace other than excludeUserID.
	CountOtherMembers(ctx context.Context, workspaceID, excludeUserID int64) (int64, error)
}
