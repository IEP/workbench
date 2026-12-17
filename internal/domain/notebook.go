package domain

import (
	"context"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/domain/entities"
)

// FolderRepo stores the folder tree notebooks are filed in.
type FolderRepo interface {
	Get(ctx context.Context, workspaceID, id int64) (entities.Folder, error)
	List(ctx context.Context, workspaceID int64) ([]entities.Folder, error)
	// Whether a sibling (same parent; null: top level) other than excludeID has the name, ignoring case.
	SiblingNameExists(ctx context.Context, workspaceID int64, parentID null.Int, name string, excludeID int64) (bool, error)
	// Moves every child folder of from under to (null: top level).
	ReparentChildren(ctx context.Context, workspaceID, from int64, to null.Int) error
	Create(ctx context.Context, f entities.Folder) (int64, error)
	Update(ctx context.Context, f entities.Folder) error
	Delete(ctx context.Context, workspaceID, id int64) error
}

// NotebookRepo stores notebooks (their cells are in CellRepo).
type NotebookRepo interface {
	Get(ctx context.Context, workspaceID, id int64) (entities.Notebook, error)
	// Most recently changed first.
	List(ctx context.Context, workspaceID int64) ([]entities.Notebook, error)
	Create(ctx context.Context, n entities.Notebook) (int64, error)
	Update(ctx context.Context, n entities.Notebook) error
	Touch(ctx context.Context, id int64, at time.Time) error
	// Moves every notebook in folder from into to (null: top level).
	Refile(ctx context.Context, workspaceID, from int64, to null.Int) error
	Delete(ctx context.Context, workspaceID, id int64) error
}

// CellRepo stores the cells of notebooks.
type CellRepo interface {
	Get(ctx context.Context, notebookID, id int64) (entities.Cell, error)
	// By position.
	List(ctx context.Context, notebookID int64) ([]entities.Cell, error)
	Create(ctx context.Context, c entities.Cell) (int64, error)
	Update(ctx context.Context, c entities.Cell) error
	SetPosition(ctx context.Context, id int64, position int) error
	Delete(ctx context.Context, id int64) error
	// Cells linked to an analysis (to clear the link or find the notebook).
	ByAnalysis(ctx context.Context, analysisID int64) ([]entities.Cell, error)
	// Unlinks every cell from the analysis.
	ClearAnalysis(ctx context.Context, analysisID int64) error
	// A cell of any notebook of the workspace.
	InWorkspace(ctx context.Context, workspaceID, id int64) (entities.Cell, error)
	// Links the cell to an analysis (null: unlinks it).
	SetAnalysis(ctx context.Context, id int64, analysisID null.Int) error
	// The SQL of every non-empty SQL cell of the workspace's notebooks, by notebook title.
	SQLInWorkspace(ctx context.Context, workspaceID int64) ([]entities.NotebookSQL, error)
}

// RevisionRepo stores the history of cells: their state before each change.
type RevisionRepo interface {
	Create(ctx context.Context, r entities.CellRevision) (int64, error)
	Get(ctx context.Context, notebookID, id int64) (entities.CellRevision, error)
	// The newest revision of a cell, if any.
	Latest(ctx context.Context, cellID int64) (entities.CellRevision, error)
	// Newest first.
	List(ctx context.Context, notebookID int64, limit int) ([]entities.CellRevision, error)
	// Keeps the newest keep revisions of the notebook.
	Prune(ctx context.Context, notebookID int64, keep int) error
}
