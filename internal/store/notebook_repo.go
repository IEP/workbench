package store

import (
	"context"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/domain"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/store/sqlcdb"
)

// FolderRepo implements domain.FolderRepo: folders in SQLite.
type FolderRepo struct{ db *DB }

var _ domain.FolderRepo = (*FolderRepo)(nil)

// NewFolderRepo returns the repository on db.
func NewFolderRepo(db *DB) *FolderRepo { return &FolderRepo{db: db} }

func toFolder(r sqlcdb.Folder) entities.Folder {
	return entities.Folder{
		ID: r.ID, WorkspaceID: r.WorkspaceID, ParentID: r.ParentID, Name: r.Name, CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt,
		UpdatedAt: r.UpdatedAt,
	}
}

func (r *FolderRepo) Get(ctx context.Context, workspaceID, id int64) (entities.Folder, error) {
	row, err := queries.GetFolder(ctx, r.db.conn(ctx), sqlcdb.GetFolderParams{WorkspaceID: workspaceID, ID: id})
	return one(row, err, toFolder)
}

func (r *FolderRepo) List(ctx context.Context, workspaceID int64) ([]entities.Folder, error) {
	rows, err := queries.ListFolders(ctx, r.db.conn(ctx), workspaceID)
	return all(rows, err, toFolder)
}

func (r *FolderRepo) SiblingNameExists(ctx context.Context, workspaceID int64, parentID null.Int, name string, excludeID int64) (bool, error) {
	n, err := queries.CountSiblingFoldersWithName(ctx, r.db.conn(ctx), sqlcdb.CountSiblingFoldersWithNameParams{
		WorkspaceID: workspaceID, ParentID: parentID, Name: name, ExcludeID: excludeID,
	})
	return n > 0, err
}

func (r *FolderRepo) ReparentChildren(ctx context.Context, workspaceID, from int64, to null.Int) error {
	return queries.ReparentFolders(ctx, r.db.conn(ctx), sqlcdb.ReparentFoldersParams{ToParent: to, WorkspaceID: workspaceID, FromParent: null.IntFrom(from)})
}

func (r *FolderRepo) Create(ctx context.Context, f entities.Folder) (int64, error) {
	return queries.CreateFolder(ctx, r.db.conn(ctx), sqlcdb.CreateFolderParams{
		WorkspaceID: f.WorkspaceID, ParentID: f.ParentID, Name: f.Name, CreatedBy: f.CreatedBy, CreatedAt: f.CreatedAt, UpdatedAt: f.UpdatedAt,
	})
}

func (r *FolderRepo) Update(ctx context.Context, f entities.Folder) error {
	return queries.UpdateFolder(ctx, r.db.conn(ctx), sqlcdb.UpdateFolderParams{ParentID: f.ParentID, Name: f.Name, UpdatedAt: f.UpdatedAt, ID: f.ID})
}

func (r *FolderRepo) Delete(ctx context.Context, workspaceID, id int64) error {
	return queries.DeleteFolder(ctx, r.db.conn(ctx), sqlcdb.DeleteFolderParams{WorkspaceID: workspaceID, ID: id})
}

// NotebookRepo implements domain.NotebookRepo: notebooks in SQLite.
type NotebookRepo struct{ db *DB }

var _ domain.NotebookRepo = (*NotebookRepo)(nil)

// NewNotebookRepo returns the repository on db.
func NewNotebookRepo(db *DB) *NotebookRepo { return &NotebookRepo{db: db} }

