package entities

import (
	"time"

	"github.com/guregu/null/v6"
)

// DataSource is an imported table.
type DataSource struct {
	ID          int64
	WorkspaceID int64
	TableName   string
	// upload | paste | url | s3 | postgresql | mysql
	Kind     string
	Origin   null.String
	Format   null.String
	RowCount null.Int
	// What a refresh re-reads (a remote import's source and column plan, as JSON); null when it can't
	// be refreshed.
	Definition   null.String
	ConnectionID null.Int
	CreatedBy    null.Int
	CreatedAt    time.Time
	RefreshedAt  null.Time
	Schedule     RefreshSchedule
}

// RefreshSchedule is when a snapshot import or table analysis is rebuilt on its own.
type RefreshSchedule struct {
	EveryMinutes null.Int
	// The last attempt (successful or not) sets the next one.
	AttemptAt null.Time
	Error     null.String
	// Each scheduled run re-checks this user is still an editor of the workspace.
	ScheduledBy null.Int
}

// Due reports whether a scheduled rebuild should start at now: the interval has passed since the last
// attempt or, before any attempt, since the last refresh (refreshedAt). With neither it is due at once;
// without a schedule, never.
func (s RefreshSchedule) Due(refreshedAt null.Time, now time.Time) bool {
	if !s.EveryMinutes.Valid {
		return false
	}
	last := s.AttemptAt
	if !last.Valid {
		last = refreshedAt
	}
	return !last.Valid || !last.Time.Add(time.Duration(s.EveryMinutes.Int64)*time.Minute).After(now)
}

// ImportDraft is an import in progress: a staged file or a remote source plus the preview options.
type ImportDraft struct {
	ID          string
	WorkspaceID int64
	CreatedBy   null.Int
	FileName    string
	Format      string
	// Null for remote drafts.
	StagedPath null.String
	SizeBytes  int64
	// ImportOptions as JSON.
	Options []byte
	// Remote drafts: the source spec as JSON.
	Source    []byte
	CreatedAt time.Time
	ExpiresAt time.Time
}

// Connection is a database or S3 connection.
type Connection struct {
	ID          int64
	WorkspaceID int64
	Name        string
	// postgresql | mysql | s3
	Kind string
	// Non-secret parameters (host, port, database, user, endpoint…).
	Params map[string]any
	// The password or S3 secret key, sealed under the server's secret key (never returned to callers).
	Secret    string
	CreatedBy null.Int
	CreatedAt time.Time
}

// Materialization is how an analysis exists in the workspace database.
type Materialization string

// The materializations: a view is always current, a table holds the result of its last refresh.
const (
	MaterializeView  Materialization = "view"
	MaterializeTable Materialization = "table"
)

// Analysis is SQL saved as a view or table in the workspace database.
type Analysis struct {
	ID              int64
	WorkspaceID     int64
	Name            string
	SQL             string
	Materialization Materialization
	// Workspace tables (and parameterized analyses) it reads, from its parsed SQL.
	DependsOn []string
	// Table functions it calls that aren't analyses (range, generate_series…).
	External    []string
	CreatedBy   null.Int
	CreatedAt   time.Time
	UpdatedAt   time.Time
	RefreshedAt null.Time
	Schedule    RefreshSchedule
	// Set when the analysis is a cube's pre-aggregation: it then changes only through the cube's YAML.
	CubeID null.Int
	Trust  Trust
}

// AnalysisStatus is whether an analysis is vouched for: certified, deprecated, or neither ("").
type AnalysisStatus string

// The statuses an owner may give an analysis.
const (
	StatusNone AnalysisStatus = ""
	// StatusCertified is reviewed and safe to build on.
	StatusCertified AnalysisStatus = "certified"
	// StatusDeprecated is kept for what still reads it, but new work shouldn't build on it.
	StatusDeprecated AnalysisStatus = "deprecated"
)

// Trust is an analysis's status, who gave it and when.
type Trust struct {
	Status AnalysisStatus
	// Why, or what to use instead.
	Note null.String
	By   null.Int
	At   null.Time
}

// Cube is a semantic model over the workspace's tables, defined in YAML: dimensions, measures, segments,
// joins to other cubes, and pre-aggregations (table analyses it owns).
type Cube struct {
	ID          int64
	WorkspaceID int64
	// Fixed at creation (the YAML's name).
	Name string
	YAML string
	// Workspace tables its SQL reads, from the parse tree.
	DependsOn []string
	// Why the last build of its pre-aggregations failed (they build in the background after a save).
	BuildError null.String
	CreatedBy  null.Int
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// CubeCell is a notebook's cube cell, found when a cube is deleted.
type CubeCell struct {
	ID            int64
	NotebookID    int64
	NotebookTitle string
	// The cube query, as JSON.
	Content string
}

// AIMode is what the assistant may do in a thread.
type AIMode string

const (
	// AIModeNotebook offers every read-only tool, and cells proposed for the notebook.
	AIModeNotebook AIMode = "notebook"
	// AIModeCubes answers only by querying cubes and proposes nothing (viewers always get it).
	AIModeCubes AIMode = "cubes"
)

// AIThread is an assistant conversation, one per notebook (or free-standing), user and mode.
type AIThread struct {
	ID          int64
	WorkspaceID int64
	NotebookID  null.Int
	UserID      int64
	Mode        AIMode
	// What the UI shows, as JSON.
	Transcript []byte
	// The provider's own message list, replayed while NativeFor (provider/model) continues the thread.
	Native    []byte
	NativeFor null.String
	CreatedAt time.Time
	UpdatedAt time.Time
}

// MacroNote is a note on a workspace macro (a shared function such as yoy(a, b)): what it computes and
// how to call it.
type MacroNote struct {
	WorkspaceID int64
	Macro       string
	Description string
	UpdatedBy   null.Int
	UpdatedAt   time.Time
}

// TableNote is a note on a workspace table or one of its columns: a caveat, a unit, how it may be
// summed. Column "" is the table's own note.
type TableNote struct {
	WorkspaceID int64
	Table       string
	Column      string
	Description string
	UpdatedBy   null.Int
	UpdatedAt   time.Time
}
