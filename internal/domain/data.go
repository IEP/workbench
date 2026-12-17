package domain

import (
	"context"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/domain/entities"
)

// DataSourceRepo stores what is known about imported tables: origin, refresh definition and schedule.
type DataSourceRepo interface {
	Get(ctx context.Context, workspaceID, id int64) (entities.DataSource, error)
	ByTable(ctx context.Context, workspaceID int64, table string) (entities.DataSource, error)
	List(ctx context.Context, workspaceID int64) ([]entities.DataSource, error)
	Create(ctx context.Context, d entities.DataSource) (int64, error)
	Update(ctx context.Context, d entities.DataSource) error
	Delete(ctx context.Context, id int64) error
	CountUsingConnection(ctx context.Context, connectionID int64) (int64, error)
	// Scheduled lists the sources of every workspace that have a refresh schedule, whether or not a run
	// is due (entities.RefreshSchedule.Due decides that).
	Scheduled(ctx context.Context) ([]entities.DataSource, error)
}

// TableNoteRepo stores notes on workspace tables and columns, by table name (case-insensitive).
type TableNoteRepo interface {
	List(ctx context.Context, workspaceID int64) ([]entities.TableNote, error)
	Of(ctx context.Context, workspaceID int64, table string) ([]entities.TableNote, error)
	// Put adds or replaces the note on n.Table and n.Column.
	Put(ctx context.Context, n entities.TableNote) error
	Delete(ctx context.Context, workspaceID int64, table, column string) error
	// DeleteTable deletes every note on table and its columns.
	DeleteTable(ctx context.Context, workspaceID int64, table string) error
	Rename(ctx context.Context, workspaceID int64, from, to string) error
}

// MacroNoteRepo stores notes on workspace macros, by name (case-insensitive).
type MacroNoteRepo interface {
	List(ctx context.Context, workspaceID int64) ([]entities.MacroNote, error)
	// Put adds or replaces the note on n.Macro.
	Put(ctx context.Context, n entities.MacroNote) error
	Delete(ctx context.Context, workspaceID int64, macro string) error
	// DeleteUnchangedSince deletes the note on macro unless it was saved after since.
	DeleteUnchangedSince(ctx context.Context, workspaceID int64, macro string, since time.Time) error
}

// ImportDraftRepo stores imports in progress, between preview and commit.
type ImportDraftRepo interface {
	Get(ctx context.Context, workspaceID int64, id string) (entities.ImportDraft, error)
	Create(ctx context.Context, d entities.ImportDraft) error
	// Saves the preview options and pushes the expiry out.
	UpdateOptions(ctx context.Context, id string, options []byte, expiresAt time.Time) error
	Delete(ctx context.Context, id string) error
	Expired(ctx context.Context, now time.Time) ([]entities.ImportDraft, error)
}

// ConnectionRepo stores connections' non-secret parameters; secrets never reach it.
type ConnectionRepo interface {
	Get(ctx context.Context, workspaceID, id int64) (entities.Connection, error)
	ByName(ctx context.Context, workspaceID int64, name string) (entities.Connection, error)
	List(ctx context.Context, workspaceID int64) ([]entities.Connection, error)
	Create(ctx context.Context, c entities.Connection) (int64, error)
	Delete(ctx context.Context, id int64) error
}

// AnalysisRepo stores named analyses.
type AnalysisRepo interface {
	Get(ctx context.Context, workspaceID, id int64) (entities.Analysis, error)
	ByName(ctx context.Context, workspaceID int64, name string) (entities.Analysis, error)
	List(ctx context.Context, workspaceID int64) ([]entities.Analysis, error)
	Create(ctx context.Context, a entities.Analysis) (int64, error)
	Update(ctx context.Context, a entities.Analysis) error
	Delete(ctx context.Context, id int64) error
	// Scheduled lists the analyses of every workspace that have a refresh schedule, whether or not a run
	// is due (entities.RefreshSchedule.Due decides that).
	Scheduled(ctx context.Context) ([]entities.Analysis, error)
}

// CubeRepo stores cubes (semantic models).
type CubeRepo interface {
	Get(ctx context.Context, workspaceID, id int64) (entities.Cube, error)
	ByName(ctx context.Context, workspaceID int64, name string) (entities.Cube, error)
	List(ctx context.Context, workspaceID int64) ([]entities.Cube, error)
	Create(ctx context.Context, c entities.Cube) (int64, error)
	// Saves YAML, DependsOn and UpdatedAt.
	Update(ctx context.Context, c entities.Cube) error
	SetBuildError(ctx context.Context, id int64, msg null.String) error
	Delete(ctx context.Context, id int64) error
	// The workspace's cube cells, of every notebook.
	Cells(ctx context.Context, workspaceID int64) ([]entities.CubeCell, error)
}

// AIThreadRepo stores assistant conversations.
type AIThreadRepo interface {
	Find(ctx context.Context, workspaceID int64, notebookID null.Int, userID int64) (entities.AIThread, error)
	Get(ctx context.Context, id int64) (entities.AIThread, error)
	Create(ctx context.Context, t entities.AIThread) (int64, error)
	Update(ctx context.Context, t entities.AIThread) error
	Delete(ctx context.Context, id int64) error
}

// ReferenceRepo stores which tables are edited cell by cell (by table name, case-insensitive) and the
// history of their edits.
type ReferenceRepo interface {
	ByTable(ctx context.Context, workspaceID int64, table string) (entities.ReferenceTable, error)
	List(ctx context.Context, workspaceID int64) ([]entities.ReferenceTable, error)
	Create(ctx context.Context, r entities.ReferenceTable) (int64, error)
	// Delete forgets the table is a reference table, with its history.
	Delete(ctx context.Context, workspaceID int64, table string) error
	AddEdit(ctx context.Context, e entities.ReferenceEdit) (int64, error)
	// Edits are the latest edits first, at most limit.
	Edits(ctx context.Context, referenceID int64, limit int) ([]entities.ReferenceEdit, error)
	Edit(ctx context.Context, referenceID, id int64) (entities.ReferenceEdit, error)
}
