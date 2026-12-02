-- name: CreateGitConnection :one
INSERT INTO git_connections (
    id, provider, name, api_url, external_account_id, account_login,
    encrypted_token, token_expires_at, status, last_verified_at, created_by,
    created_at, updated_at
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, 'active', $9, $10, $9, $9
)
RETURNING *;

-- name: ListGitConnections :many
SELECT * FROM git_connections
ORDER BY name, created_at;

-- name: GetGitConnection :one
SELECT * FROM git_connections
WHERE id = $1;

-- name: UpdateGitConnectionName :one
UPDATE git_connections
SET name = sqlc.arg(name), updated_at = sqlc.arg(updated_at)::timestamptz
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: UpdateGitConnectionToken :one
UPDATE git_connections
SET encrypted_token  = sqlc.arg(encrypted_token),
    token_expires_at = sqlc.narg(token_expires_at),
    account_login    = sqlc.arg(account_login),
    status           = 'active',
    last_error       = '',
    last_verified_at = sqlc.arg(verified_at)::timestamptz,
    updated_at       = sqlc.arg(verified_at)::timestamptz
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: RecordGitConnectionVerification :one
UPDATE git_connections
SET status           = sqlc.arg(status),
    last_error       = sqlc.arg(last_error),
    token_expires_at = COALESCE(sqlc.narg(token_expires_at), token_expires_at),
    account_login    = COALESCE(NULLIF(sqlc.arg(account_login)::text, ''), account_login),
    last_verified_at = sqlc.arg(verified_at)::timestamptz
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: DeleteGitConnection :execrows
DELETE FROM git_connections
WHERE id = $1;

-- name: ListGitConnectionTokens :many
-- Pour la commande reencrypt (ADR-005).
SELECT id, encrypted_token FROM git_connections
ORDER BY id;

-- name: ReplaceGitConnectionToken :execrows
-- Rechiffrement : ne remplace que si la valeur n'a pas changé entre-temps.
UPDATE git_connections
SET encrypted_token = sqlc.arg(new_token)
WHERE id = sqlc.arg(id)
  AND encrypted_token = sqlc.arg(old_token);
