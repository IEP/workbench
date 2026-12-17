-- name: ListTableNotes :many
SELECT * FROM table_note WHERE workspace_id = ? ORDER BY table_name, column_name;

-- name: ListTableNotesOf :many
SELECT * FROM table_note WHERE workspace_id = ? AND table_name = ? ORDER BY column_name;

-- name: PutTableNote :exec
INSERT INTO table_note (workspace_id, table_name, column_name, description, updated_by, updated_at)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (workspace_id, table_name, column_name)
DO UPDATE SET description = excluded.description, updated_by = excluded.updated_by, updated_at = excluded.updated_at;

-- name: DeleteTableNote :exec
DELETE FROM table_note WHERE workspace_id = ? AND table_name = ? AND column_name = ?;

-- name: DeleteTableNotes :exec
DELETE FROM table_note WHERE workspace_id = ? AND table_name = ?;

-- name: RenameTableNotes :exec
UPDATE table_note SET table_name = sqlc.arg(new_name)
WHERE workspace_id = sqlc.arg(workspace_id) AND table_name = sqlc.arg(old_name);

-- name: ListMacroNotes :many
SELECT * FROM macro_note WHERE workspace_id = ? ORDER BY macro_name;

-- name: PutMacroNote :exec
INSERT INTO macro_note (workspace_id, macro_name, description, updated_by, updated_at)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT (workspace_id, macro_name)
DO UPDATE SET description = excluded.description, updated_by = excluded.updated_by, updated_at = excluded.updated_at;

-- name: DeleteMacroNote :exec
DELETE FROM macro_note WHERE workspace_id = ? AND macro_name = ?;

-- name: DeleteMacroNoteUnchangedSince :exec
DELETE FROM macro_note WHERE workspace_id = ? AND macro_name = ? AND updated_at <= ?;
