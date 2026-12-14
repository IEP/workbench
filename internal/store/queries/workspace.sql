-- name: GetWorkspace :one
SELECT * FROM workspace WHERE id = ?;

-- name: CountWorkspacesWithSlug :one
SELECT count(*) FROM workspace WHERE slug = ?;

-- name: CreateWorkspace :one
INSERT INTO workspace (slug, name, created_at) VALUES (?, ?, ?)
RETURNING id;

-- name: UpdateWorkspace :exec
UPDATE workspace SET slug = ?, name = ? WHERE id = ?;

-- name: DeleteWorkspace :exec
DELETE FROM workspace WHERE id = ?;

-- name: GetMembership :one
SELECT * FROM membership WHERE workspace_id = ? AND user_id = ?;

-- name: ListMembershipsOfUser :many
SELECT * FROM membership WHERE user_id = ? ORDER BY workspace_id;

-- name: ListMembers :many
SELECT m.user_id, m.role, u.username, u.display_name
FROM membership m JOIN app_user u ON u.id = m.user_id
WHERE m.workspace_id = ?
ORDER BY u.username;

-- name: PutMembership :exec
INSERT INTO membership (workspace_id, user_id, role) VALUES (?, ?, ?)
ON CONFLICT (workspace_id, user_id) DO UPDATE SET role = excluded.role;

-- name: DeleteMembership :exec
DELETE FROM membership WHERE workspace_id = ? AND user_id = ?;

-- name: CountOtherOwners :one
SELECT count(*) FROM membership WHERE workspace_id = ? AND role = 'owner' AND user_id <> ?;

-- name: CountOtherMembers :one
SELECT count(*) FROM membership WHERE workspace_id = ? AND user_id <> ?;
