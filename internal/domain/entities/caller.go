package entities

// Caller is who is calling and within which limits. A browser session or single-user mode has no
// limits; a token caps the role it may act with (read → viewer, write → editor, admin → owner) and
// may be bound to one workspace.
type Caller struct {
	UserID   int64
	Username string
	Admin    bool
	// Highest workspace role usable; zero for no cap.
	RoleCap Role
	// The only workspace usable; zero for every workspace of the user.
	WorkspaceID int64
	// API tokens can't manage tokens or passwords.
	ViaToken bool
	// Where changes come from: ViaUI or ViaCLI.
	Via string
}

// Effective is the role this caller may use where its membership role is membership: the lower of
// the membership and the token's cap.
func (c Caller) Effective(membership Role) Role {
	if c.RoleCap == 0 || !membership.AtLeast(c.RoleCap) {
		return membership
	}
	return c.RoleCap
}

// CanAdminister reports whether the caller may administer the site: an admin user and, through a
// token, admin scope not bound to one workspace.
func (c Caller) CanAdminister() bool {
	return c.Admin && (c.RoleCap == 0 || (c.RoleCap == RoleOwner && c.WorkspaceID == 0))
}

// MayUse says whether a token binding allows the workspace.
func (c Caller) MayUse(workspaceID int64) bool {
	return c.WorkspaceID == 0 || c.WorkspaceID == workspaceID
}
