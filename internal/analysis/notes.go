package analysis

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/apperr"
	"github.com/IEP/workbench/internal/domain/entities"
)

// maxNoteChars caps a note: a caveat or a unit, not a document.
const maxNoteChars = 2000

// SetNote sets the note on a table (column "") or one of its columns, or deletes it when description
// is blank. The table and column must exist. Returns the table as Describe has it, notes included.
func (c *Catalog) SetNote(ctx context.Context, access entities.WorkspaceAccess, table, column, description string) (Table, error) {
	if err := requireEditor(access); err != nil {
		return Table{}, err
	}
	description = strings.TrimSpace(description)
	if n := utf8.RuneCountInString(description); n > maxNoteChars {
		return Table{}, apperr.Invalid("A note can have at most %d characters (this one has %d)", maxNoteChars, n)
	}
	t, err := c.Describe(ctx, access, table)
	if err != nil {
		return Table{}, err
	}
	column = strings.TrimSpace(column)
	if column != "" {
		i := -1
		for j, col := range t.Columns {
			if strings.EqualFold(col.Name, column) {
				i = j
			}
		}
		if i < 0 {
			return Table{}, apperr.NotFound("'%s' has no column named '%s'", t.Name, column)
		}
		column = t.Columns[i].Name
	}
	if description == "" {
		err = c.notes.Delete(ctx, access.WorkspaceID(), t.Name, column)
	} else {
		err = c.notes.Put(ctx, entities.TableNote{
			WorkspaceID: access.WorkspaceID(), Table: t.Name, Column: column, Description: description,
			UpdatedBy: null.NewInt(access.UserID, access.UserID != 0), UpdatedAt: entities.Now(),
		})
	}
	if err != nil {
		return Table{}, err
	}
	return c.Describe(ctx, access, t.Name)
}
