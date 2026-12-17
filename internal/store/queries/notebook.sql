-- name: GetFolder :one
SELECT * FROM folder WHERE workspace_id = ? AND id = ?;

-- name: ListFolders :many
SELECT * FROM folder WHERE workspace_id = ? ORDER BY name COLLATE NOCASE, id;

-- name: CountSiblingFoldersWithName :one
SELECT count(*) FROM folder
WHERE workspace_id = sqlc.arg(workspace_id) AND parent_id IS sqlc.narg(parent_id)
  AND name = sqlc.arg(name) COLLATE NOCASE AND id <> sqlc.arg(exclude_id);

-- name: CreateFolder :one
INSERT INTO folder (workspace_id, parent_id, name, created_by, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: UpdateFolder :exec
UPDATE folder SET parent_id = ?, name = ?, updated_at = ? WHERE id = ?;

-- name: ReparentFolders :exec
UPDATE folder SET parent_id = sqlc.narg(to_parent) WHERE workspace_id = sqlc.arg(workspace_id) AND parent_id = sqlc.arg(from_parent);

-- name: ReparentNotebooks :exec
UPDATE notebook SET folder_id = sqlc.narg(to_folder) WHERE workspace_id = sqlc.arg(workspace_id) AND folder_id = sqlc.arg(from_folder);

-- name: DeleteFolder :exec
DELETE FROM folder WHERE workspace_id = ? AND id = ?;

-- name: GetNotebook :one
SELECT * FROM notebook WHERE workspace_id = ? AND id = ?;

-- name: ListNotebooks :many
SELECT * FROM notebook WHERE workspace_id = ? ORDER BY updated_at DESC, id DESC;

-- name: CreateNotebook :one
INSERT INTO notebook (workspace_id, folder_id, title, params, created_by, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: UpdateNotebook :exec
UPDATE notebook SET folder_id = ?, title = ?, params = ?, updated_at = ? WHERE id = ?;

-- name: TouchNotebook :exec
UPDATE notebook SET updated_at = ? WHERE id = ?;

-- name: DeleteNotebook :exec
DELETE FROM notebook WHERE workspace_id = ? AND id = ?;

-- name: GetCell :one
SELECT * FROM cell WHERE notebook_id = ? AND id = ?;

-- name: ListCells :many
SELECT * FROM cell WHERE notebook_id = ? ORDER BY position, id;

-- name: CreateCell :one
INSERT INTO cell (notebook_id, position, kind, name, key, content, config, analysis_id, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: UpdateCell :exec
UPDATE cell SET position = ?, kind = ?, name = ?, key = ?, content = ?, config = ?, analysis_id = ?, updated_at = ?
WHERE id = ?;

-- name: SetCellPosition :exec
UPDATE cell SET position = ? WHERE id = ?;

-- name: DeleteCell :exec
DELETE FROM cell WHERE id = ?;

-- name: ListCellsByAnalysis :many
SELECT * FROM cell WHERE analysis_id = ? ORDER BY id;

-- name: ClearCellAnalysis :exec
UPDATE cell SET analysis_id = NULL WHERE analysis_id = ?;

-- name: GetCellInWorkspace :one
SELECT * FROM cell c WHERE c.id = sqlc.arg(id)
    AND c.notebook_id IN (SELECT n.id FROM notebook n WHERE n.workspace_id = sqlc.arg(workspace_id));

-- name: SetCellAnalysis :exec
UPDATE cell SET analysis_id = ? WHERE id = ?;

-- name: CreateRevision :one
INSERT INTO cell_revision (notebook_id, cell_id, action, kind, position, name, key, content, config, via, created_by, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: GetRevision :one
SELECT * FROM cell_revision WHERE notebook_id = ? AND id = ?;

-- name: LatestRevision :one
SELECT * FROM cell_revision WHERE cell_id = ? ORDER BY created_at DESC, id DESC LIMIT 1;

-- name: ListRevisions :many
SELECT * FROM cell_revision WHERE notebook_id = ? ORDER BY created_at DESC, id DESC LIMIT ?;

-- name: PruneRevisions :exec
DELETE FROM cell_revision
WHERE cell_revision.notebook_id = sqlc.arg(notebook_id) AND cell_revision.id NOT IN (
    SELECT r.id FROM cell_revision r WHERE r.notebook_id = sqlc.arg(notebook_id)
    ORDER BY r.created_at DESC, r.id DESC LIMIT sqlc.arg(keep)
);

-- name: ListWorkspaceSQLCells :many
SELECT cell.content, notebook.title AS notebook_title
FROM cell JOIN notebook ON notebook.id = cell.notebook_id
WHERE notebook.workspace_id = ? AND cell.kind = 'sql' AND cell.content != ''
ORDER BY notebook.title, cell.notebook_id, cell.position;
