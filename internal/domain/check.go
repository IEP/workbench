package domain

import (
	"context"

	"github.com/IEP/workbench/internal/domain/entities"
)

// CheckRepo stores data checks by table name (case-insensitive), their past runs, and each workspace's
// alert webhook.
type CheckRepo interface {
	Get(ctx context.Context, workspaceID, id int64) (entities.DataCheck, error)
	List(ctx context.Context, workspaceID int64) ([]entities.DataCheck, error)
	OfTable(ctx context.Context, workspaceID int64, table string) ([]entities.DataCheck, error)
	Create(ctx context.Context, c entities.DataCheck) (int64, error)
	// Update saves the definition: kind, params, severity, UpdatedAt.
	Update(ctx context.Context, c entities.DataCheck) error
	Delete(ctx context.Context, workspaceID, id int64) error
	// Record adds a run, makes it the check's latest result, and keeps only the latest keep runs.
	Record(ctx context.Context, r entities.CheckRun, keep int) error
	// Runs are the latest first, at most limit.
	Runs(ctx context.Context, checkID int64, limit int) ([]entities.CheckRun, error)
	DeleteTable(ctx context.Context, workspaceID int64, table string) error
	RenameTable(ctx context.Context, workspaceID int64, from, to string) error

	Webhook(ctx context.Context, workspaceID int64) (entities.CheckWebhook, error)
	// PutWebhook adds or replaces the workspace's webhook, forgetting the last delivery.
	PutWebhook(ctx context.Context, w entities.CheckWebhook) error
	DeleteWebhook(ctx context.Context, workspaceID int64) error
	// Delivered records a delivery's outcome.
	Delivered(ctx context.Context, w entities.CheckWebhook) error
}
