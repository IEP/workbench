package workspace

import (
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/duck"
)

// SQLAccess is what a caller's SQL may do in the workspace's database: viewers only read (and what
// they run is rolled back), everyone else may change its tables.
func SQLAccess(access entities.WorkspaceAccess) duck.Access {
	if access.Role == entities.RoleViewer {
		return duck.ReadOnly
	}
	return duck.ReadWrite
}
