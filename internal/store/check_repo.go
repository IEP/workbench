package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/guregu/null/v6"

	"github.com/IEP/workbench/internal/domain"
	"github.com/IEP/workbench/internal/domain/entities"
	"github.com/IEP/workbench/internal/store/sqlcdb"
)

// CheckRepo implements domain.CheckRepo: data checks, their runs and the alert webhook in SQLite.
type CheckRepo struct{ db *DB }

var _ domain.CheckRepo = (*CheckRepo)(nil)

// NewCheckRepo returns the repository on db.
func NewCheckRepo(db *DB) *CheckRepo { return &CheckRepo{db: db} }

func toDataCheck(r sqlcdb.DataCheck) entities.DataCheck {
	c := entities.DataCheck{
		ID: r.ID, WorkspaceID: r.WorkspaceID, Table: r.TableName, Kind: entities.CheckKind(r.Kind),
		Severity: entities.CheckSeverity(r.Severity), CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
	// Written by Create and Update; unreadable only if edited by hand, and then it fails to run.
	_ = json.Unmarshal([]byte(r.Params), &c.Params)
	if r.Status.Valid {
		c.Latest = entities.CheckResult{
			Status: entities.CheckStatus(r.Status.String), RanAt: r.RanAt.Time, FailingRows: r.FailingRows,
			Observed: r.Observed, Sample: decodeSample(r.Sample), Error: r.Error,
			Duration: time.Duration(r.DurationMs.Int64) * time.Millisecond,
		}
	}
	return c
}

func decodeSample(s null.String) []string {
	if !s.Valid {
		return []string{}
	}
	return decodeStrings(s.String)
}

func encodeSample(rows []string) null.String {
	if len(rows) == 0 {
		return null.String{}
	}
	return null.StringFrom(encodeStrings(rows))
}

func (r *CheckRepo) Get(ctx context.Context, workspaceID, id int64) (entities.DataCheck, error) {
	row, err := queries.GetDataCheck(ctx, r.db.conn(ctx), sqlcdb.GetDataCheckParams{WorkspaceID: workspaceID, ID: id})
	return one(row, err, toDataCheck)
}

func (r *CheckRepo) List(ctx context.Context, workspaceID int64) ([]entities.DataCheck, error) {
	rows, err := queries.ListDataChecks(ctx, r.db.conn(ctx), workspaceID)
	return all(rows, err, toDataCheck)
}

func (r *CheckRepo) OfTable(ctx context.Context, workspaceID int64, table string) ([]entities.DataCheck, error) {
	rows, err := queries.ListTableDataChecks(ctx, r.db.conn(ctx), sqlcdb.ListTableDataChecksParams{WorkspaceID: workspaceID, TableName: table})
	return all(rows, err, toDataCheck)
}

func (r *CheckRepo) Create(ctx context.Context, c entities.DataCheck) (int64, error) {
	return queries.CreateDataCheck(ctx, r.db.conn(ctx), sqlcdb.CreateDataCheckParams{
		WorkspaceID: c.WorkspaceID, TableName: c.Table, Kind: string(c.Kind), Params: encodeJSON(c.Params),
		Severity: string(c.Severity), CreatedBy: c.CreatedBy, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt,
	})
}

func (r *CheckRepo) Update(ctx context.Context, c entities.DataCheck) error {
	return queries.UpdateDataCheck(ctx, r.db.conn(ctx), sqlcdb.UpdateDataCheckParams{
		Kind: string(c.Kind), Params: encodeJSON(c.Params), Severity: string(c.Severity), UpdatedAt: c.UpdatedAt,
		WorkspaceID: c.WorkspaceID, ID: c.ID,
	})
}

func (r *CheckRepo) Delete(ctx context.Context, workspaceID, id int64) error {
	return queries.DeleteDataCheck(ctx, r.db.conn(ctx), sqlcdb.DeleteDataCheckParams{WorkspaceID: workspaceID, ID: id})
}

func (r *CheckRepo) Record(ctx context.Context, run entities.CheckRun, keep int) error {
	ms := run.Duration.Milliseconds()
	return r.db.Tx().Execute(ctx, func(ctx context.Context) error {
		conn := r.db.conn(ctx)
		if err := queries.SetDataCheckResult(ctx, conn, sqlcdb.SetDataCheckResultParams{
			Status: null.StringFrom(string(run.Status)), RanAt: null.TimeFrom(run.RanAt), FailingRows: run.FailingRows,
			Observed: run.Observed, Sample: encodeSample(run.Sample), Error: run.Error, DurationMs: null.IntFrom(ms),
			ID: run.CheckID,
		}); err != nil {
			return err
		}
		if _, err := queries.AddDataCheckRun(ctx, conn, sqlcdb.AddDataCheckRunParams{
			CheckID: run.CheckID, Status: string(run.Status), RanAt: run.RanAt, FailingRows: run.FailingRows,
			Observed: run.Observed, Sample: encodeSample(run.Sample), Error: run.Error, DurationMs: ms,
			Trigger: string(run.Trigger),
		}); err != nil {
			return err
		}
		return queries.PruneDataCheckRuns(ctx, conn, sqlcdb.PruneDataCheckRunsParams{RunCheck: run.CheckID, Keep: int64(keep)})
	})
}

func toCheckRun(r sqlcdb.DataCheckRun) entities.CheckRun {
	return entities.CheckRun{
		ID: r.ID, CheckID: r.CheckID, Trigger: entities.CheckTrigger(r.Trigger),
		CheckResult: entities.CheckResult{
			Status: entities.CheckStatus(r.Status), RanAt: r.RanAt, FailingRows: r.FailingRows, Observed: r.Observed,
			Sample: decodeSample(r.Sample), Error: r.Error, Duration: time.Duration(r.DurationMs) * time.Millisecond,
		},
	}
}

func (r *CheckRepo) Runs(ctx context.Context, checkID int64, limit int) ([]entities.CheckRun, error) {
	rows, err := queries.ListDataCheckRuns(ctx, r.db.conn(ctx), sqlcdb.ListDataCheckRunsParams{CheckID: checkID, Limit: int64(limit)})
	return all(rows, err, toCheckRun)
}

func (r *CheckRepo) DeleteTable(ctx context.Context, workspaceID int64, table string) error {
	return queries.DeleteTableDataChecks(ctx, r.db.conn(ctx), sqlcdb.DeleteTableDataChecksParams{WorkspaceID: workspaceID, TableName: table})
}

func (r *CheckRepo) RenameTable(ctx context.Context, workspaceID int64, from, to string) error {
	return queries.RenameTableDataChecks(ctx, r.db.conn(ctx), sqlcdb.RenameTableDataChecksParams{
		WorkspaceID: workspaceID, FromName: from, ToName: to,
	})
}

func toCheckWebhook(r sqlcdb.CheckWebhook) entities.CheckWebhook {
	return entities.CheckWebhook{
		WorkspaceID: r.WorkspaceID, URL: r.Url, Secret: r.Secret.String, UpdatedBy: r.UpdatedBy, UpdatedAt: r.UpdatedAt,
		DeliveredAt: r.DeliveredAt, DeliveryStatus: r.DeliveryStatus, DeliveryError: r.DeliveryError,
	}
}

func (r *CheckRepo) Webhook(ctx context.Context, workspaceID int64) (entities.CheckWebhook, error) {
	row, err := queries.GetCheckWebhook(ctx, r.db.conn(ctx), workspaceID)
	return one(row, err, toCheckWebhook)
}

func (r *CheckRepo) PutWebhook(ctx context.Context, w entities.CheckWebhook) error {
	return queries.PutCheckWebhook(ctx, r.db.conn(ctx), sqlcdb.PutCheckWebhookParams{
		WorkspaceID: w.WorkspaceID, Url: w.URL, Secret: null.NewString(w.Secret, w.Secret != ""), UpdatedBy: w.UpdatedBy,
		UpdatedAt: w.UpdatedAt,
	})
}

func (r *CheckRepo) DeleteWebhook(ctx context.Context, workspaceID int64) error {
	return queries.DeleteCheckWebhook(ctx, r.db.conn(ctx), workspaceID)
}

func (r *CheckRepo) Delivered(ctx context.Context, w entities.CheckWebhook) error {
	return queries.SetCheckWebhookDelivery(ctx, r.db.conn(ctx), sqlcdb.SetCheckWebhookDeliveryParams{
		DeliveredAt: w.DeliveredAt, DeliveryStatus: w.DeliveryStatus, DeliveryError: w.DeliveryError, WorkspaceID: w.WorkspaceID,
	})
}
