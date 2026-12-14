-- name: GetCube :one
SELECT * FROM cube WHERE workspace_id = ? AND id = ?;

-- name: GetCubeByName :one
SELECT * FROM cube WHERE workspace_id = ? AND name = ?;

-- name: ListCubes :many
SELECT * FROM cube WHERE workspace_id = ? ORDER BY name;

-- name: CreateCube :one
INSERT INTO cube (workspace_id, name, yaml, depends_on, created_by, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: UpdateCube :exec
UPDATE cube SET yaml = ?, depends_on = ?, updated_at = ? WHERE id = ?;

-- name: SetCubeBuildError :exec
UPDATE cube SET build_error = ? WHERE id = ?;

-- name: DeleteCube :exec
DELETE FROM cube WHERE id = ?;

-- name: ListCubeCells :many
SELECT cell.id, cell.notebook_id, cell.content, notebook.title AS notebook_title
FROM cell JOIN notebook ON notebook.id = cell.notebook_id
WHERE notebook.workspace_id = ? AND cell.kind = 'cube';
