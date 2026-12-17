package entities

import (
	"time"

	"github.com/guregu/null/v6"
)

// Folder groups notebooks; folders nest (ParentID null: top level).
type Folder struct {
	ID          int64
	WorkspaceID int64
	ParentID    null.Int
	Name        string
	CreatedBy   null.Int
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// Notebook is an ordered list of cells with the parameter values its SQL cells share.
type Notebook struct {
	ID          int64
	WorkspaceID int64
	FolderID    null.Int
	Title       string
	// Values for the {name:Type} placeholders of its SQL cells, by name.
	Params    map[string]string
	CreatedBy null.Int
	CreatedAt time.Time
	UpdatedAt time.Time
}

// CellKind is what a cell holds, which decides how Content and Config are read.
type CellKind string

// The cell kinds: SQL to run, a chart of another cell's result, a markdown note, an assistant
// conversation, and a cube query (JSON in Content).
const (
	CellSQL      CellKind = "sql"
	CellChart    CellKind = "chart"
	CellMarkdown CellKind = "markdown"
	CellAI       CellKind = "ai"
	CellCube     CellKind = "cube"
)

// Cell is one entry of a notebook.
type Cell struct {
	ID         int64
	NotebookID int64
	Position   int
	Kind       CellKind
	Name       null.String
	// A stable name, unique in the notebook, that notebooks kept as files match cells by.
	Key     null.String
	Content string
	// Chart cells: sourceCellId, type, x, y. Free-form for other kinds.
	Config     map[string]any
	AnalysisID null.Int
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// Where a change comes from. Edits from the UI are coalesced per person and burst; CLI edits never are.
const (
	ViaUI  = "ui"
	ViaCLI = "cli"
)

// RevisionAction is the change a CellRevision was saved before.
type RevisionAction string

// The revision actions. A restore saves the state it replaces, so it can itself be undone.
const (
	RevisionEdit    RevisionAction = "edit"
	RevisionDelete  RevisionAction = "delete"
	RevisionRestore RevisionAction = "restore"
)

// CellRevision is a cell's state saved before a change or delete.
type CellRevision struct {
	ID         int64
	NotebookID int64
	CellID     int64
	Action     RevisionAction
	Kind       CellKind
	Position   int
	Name       null.String
	Key        null.String
	Content    string
	Config     map[string]any
	Via        string
	CreatedBy  null.Int
	CreatedAt  time.Time
}

// NotebookSQL is a SQL cell's text and the title of its notebook.
type NotebookSQL struct {
	Notebook string
	SQL      string
}
