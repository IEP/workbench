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
}

// AIThread is an assistant conversation, one per notebook and user (or free-standing).
type AIThread struct {
	ID          int64
	WorkspaceID int64
	NotebookID  null.Int
	UserID      int64
	// What the UI shows, as JSON.
	Transcript []byte
	// The provider's own message list, replayed while NativeFor (provider/model) continues the thread.
	Native    []byte
	NativeFor null.String
	CreatedAt time.Time
	UpdatedAt time.Time
}