func toNotebook(r sqlcdb.Notebook) entities.Notebook {
	return entities.Notebook{
		ID: r.ID, WorkspaceID: r.WorkspaceID, FolderID: r.FolderID, Title: r.Title, Params: decodeStringMap(r.Params),
		CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func (r *NotebookRepo) Get(ctx context.Context, workspaceID, id int64) (entities.Notebook, error) {
	row, err := queries.GetNotebook(ctx, r.db.conn(ctx), sqlcdb.GetNotebookParams{WorkspaceID: workspaceID, ID: id})
	return one(row, err, toNotebook)
}

func (r *NotebookRepo) List(ctx context.Context, workspaceID int64) ([]entities.Notebook, error) {
	rows, err := queries.ListNotebooks(ctx, r.db.conn(ctx), workspaceID)
	return all(rows, err, toNotebook)
}

func (r *NotebookRepo) Create(ctx context.Context, n entities.Notebook) (int64, error) {
	return queries.CreateNotebook(ctx, r.db.conn(ctx), sqlcdb.CreateNotebookParams{
		WorkspaceID: n.WorkspaceID, FolderID: n.FolderID, Title: n.Title, Params: encodeStringMap(n.Params),
		CreatedBy: n.CreatedBy, CreatedAt: n.CreatedAt, UpdatedAt: n.UpdatedAt,
	})
}

func (r *NotebookRepo) Update(ctx context.Context, n entities.Notebook) error {
	return queries.UpdateNotebook(ctx, r.db.conn(ctx), sqlcdb.UpdateNotebookParams{
		FolderID: n.FolderID, Title: n.Title, Params: encodeStringMap(n.Params), UpdatedAt: n.UpdatedAt, ID: n.ID,
	})
}

func (r *NotebookRepo) Touch(ctx context.Context, id int64, at time.Time) error {
	return queries.TouchNotebook(ctx, r.db.conn(ctx), sqlcdb.TouchNotebookParams{UpdatedAt: at, ID: id})
}

func (r *NotebookRepo) Refile(ctx context.Context, workspaceID, from int64, to null.Int) error {
	return queries.ReparentNotebooks(ctx, r.db.conn(ctx), sqlcdb.ReparentNotebooksParams{ToFolder: to, WorkspaceID: workspaceID, FromFolder: null.IntFrom(from)})
}

func (r *NotebookRepo) Delete(ctx context.Context, workspaceID, id int64) error {
	return queries.DeleteNotebook(ctx, r.db.conn(ctx), sqlcdb.DeleteNotebookParams{WorkspaceID: workspaceID, ID: id})
}

// CellRepo implements domain.CellRepo: cells in SQLite.
type CellRepo struct{ db *DB }

var _ domain.CellRepo = (*CellRepo)(nil)

// NewCellRepo returns the repository on db.
func NewCellRepo(db *DB) *CellRepo { return &CellRepo{db: db} }

func toCell(r sqlcdb.Cell) entities.Cell {
	return entities.Cell{
		ID: r.ID, NotebookID: r.NotebookID, Position: int(r.Position), Kind: entities.CellKind(r.Kind), Name: r.Name,
		Key: r.Key, Content: r.Content, Config: decodeObject(r.Config), AnalysisID: r.AnalysisID, CreatedAt: r.CreatedAt,
		UpdatedAt: r.UpdatedAt,
	}
}

func (r *CellRepo) Get(ctx context.Context, notebookID, id int64) (entities.Cell, error) {
	row, err := queries.GetCell(ctx, r.db.conn(ctx), sqlcdb.GetCellParams{NotebookID: notebookID, ID: id})
	return one(row, err, toCell)
}

func (r *CellRepo) List(ctx context.Context, notebookID int64) ([]entities.Cell, error) {
	rows, err := queries.ListCells(ctx, r.db.conn(ctx), notebookID)
	return all(rows, err, toCell)
}

func (r *CellRepo) Create(ctx context.Context, c entities.Cell) (int64, error) {
	return queries.CreateCell(ctx, r.db.conn(ctx), sqlcdb.CreateCellParams{
		NotebookID: c.NotebookID, Position: int64(c.Position), Kind: string(c.Kind), Name: c.Name, Key: c.Key, Content: c.Content,
		Config: encodeObject(c.Config), AnalysisID: c.AnalysisID, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt,
	})
}

func (r *CellRepo) Update(ctx context.Context, c entities.Cell) error {
	return queries.UpdateCell(ctx, r.db.conn(ctx), sqlcdb.UpdateCellParams{
		Position: int64(c.Position), Kind: string(c.Kind), Name: c.Name, Key: c.Key, Content: c.Content,
		Config: encodeObject(c.Config), AnalysisID: c.AnalysisID, UpdatedAt: c.UpdatedAt, ID: c.ID,
	})
}

func (r *CellRepo) SetPosition(ctx context.Context, id int64, position int) error {
	return queries.SetCellPosition(ctx, r.db.conn(ctx), sqlcdb.SetCellPositionParams{Position: int64(position), ID: id})
}

func (r *CellRepo) Delete(ctx context.Context, id int64) error {
	return queries.DeleteCell(ctx, r.db.conn(ctx), id)
}

func (r *CellRepo) ByAnalysis(ctx context.Context, analysisID int64) ([]entities.Cell, error) {
	rows, err := queries.ListCellsByAnalysis(ctx, r.db.conn(ctx), null.IntFrom(analysisID))
	return all(rows, err, toCell)
}

func (r *CellRepo) SQLInWorkspace(ctx context.Context, workspaceID int64) ([]entities.NotebookSQL, error) {
	rows, err := queries.ListWorkspaceSQLCells(ctx, r.db.conn(ctx), workspaceID)
	return all(rows, err, func(r sqlcdb.ListWorkspaceSQLCellsRow) entities.NotebookSQL {
		return entities.NotebookSQL{Notebook: r.NotebookTitle, SQL: r.Content}
	})
}

func (r *CellRepo) InWorkspace(ctx context.Context, workspaceID, id int64) (entities.Cell, error) {
	row, err := queries.GetCellInWorkspace(ctx, r.db.conn(ctx), sqlcdb.GetCellInWorkspaceParams{ID: id, WorkspaceID: workspaceID})
	return one(row, err, toCell)
}

func (r *CellRepo) SetAnalysis(ctx context.Context, id int64, analysisID null.Int) error {
	return queries.SetCellAnalysis(ctx, r.db.conn(ctx), sqlcdb.SetCellAnalysisParams{AnalysisID: analysisID, ID: id})
}

func (r *CellRepo) ClearAnalysis(ctx context.Context, analysisID int64) error {
	return queries.ClearCellAnalysis(ctx, r.db.conn(ctx), null.IntFrom(analysisID))
}

// RevisionRepo implements domain.RevisionRepo: cell revisions in SQLite.
type RevisionRepo struct{ db *DB }

var _ domain.RevisionRepo = (*RevisionRepo)(nil)

// NewRevisionRepo returns the repository on db.
func NewRevisionRepo(db *DB) *RevisionRepo { return &RevisionRepo{db: db} }

func toRevision(r sqlcdb.CellRevision) entities.CellRevision {
	return entities.CellRevision{
		ID: r.ID, NotebookID: r.NotebookID, CellID: r.CellID, Action: entities.RevisionAction(r.Action),
		Kind: entities.CellKind(r.Kind), Position: int(r.Position), Name: r.Name, Key: r.Key, Content: r.Content,
		Config: decodeObject(r.Config), Via: r.Via, CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt,
	}
}

func (r *RevisionRepo) Create(ctx context.Context, v entities.CellRevision) (int64, error) {
	return queries.CreateRevision(ctx, r.db.conn(ctx), sqlcdb.CreateRevisionParams{
		NotebookID: v.NotebookID, CellID: v.CellID, Action: string(v.Action), Kind: string(v.Kind),
		Position: int64(v.Position), Name: v.Name, Key: v.Key, Content: v.Content, Config: encodeObject(v.Config), Via: v.Via,
		CreatedBy: v.CreatedBy, CreatedAt: v.CreatedAt,
	})
}

func (r *RevisionRepo) Get(ctx context.Context, notebookID, id int64) (entities.CellRevision, error) {
	row, err := queries.GetRevision(ctx, r.db.conn(ctx), sqlcdb.GetRevisionParams{NotebookID: notebookID, ID: id})
	return one(row, err, toRevision)
}

func (r *RevisionRepo) Latest(ctx context.Context, cellID int64) (entities.CellRevision, error) {
	row, err := queries.LatestRevision(ctx, r.db.conn(ctx), cellID)
	return one(row, err, toRevision)
}

func (r *RevisionRepo) List(ctx context.Context, notebookID int64, limit int) ([]entities.CellRevision, error) {
	rows, err := queries.ListRevisions(ctx, r.db.conn(ctx), sqlcdb.ListRevisionsParams{NotebookID: notebookID, Limit: int64(limit)})
	return all(rows, err, toRevision)
}

func (r *RevisionRepo) Prune(ctx context.Context, notebookID int64, keep int) error {
	return queries.PruneRevisions(ctx, r.db.conn(ctx), sqlcdb.PruneRevisionsParams{NotebookID: notebookID, Keep: int64(keep)})
}
