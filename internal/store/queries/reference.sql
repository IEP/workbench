-- name: GetReferenceTable :one
SELECT * FROM reference_table WHERE workspace_id = ? AND table_name = ?;

-- name: ListReferenceTables :many
SELECT * FROM reference_table WHERE workspace_id = ? ORDER BY table_name;

-- name: CreateReferenceTable :one
INSERT INTO reference_table (workspace_id, table_name, created_by, created_at)
VALUES (?, ?, ?, ?)
RETURNING id;

-- name: DeleteReferenceTable :exec
DELETE FROM reference_table WHERE workspace_id = ? AND table_name = ?;

-- name: AddReferenceEdit :one
INSERT INTO reference_edit (reference_id, kind, row_key, column_name, old_value, new_value, row_values, reverts,
    edited_by, edited_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: ListReferenceEdits :many
SELECT * FROM reference_edit WHERE reference_id = ? ORDER BY id DESC LIMIT ?;

-- name: GetReferenceEdit :one
SELECT * FROM reference_edit WHERE reference_id = ? AND id = ?;
