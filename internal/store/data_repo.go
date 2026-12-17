package store

import (
	"context"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/domain"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/store/sqlcdb"
)

// DataSourceRepo implements domain.DataSourceRepo: imported tables in SQLite.
type DataSourceRepo struct{ db *DB }

var _ domain.DataSourceRepo = (*DataSourceRepo)(nil)

// NewDataSourceRepo returns the repository on db.
func NewDataSourceRepo(db *DB) *DataSourceRepo { return &DataSourceRepo{db: db} }

func toDataSource(r sqlcdb.DataSource) entities.DataSource {
	return entities.DataSource{
		ID: r.ID, WorkspaceID: r.WorkspaceID, TableName: r.TableName, Kind: r.Kind, Origin: r.Origin, Format: r.Format,
		RowCount: r.RowCount, Definition: r.Definition, ConnectionID: r.ConnectionID,
		CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt, RefreshedAt: r.RefreshedAt,
		Schedule: entities.RefreshSchedule{
			EveryMinutes: r.RefreshEveryMinutes, AttemptAt: r.RefreshAttemptAt, Error: r.RefreshError,
			ScheduledBy: r.RefreshScheduledBy,
		},
	}
}

func (r *DataSourceRepo) Get(ctx context.Context, workspaceID, id int64) (entities.DataSource, error) {
	row, err := queries.GetDataSource(ctx, r.db.conn(ctx), sqlcdb.GetDataSourceParams{WorkspaceID: workspaceID, ID: id})
	return one(row, err, toDataSource)
}

func (r *DataSourceRepo) ByTable(ctx context.Context, workspaceID int64, table string) (entities.DataSource, error) {
	row, err := queries.GetDataSourceByTable(ctx, r.db.conn(ctx), sqlcdb.GetDataSourceByTableParams{WorkspaceID: workspaceID, TableName: table})
	return one(row, err, toDataSource)
}

func (r *DataSourceRepo) List(ctx context.Context, workspaceID int64) ([]entities.DataSource, error) {
	rows, err := queries.ListDataSources(ctx, r.db.conn(ctx), workspaceID)
	return all(rows, err, toDataSource)
}

func (r *DataSourceRepo) Create(ctx context.Context, d entities.DataSource) (int64, error) {
	return queries.CreateDataSource(ctx, r.db.conn(ctx), sqlcdb.CreateDataSourceParams{
		WorkspaceID: d.WorkspaceID, TableName: d.TableName, Kind: d.Kind, Origin: d.Origin, Format: d.Format,
		RowCount: d.RowCount, Definition: d.Definition, ConnectionID: d.ConnectionID,
		CreatedBy: d.CreatedBy, CreatedAt: d.CreatedAt, RefreshedAt: d.RefreshedAt,
		RefreshEveryMinutes: d.Schedule.EveryMinutes, RefreshAttemptAt: d.Schedule.AttemptAt,
		RefreshError: d.Schedule.Error, RefreshScheduledBy: d.Schedule.ScheduledBy,
	})
}

func (r *DataSourceRepo) Update(ctx context.Context, d entities.DataSource) error {
	return queries.UpdateDataSource(ctx, r.db.conn(ctx), sqlcdb.UpdateDataSourceParams{
		TableName: d.TableName, Kind: d.Kind, Origin: d.Origin, Format: d.Format, RowCount: d.RowCount,
		Definition: d.Definition, ConnectionID: d.ConnectionID, RefreshedAt: d.RefreshedAt,
		RefreshEveryMinutes: d.Schedule.EveryMinutes, RefreshAttemptAt: d.Schedule.AttemptAt,
		RefreshError: d.Schedule.Error, RefreshScheduledBy: d.Schedule.ScheduledBy, ID: d.ID,
	})
}

func (r *DataSourceRepo) Delete(ctx context.Context, id int64) error {
	return queries.DeleteDataSource(ctx, r.db.conn(ctx), id)
}

func (r *DataSourceRepo) CountUsingConnection(ctx context.Context, connectionID int64) (int64, error) {
	return queries.CountDataSourcesUsingConnection(ctx, r.db.conn(ctx), null.IntFrom(connectionID))
}

