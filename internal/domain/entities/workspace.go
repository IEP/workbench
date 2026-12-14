package entities

import "time"

// Workspace is an isolated set of tables, notebooks and analyses with its own members.
type Workspace struct {
	ID        int64
	Slug      string
	Name      string
	CreatedAt time.Time
}

// Membership is a user's role in a workspace.
type Membership struct {
	WorkspaceID int64
	UserID      int64
	Role        Role
}

// Member is a membership with its user's names.
type Member struct {
	UserID      int64
	Username    string
	DisplayName string
	Role        Role
}

// WorkspaceAccess is proof that the caller may act on a workspace with (at least) Role.
type WorkspaceAccess struct {
	Workspace Workspace
	UserID    int64
	Role      Role
	// Via says where a change comes from ("ui" or "cli"); it decides how edits enter the history.
	Via string
}

// WorkspaceID is the id of the workspace the access is for.
func (a WorkspaceAccess) WorkspaceID() int64 { return a.Workspace.ID }
