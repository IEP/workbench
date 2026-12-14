-- name: GetUser :one
SELECT * FROM app_user WHERE id = ?;

-- name: GetUserByUsername :one
SELECT * FROM app_user WHERE username = ?;

-- name: GetUserByOIDCSubject :one
SELECT * FROM app_user WHERE oidc_subject = ?;

-- name: ListUsers :many
SELECT * FROM app_user ORDER BY username;

-- name: CreateUser :one
INSERT INTO app_user (username, display_name, password_hash, oidc_subject, is_admin, disabled, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: UpdateUser :exec
UPDATE app_user
SET display_name = ?, password_hash = ?, oidc_subject = ?, is_admin = ?, disabled = ?
WHERE id = ?;

-- name: DeleteUser :exec
DELETE FROM app_user WHERE id = ?;

-- name: CountActiveAdmins :one
SELECT count(*) FROM app_user WHERE is_admin AND NOT disabled AND id <> ?;

-- name: CountPasswordLogins :one
SELECT count(*) FROM app_user WHERE password_hash IS NOT NULL AND NOT disabled;

-- name: CreateSession :one
INSERT INTO user_session (user_id, token_hash, created_at, expires_at, last_seen_at, user_agent)
VALUES (?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: GetSessionByTokenHash :one
SELECT * FROM user_session WHERE token_hash = ?;

-- name: TouchSession :exec
UPDATE user_session SET last_seen_at = ? WHERE id = ?;

-- name: DeleteSessionByTokenHash :exec
DELETE FROM user_session WHERE token_hash = ?;

-- name: DeleteSessionsForUser :exec
DELETE FROM user_session WHERE user_id = ? AND token_hash <> ?;

-- name: DeleteExpiredSessions :exec
DELETE FROM user_session WHERE expires_at < ?;

-- name: CreateToken :one
INSERT INTO api_token (user_id, name, secret_hash, scope, workspace_id, created_at, expires_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: GetToken :one
SELECT * FROM api_token WHERE id = ?;

-- name: ListActiveTokens :many
SELECT * FROM api_token WHERE user_id = ? AND revoked_at IS NULL ORDER BY created_at DESC, id DESC;

-- name: RevokeToken :exec
UPDATE api_token SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL;

-- name: RevokeTokensForUser :exec
UPDATE api_token SET revoked_at = ? WHERE user_id = ? AND revoked_at IS NULL;

-- name: TouchToken :exec
UPDATE api_token SET last_used_at = ? WHERE id = ?;

-- name: CreateProviderKey :one
INSERT INTO provider_key (user_id, provider, label, model, base_url, key_enc, key_last4, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: GetProviderKey :one
SELECT * FROM provider_key WHERE id = ?;

-- name: ListProviderKeys :many
SELECT * FROM provider_key WHERE user_id = ? ORDER BY created_at, id;

-- name: DeleteProviderKey :exec
DELETE FROM provider_key WHERE id = ?;

-- name: SetProviderKeyEnc :exec
UPDATE provider_key SET key_enc = ? WHERE id = ?;
