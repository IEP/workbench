package store

import (
	"context"
	"time"

	"github.com/IEP/workbench/internal/domain"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/store/sqlcdb"
)

// MacroNoteRepo implements domain.MacroNoteRepo: notes on macros in SQLite.
type MacroNoteRepo struct{ db *DB }

// NewMacroNoteRepo returns the repository on db.
func NewMacroNoteRepo(db *DB) *MacroNoteRepo { return &MacroNoteRepo{db: db} }

func (r *MacroNoteRepo) List(ctx context.Context, workspaceID int64) ([]entities.MacroNote, error) {
	rows, err := queries.ListMacroNotes(ctx, r.db.conn(ctx), workspaceID)
	return all(rows, err, func(r sqlcdb.MacroNote) entities.MacroNote {
		return entities.MacroNote{
			WorkspaceID: r.WorkspaceID, Macro: r.MacroName, Description: r.Description, UpdatedBy: r.UpdatedBy,
			UpdatedAt: r.UpdatedAt,
		}
	})
}

func (r *MacroNoteRepo) Put(ctx context.Context, n entities.MacroNote) error {
	return queries.PutMacroNote(ctx, r.db.conn(ctx), sqlcdb.PutMacroNoteParams{
		WorkspaceID: n.WorkspaceID, MacroName: n.Macro, Description: n.Description, UpdatedBy: n.UpdatedBy,
		UpdatedAt: n.UpdatedAt,
	})
}

func (r *MacroNoteRepo) Delete(ctx context.Context, workspaceID int64, macro string) error {
	return queries.DeleteMacroNote(ctx, r.db.conn(ctx), sqlcdb.DeleteMacroNoteParams{WorkspaceID: workspaceID, MacroName: macro})
}

func (r *MacroNoteRepo) DeleteUnchangedSince(ctx context.Context, workspaceID int64, macro string, since time.Time) error {
	return queries.DeleteMacroNoteUnchangedSince(ctx, r.db.conn(ctx), sqlcdb.DeleteMacroNoteUnchangedSinceParams{
		WorkspaceID: workspaceID, MacroName: macro, UpdatedAt: since,
	})
}

// TableNoteRepo implements domain.TableNoteRepo: notes on tables and columns in SQLite.
type TableNoteRepo struct{ db *DB }

var _ domain.TableNoteRepo = (*TableNoteRepo)(nil)

// NewTableNoteRepo returns the repository on db.
func NewTableNoteRepo(db *DB) *TableNoteRepo { return &TableNoteRepo{db: db} }

func toTableNote(r sqlcdb.TableNote) entities.TableNote {
	return entities.TableNote{
		WorkspaceID: r.WorkspaceID, Table: r.TableName, Column: r.ColumnName, Description: r.Description,
		UpdatedBy: r.UpdatedBy, UpdatedAt: r.UpdatedAt,
	}
}

func (r *TableNoteRepo) List(ctx context.Context, workspaceID int64) ([]entities.TableNote, error) {
	rows, err := queries.ListTableNotes(ctx, r.db.conn(ctx), workspaceID)
	return all(rows, err, toTableNote)
}

func (r *TableNoteRepo) Of(ctx context.Context, workspaceID int64, table string) ([]entities.TableNote, error) {
	rows, err := queries.ListTableNotesOf(ctx, r.db.conn(ctx), sqlcdb.ListTableNotesOfParams{WorkspaceID: workspaceID, TableName: table})
	return all(rows, err, toTableNote)
}

func (r *TableNoteRepo) Put(ctx context.Context, n entities.TableNote) error {
	return queries.PutTableNote(ctx, r.db.conn(ctx), sqlcdb.PutTableNoteParams{
		WorkspaceID: n.WorkspaceID, TableName: n.Table, ColumnName: n.Column, Description: n.Description,
		UpdatedBy: n.UpdatedBy, UpdatedAt: n.UpdatedAt,
	})
}

func (r *TableNoteRepo) Delete(ctx context.Context, workspaceID int64, table, column string) error {
	return queries.DeleteTableNote(ctx, r.db.conn(ctx), sqlcdb.DeleteTableNoteParams{WorkspaceID: workspaceID, TableName: table, ColumnName: column})
}

func (r *TableNoteRepo) DeleteTable(ctx context.Context, workspaceID int64, table string) error {
	return queries.DeleteTableNotes(ctx, r.db.conn(ctx), sqlcdb.DeleteTableNotesParams{WorkspaceID: workspaceID, TableName: table})
}

func (r *TableNoteRepo) Rename(ctx context.Context, workspaceID int64, from, to string) error {
	return queries.RenameTableNotes(ctx, r.db.conn(ctx), sqlcdb.RenameTableNotesParams{WorkspaceID: workspaceID, OldName: from, NewName: to})
}
