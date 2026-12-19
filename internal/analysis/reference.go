package analysis

import (
	"context"
	"errors"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain/entities"
)

// RequireNotReference refuses (conflict) to rebuild table from its source while it is a reference table:
// the rebuild would replace its rows and silently drop the edits made since.
func (c *Catalog) RequireNotReference(ctx context.Context, workspaceID int64, table string) error {
	_, err := c.refs.ByTable(ctx, workspaceID, table)
	if errors.Is(err, entities.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return apperr.Conflict("'%s' is an editable reference table: replacing or refreshing it would lose its edits. Stop editing it first (workbench tables editable %s --off).", table, table)
}

// IsReference reports whether table is edited cell by cell.
func (c *Catalog) IsReference(ctx context.Context, workspaceID int64, table string) (bool, error) {
	_, err := c.refs.ByTable(ctx, workspaceID, table)
	if errors.Is(err, entities.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// RequireNotReference is Catalog.RequireNotReference, for the refresher.
func (s *Service) RequireNotReference(ctx context.Context, workspaceID int64, table string) error {
	return s.catalog.RequireNotReference(ctx, workspaceID, table)
}
