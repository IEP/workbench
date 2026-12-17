-- name: GetDataSource :one
SELECT * FROM data_source WHERE workspace_id = ? AND id = ?;

-- name: GetDataSourceByTable :one
SELECT * FROM data_source WHERE workspace_id = ? AND table_name = ?;

-- name: ListDataSources :many
SELECT * FROM data_source WHERE workspace_id = ? ORDER BY table_name;

-- name: CreateDataSource :one
INSERT INTO data_source (workspace_id, table_name, kind, origin, format, row_count, definition,
    connection_id, created_by, created_at, refreshed_at, refresh_every_minutes, refresh_attempt_at,
    refresh_error, refresh_scheduled_by)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: UpdateDataSource :exec
UPDATE data_source SET table_name = ?, kind = ?, origin = ?, format = ?, row_count = ?,
    definition = ?, connection_id = ?, refreshed_at = ?, refresh_every_minutes = ?, refresh_attempt_at = ?,
    refresh_error = ?, refresh_scheduled_by = ?
WHERE id = ?;

-- name: DeleteDataSource :exec
DELETE FROM data_source WHERE id = ?;

-- name: CountDataSourcesUsingConnection :one
SELECT count(*) FROM data_source WHERE connection_id = ?;

-- name: ListScheduledDataSources :many
SELECT * FROM data_source WHERE refresh_every_minutes IS NOT NULL ORDER BY id;

-- name: GetImportDraft :one
SELECT * FROM import_draft WHERE workspace_id = ? AND id = ?;

-- name: CreateImportDraft :exec
INSERT INTO import_draft (id, workspace_id, created_by, file_name, format, staged_path, size_bytes, options,
    source, created_at, expires_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: UpdateImportDraftOptions :exec
UPDATE import_draft SET options = ?, expires_at = ? WHERE id = ?;

-- name: DeleteImportDraft :exec
DELETE FROM import_draft WHERE id = ?;

-- name: ListExpiredImportDrafts :many
SELECT * FROM import_draft WHERE expires_at < ? ORDER BY expires_at;

-- name: GetConnection :one
SELECT * FROM connection WHERE workspace_id = ? AND id = ?;

-- name: GetConnectionByName :one
SELECT * FROM connection WHERE workspace_id = ? AND name = ?;

-- name: ListConnections :many
SELECT * FROM connection WHERE workspace_id = ? ORDER BY name;

-- name: CreateConnection :one
INSERT INTO connection (workspace_id, name, kind, params, secret, created_by, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: DeleteConnection :exec
DELETE FROM connection WHERE id = ?;

-- name: GetAnalysis :one
SELECT * FROM analysis WHERE workspace_id = ? AND id = ?;

-- name: GetAnalysisByName :one
SELECT * FROM analysis WHERE workspace_id = ? AND name = ?;

-- name: ListAnalyses :many
SELECT * FROM analysis WHERE workspace_id = ? ORDER BY name;

-- name: CreateAnalysis :one
INSERT INTO analysis (workspace_id, name, sql, materialization, depends_on, external, created_by, created_at,
    updated_at, refreshed_at, refresh_every_minutes, refresh_attempt_at, refresh_error, refresh_scheduled_by, cube_id)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: UpdateAnalysis :exec
UPDATE analysis SET name = ?, sql = ?, materialization = ?, depends_on = ?, external = ?, updated_at = ?,
    refreshed_at = ?, refresh_every_minutes = ?, refresh_attempt_at = ?, refresh_error = ?,
    refresh_scheduled_by = ?, status = ?, status_note = ?, status_by = ?, status_at = ?
WHERE id = ?;

-- name: DeleteAnalysis :exec
DELETE FROM analysis WHERE id = ?;

-- name: ListScheduledAnalyses :many
SELECT * FROM analysis WHERE refresh_every_minutes IS NOT NULL ORDER BY id;

-- name: FindAIThread :one
SELECT * FROM ai_thread
WHERE workspace_id = sqlc.arg(workspace_id) AND user_id = sqlc.arg(user_id)
  AND notebook_id IS sqlc.narg(notebook_id) AND mode = sqlc.arg(mode)
ORDER BY id LIMIT 1;

-- name: CreateAIThread :one
INSERT INTO ai_thread (workspace_id, notebook_id, user_id, mode, transcript, native, native_for, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: UpdateAIThread :exec
UPDATE ai_thread SET transcript = ?, native = ?, native_for = ?, updated_at = ? WHERE id = ?;

-- name: DeleteAIThread :exec
DELETE FROM ai_thread WHERE id = ?;

-- name: GetAIThread :one
SELECT * FROM ai_thread WHERE id = ?;