func (r *DataSourceRepo) Scheduled(ctx context.Context) ([]entities.DataSource, error) {
	rows, err := queries.ListScheduledDataSources(ctx, r.db.conn(ctx))
	return all(rows, err, toDataSource)
}

// ImportDraftRepo implements domain.ImportDraftRepo: imports in progress in SQLite.
type ImportDraftRepo struct{ db *DB }

var _ domain.ImportDraftRepo = (*ImportDraftRepo)(nil)

// NewImportDraftRepo returns the repository on db.
func NewImportDraftRepo(db *DB) *ImportDraftRepo { return &ImportDraftRepo{db: db} }

func toImportDraft(r sqlcdb.ImportDraft) entities.ImportDraft {
	d := entities.ImportDraft{
		ID: r.ID, WorkspaceID: r.WorkspaceID, CreatedBy: r.CreatedBy, FileName: r.FileName, Format: r.Format,
		StagedPath: r.StagedPath, SizeBytes: r.SizeBytes, Options: []byte(r.Options), CreatedAt: r.CreatedAt,
		ExpiresAt: r.ExpiresAt,
	}
	if r.Source.Valid {
		d.Source = []byte(r.Source.String)
	}
	return d
}

func (r *ImportDraftRepo) Get(ctx context.Context, workspaceID int64, id string) (entities.ImportDraft, error) {
	row, err := queries.GetImportDraft(ctx, r.db.conn(ctx), sqlcdb.GetImportDraftParams{WorkspaceID: workspaceID, ID: id})
	return one(row, err, toImportDraft)
}

func (r *ImportDraftRepo) Create(ctx context.Context, d entities.ImportDraft) error {
	options := string(d.Options)
	if options == "" {
		options = "{}"
	}
	return queries.CreateImportDraft(ctx, r.db.conn(ctx), sqlcdb.CreateImportDraftParams{
		ID: d.ID, WorkspaceID: d.WorkspaceID, CreatedBy: d.CreatedBy, FileName: d.FileName, Format: d.Format,
		StagedPath: d.StagedPath, SizeBytes: d.SizeBytes, Options: options,
		Source: null.NewString(string(d.Source), d.Source != nil), CreatedAt: d.CreatedAt, ExpiresAt: d.ExpiresAt,
	})
}

func (r *ImportDraftRepo) UpdateOptions(ctx context.Context, id string, options []byte, expiresAt time.Time) error {
	return queries.UpdateImportDraftOptions(ctx, r.db.conn(ctx), sqlcdb.UpdateImportDraftOptionsParams{
		Options: string(options), ExpiresAt: expiresAt, ID: id,
	})
}

func (r *ImportDraftRepo) Delete(ctx context.Context, id string) error {
	return queries.DeleteImportDraft(ctx, r.db.conn(ctx), id)
}

func (r *ImportDraftRepo) Expired(ctx context.Context, now time.Time) ([]entities.ImportDraft, error) {
	rows, err := queries.ListExpiredImportDrafts(ctx, r.db.conn(ctx), now)
	return all(rows, err, toImportDraft)
}

// ConnectionRepo implements domain.ConnectionRepo: connections in SQLite.
type ConnectionRepo struct{ db *DB }

var _ domain.ConnectionRepo = (*ConnectionRepo)(nil)

// NewConnectionRepo returns the repository on db.
func NewConnectionRepo(db *DB) *ConnectionRepo { return &ConnectionRepo{db: db} }

func toConnection(r sqlcdb.Connection) entities.Connection {
	return entities.Connection{
		ID: r.ID, WorkspaceID: r.WorkspaceID, Name: r.Name, Kind: r.Kind, Secret: r.Secret,
		Params: decodeObject(r.Params), CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt,
	}
}

func (r *ConnectionRepo) Get(ctx context.Context, workspaceID, id int64) (entities.Connection, error) {
	row, err := queries.GetConnection(ctx, r.db.conn(ctx), sqlcdb.GetConnectionParams{WorkspaceID: workspaceID, ID: id})
	return one(row, err, toConnection)
}

