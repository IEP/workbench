-- name: ListEntities :many
SELECT * FROM entity WHERE workspace_id = ? ORDER BY code;

-- name: GetEntity :one
SELECT * FROM entity WHERE workspace_id = ? AND code = ?;

-- name: PutEntity :exec
INSERT INTO entity (workspace_id, code, name, kind) VALUES (?, ?, ?, ?)
ON CONFLICT (workspace_id, code) DO UPDATE SET name = excluded.name, kind = excluded.kind;

-- name: DeleteEntity :execrows
DELETE FROM entity WHERE workspace_id = ? AND code = ?;

-- name: ListEntityAliases :many
SELECT * FROM entity_alias WHERE workspace_id = ? ORDER BY code, alias_key, ifnull(source, '');

-- name: AddEntityAlias :exec
INSERT INTO entity_alias (workspace_id, code, alias, alias_key, source) VALUES (?, ?, ?, ?, ?);

-- name: DeleteEntityAlias :execrows
DELETE FROM entity_alias WHERE workspace_id = ? AND alias_key = ? AND ifnull(source, '') = ifnull(sqlc.narg(source), '');

-- name: ListEntityGroups :many
SELECT * FROM entity_group WHERE workspace_id = ? ORDER BY name;

-- name: PutEntityGroup :exec
INSERT INTO entity_group (workspace_id, name, title) VALUES (?, ?, ?)
ON CONFLICT (workspace_id, name) DO UPDATE SET title = excluded.title;

-- name: DeleteEntityGroup :execrows
DELETE FROM entity_group WHERE workspace_id = ? AND name = ?;

-- name: ListGroupMembers :many
SELECT * FROM group_member WHERE workspace_id = ? ORDER BY group_name, code, ifnull(from_year, -1000000);

-- name: AddGroupMember :exec
INSERT INTO group_member (workspace_id, group_name, code, from_year, to_year) VALUES (?, ?, ?, ?, ?);

-- name: DeleteGroupMember :execrows
DELETE FROM group_member WHERE workspace_id = ? AND group_name = ? AND code = ?;

-- name: GetEntityRegistryRevision :one
SELECT revision FROM entity_registry_revision WHERE workspace_id = ?;
