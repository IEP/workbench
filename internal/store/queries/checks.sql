-- name: GetDataCheck :one
SELECT * FROM data_check WHERE workspace_id = ? AND id = ?;

-- name: ListDataChecks :many
SELECT * FROM data_check WHERE workspace_id = ? ORDER BY table_name, id;

-- name: ListTableDataChecks :many
SELECT * FROM data_check WHERE workspace_id = ? AND table_name = ? ORDER BY id;

-- name: CreateDataCheck :one
INSERT INTO data_check (workspace_id, table_name, kind, params, severity, created_by, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: UpdateDataCheck :exec
UPDATE data_check SET kind = ?, params = ?, severity = ?, updated_at = ? WHERE workspace_id = ? AND id = ?;

-- name: DeleteDataCheck :exec
DELETE FROM data_check WHERE workspace_id = ? AND id = ?;

-- name: DeleteTableDataChecks :exec
DELETE FROM data_check WHERE workspace_id = ? AND table_name = ?;

-- name: RenameTableDataChecks :exec
UPDATE data_check SET table_name = sqlc.arg(to_name) WHERE workspace_id = sqlc.arg(workspace_id) AND table_name = sqlc.arg(from_name);

-- name: SetDataCheckResult :exec
UPDATE data_check SET status = ?, ran_at = ?, failing_rows = ?, observed = ?, sample = ?, error = ?, duration_ms = ?
WHERE id = ?;

-- name: AddDataCheckRun :one
INSERT INTO data_check_run (check_id, status, ran_at, failing_rows, observed, sample, error, duration_ms, trigger)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: PruneDataCheckRuns :exec
DELETE FROM data_check_run WHERE data_check_run.check_id = sqlc.arg(run_check) AND id NOT IN (
    SELECT r.id FROM data_check_run r WHERE r.check_id = sqlc.arg(run_check) ORDER BY r.id DESC LIMIT sqlc.arg(keep)
);

-- name: ListDataCheckRuns :many
SELECT * FROM data_check_run WHERE check_id = ? ORDER BY id DESC LIMIT ?;

-- name: GetCheckWebhook :one
SELECT * FROM check_webhook WHERE workspace_id = ?;

-- name: PutCheckWebhook :exec
INSERT INTO check_webhook (workspace_id, url, secret, updated_by, updated_at)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT (workspace_id) DO UPDATE SET url = excluded.url, secret = excluded.secret,
    updated_by = excluded.updated_by, updated_at = excluded.updated_at,
    delivered_at = NULL, delivery_status = NULL, delivery_error = NULL;

-- name: DeleteCheckWebhook :exec
DELETE FROM check_webhook WHERE workspace_id = ?;

-- name: SetCheckWebhookDelivery :exec
UPDATE check_webhook SET delivered_at = ?, delivery_status = ?, delivery_error = ? WHERE workspace_id = ?;