func (r *ConnectionRepo) ByName(ctx context.Context, workspaceID int64, name string) (entities.Connection, error) {
	row, err := queries.GetConnectionByName(ctx, r.db.conn(ctx), sqlcdb.GetConnectionByNameParams{WorkspaceID: workspaceID, Name: name})
	return one(row, err, toConnection)
}

func (r *ConnectionRepo) List(ctx context.Context, workspaceID int64) ([]entities.Connection, error) {
	rows, err := queries.ListConnections(ctx, r.db.conn(ctx), workspaceID)
	return all(rows, err, toConnection)
}

func (r *ConnectionRepo) Create(ctx context.Context, c entities.Connection) (int64, error) {
	return queries.CreateConnection(ctx, r.db.conn(ctx), sqlcdb.CreateConnectionParams{
		WorkspaceID: c.WorkspaceID, Name: c.Name, Kind: c.Kind, Secret: c.Secret,
		Params: encodeObject(c.Params), CreatedBy: c.CreatedBy, CreatedAt: c.CreatedAt,
	})
}

func (r *ConnectionRepo) Delete(ctx context.Context, id int64) error {
	return queries.DeleteConnection(ctx, r.db.conn(ctx), id)
}

// AnalysisRepo implements domain.AnalysisRepo: named analyses in SQLite.
type AnalysisRepo struct{ db *DB }

var _ domain.AnalysisRepo = (*AnalysisRepo)(nil)

// NewAnalysisRepo returns the repository on db.
func NewAnalysisRepo(db *DB) *AnalysisRepo { return &AnalysisRepo{db: db} }

func toAnalysis(r sqlcdb.Analysis) entities.Analysis {
	return entities.Analysis{
		ID: r.ID, WorkspaceID: r.WorkspaceID, Name: r.Name, SQL: r.Sql,
		Materialization: entities.Materialization(r.Materialization), DependsOn: decodeStrings(r.DependsOn),
		External: decodeStrings(r.External), CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		RefreshedAt: r.RefreshedAt,
		Schedule: entities.RefreshSchedule{
			EveryMinutes: r.RefreshEveryMinutes, AttemptAt: r.RefreshAttemptAt, Error: r.RefreshError,
			ScheduledBy: r.RefreshScheduledBy,
		},
		CubeID: r.CubeID,
		Trust: entities.Trust{
			Status: entities.AnalysisStatus(r.Status.String), Note: r.StatusNote, By: r.StatusBy, At: r.StatusAt,
		},
	}
}

func (r *AnalysisRepo) Get(ctx context.Context, workspaceID, id int64) (entities.Analysis, error) {
	row, err := queries.GetAnalysis(ctx, r.db.conn(ctx), sqlcdb.GetAnalysisParams{WorkspaceID: workspaceID, ID: id})
	return one(row, err, toAnalysis)
}

func (r *AnalysisRepo) ByName(ctx context.Context, workspaceID int64, name string) (entities.Analysis, error) {
	row, err := queries.GetAnalysisByName(ctx, r.db.conn(ctx), sqlcdb.GetAnalysisByNameParams{WorkspaceID: workspaceID, Name: name})
	return one(row, err, toAnalysis)
}

func (r *AnalysisRepo) List(ctx context.Context, workspaceID int64) ([]entities.Analysis, error) {
	rows, err := queries.ListAnalyses(ctx, r.db.conn(ctx), workspaceID)
	return all(rows, err, toAnalysis)
}

func (r *AnalysisRepo) Create(ctx context.Context, a entities.Analysis) (int64, error) {
	return queries.CreateAnalysis(ctx, r.db.conn(ctx), sqlcdb.CreateAnalysisParams{
		WorkspaceID: a.WorkspaceID, Name: a.Name, Sql: a.SQL, Materialization: string(a.Materialization),
		DependsOn: encodeStrings(a.DependsOn), External: encodeStrings(a.External), CreatedBy: a.CreatedBy,
		CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt, RefreshedAt: a.RefreshedAt,
		RefreshEveryMinutes: a.Schedule.EveryMinutes, RefreshAttemptAt: a.Schedule.AttemptAt,
		RefreshError: a.Schedule.Error, RefreshScheduledBy: a.Schedule.ScheduledBy, CubeID: a.CubeID,
	})
}

