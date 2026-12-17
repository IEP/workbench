package store

import (
	"context"
	"encoding/json"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/domain"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/store/sqlcdb"
)

// ReferenceRepo implements domain.ReferenceRepo: reference tables and their edits in SQLite.
type ReferenceRepo struct{ db *DB }

var _ domain.ReferenceRepo = (*ReferenceRepo)(nil)

// NewReferenceRepo returns the repository on db.
func NewReferenceRepo(db *DB) *ReferenceRepo { return &ReferenceRepo{db: db} }

func toReferenceTable(r sqlcdb.ReferenceTable) entities.ReferenceTable {
	return entities.ReferenceTable{ID: r.ID, WorkspaceID: r.WorkspaceID, Table: r.TableName, CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt}
}

func (r *ReferenceRepo) ByTable(ctx context.Context, workspaceID int64, table string) (entities.ReferenceTable, error) {
	row, err := queries.GetReferenceTable(ctx, r.db.conn(ctx), sqlcdb.GetReferenceTableParams{WorkspaceID: workspaceID, TableName: table})
	return one(row, err, toReferenceTable)
}

func (r *ReferenceRepo) List(ctx context.Context, workspaceID int64) ([]entities.ReferenceTable, error) {
	rows, err := queries.ListReferenceTables(ctx, r.db.conn(ctx), workspaceID)
	return all(rows, err, toReferenceTable)
}

func (r *ReferenceRepo) Create(ctx context.Context, t entities.ReferenceTable) (int64, error) {
	return queries.CreateReferenceTable(ctx, r.db.conn(ctx), sqlcdb.CreateReferenceTableParams{
		WorkspaceID: t.WorkspaceID, TableName: t.Table, CreatedBy: t.CreatedBy, CreatedAt: t.CreatedAt,
	})
}

func (r *ReferenceRepo) Delete(ctx context.Context, workspaceID int64, table string) error {
	return queries.DeleteReferenceTable(ctx, r.db.conn(ctx), sqlcdb.DeleteReferenceTableParams{WorkspaceID: workspaceID, TableName: table})
}

func (r *ReferenceRepo) AddEdit(ctx context.Context, e entities.ReferenceEdit) (int64, error) {
	row := null.String{}
	if e.Row != nil {
		b, err := json.Marshal(e.Row)
		if err != nil {
			return 0, err
		}
		row = null.StringFrom(string(b))
	}
	return queries.AddReferenceEdit(ctx, r.db.conn(ctx), sqlcdb.AddReferenceEditParams{
		ReferenceID: e.ReferenceID, Kind: string(e.Kind), RowKey: e.RowKey, ColumnName: e.Column, OldValue: e.Old,
		NewValue: e.New, RowValues: row, Reverts: e.Reverts, EditedBy: e.EditedBy, EditedAt: e.EditedAt,
	})
}

func toReferenceEdit(r sqlcdb.ReferenceEdit) entities.ReferenceEdit {
	e := entities.ReferenceEdit{
		ID: r.ID, ReferenceID: r.ReferenceID, Kind: entities.ReferenceEditKind(r.Kind), RowKey: r.RowKey, Column: r.ColumnName,
		Old: r.OldValue, New: r.NewValue, Reverts: r.Reverts, EditedBy: r.EditedBy, EditedAt: r.EditedAt,
	}
	if r.RowValues.Valid {
		// Written by AddEdit; unreadable only if edited by hand, and then shown without the row.
		_ = json.Unmarshal([]byte(r.RowValues.String), &e.Row)
	}
	return e
}

func (r *ReferenceRepo) Edits(ctx context.Context, referenceID int64, limit int) ([]entities.ReferenceEdit, error) {
	rows, err := queries.ListReferenceEdits(ctx, r.db.conn(ctx), sqlcdb.ListReferenceEditsParams{ReferenceID: referenceID, Limit: int64(limit)})
	return all(rows, err, toReferenceEdit)
}

func (r *ReferenceRepo) Edit(ctx context.Context, referenceID, id int64) (entities.ReferenceEdit, error) {
	row, err := queries.GetReferenceEdit(ctx, r.db.conn(ctx), sqlcdb.GetReferenceEditParams{ReferenceID: referenceID, ID: id})
	return one(row, err, toReferenceEdit)
}