func (r *AnalysisRepo) Update(ctx context.Context, a entities.Analysis) error {
	return queries.UpdateAnalysis(ctx, r.db.conn(ctx), sqlcdb.UpdateAnalysisParams{
		Name: a.Name, Sql: a.SQL, Materialization: string(a.Materialization), DependsOn: encodeStrings(a.DependsOn),
		External: encodeStrings(a.External), UpdatedAt: a.UpdatedAt, RefreshedAt: a.RefreshedAt,
		RefreshEveryMinutes: a.Schedule.EveryMinutes, RefreshAttemptAt: a.Schedule.AttemptAt,
		RefreshError: a.Schedule.Error, RefreshScheduledBy: a.Schedule.ScheduledBy,
		Status: null.NewString(string(a.Trust.Status), a.Trust.Status != entities.StatusNone), StatusNote: a.Trust.Note,
		StatusBy: a.Trust.By, StatusAt: a.Trust.At, ID: a.ID,
	})
}

func (r *AnalysisRepo) Delete(ctx context.Context, id int64) error {
	return queries.DeleteAnalysis(ctx, r.db.conn(ctx), id)
}

func (r *AnalysisRepo) Scheduled(ctx context.Context) ([]entities.Analysis, error) {
	rows, err := queries.ListScheduledAnalyses(ctx, r.db.conn(ctx))
	return all(rows, err, toAnalysis)
}

// AIThreadRepo implements domain.AIThreadRepo: assistant conversations in SQLite.
type AIThreadRepo struct{ db *DB }

var _ domain.AIThreadRepo = (*AIThreadRepo)(nil)

// NewAIThreadRepo returns the repository on db.
func NewAIThreadRepo(db *DB) *AIThreadRepo { return &AIThreadRepo{db: db} }

func toAIThread(r sqlcdb.AiThread) entities.AIThread {
	t := entities.AIThread{
		ID: r.ID, WorkspaceID: r.WorkspaceID, NotebookID: r.NotebookID, UserID: r.UserID, Mode: entities.AIMode(r.Mode),
		Transcript: []byte(r.Transcript), NativeFor: r.NativeFor, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
	if r.Native.Valid {
		t.Native = []byte(r.Native.String)
	}
	return t
}

func (r *AIThreadRepo) Find(ctx context.Context, workspaceID int64, notebookID null.Int, userID int64, mode entities.AIMode) (entities.AIThread, error) {
	row, err := queries.FindAIThread(ctx, r.db.conn(ctx), sqlcdb.FindAIThreadParams{
		WorkspaceID: workspaceID, UserID: userID, NotebookID: notebookID, Mode: string(mode),
	})
	return one(row, err, toAIThread)
}

func (r *AIThreadRepo) Get(ctx context.Context, id int64) (entities.AIThread, error) {
	row, err := queries.GetAIThread(ctx, r.db.conn(ctx), id)
	return one(row, err, toAIThread)
}

func (r *AIThreadRepo) Create(ctx context.Context, t entities.AIThread) (int64, error) {
	return queries.CreateAIThread(ctx, r.db.conn(ctx), sqlcdb.CreateAIThreadParams{
		WorkspaceID: t.WorkspaceID, NotebookID: t.NotebookID, UserID: t.UserID, Mode: string(t.Mode), Transcript: transcript(t.Transcript),
		Native: null.NewString(string(t.Native), t.Native != nil), NativeFor: t.NativeFor, CreatedAt: t.CreatedAt,
		UpdatedAt: t.UpdatedAt,
	})
}

func (r *AIThreadRepo) Update(ctx context.Context, t entities.AIThread) error {
	return queries.UpdateAIThread(ctx, r.db.conn(ctx), sqlcdb.UpdateAIThreadParams{
		Transcript: transcript(t.Transcript), Native: null.NewString(string(t.Native), t.Native != nil),
		NativeFor: t.NativeFor, UpdatedAt: t.UpdatedAt, ID: t.ID,
	})
}

func (r *AIThreadRepo) Delete(ctx context.Context, id int64) error {
	return queries.DeleteAIThread(ctx, r.db.conn(ctx), id)
}

func transcript(b []byte) string {
	if len(b) == 0 {
		return "[]"
	}
	return string(b)
}
