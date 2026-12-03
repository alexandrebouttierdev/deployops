-- name: CreateUser :one
INSERT INTO users (email, password_hash, role)
VALUES ($1, $2, $3)
RETURNING *;

-- name: GetUserByID :one
SELECT * FROM users
WHERE id = $1;

-- name: GetUserByEmail :one
SELECT * FROM users
WHERE lower(email) = lower(sqlc.arg(email));

-- name: LockAdministratorBootstrap :exec
-- Verrou consultatif de transaction : sérialise la création de
-- l'administrateur initial (ADR-004).
SELECT pg_advisory_xact_lock(hashtextextended('deployops.bootstrap_administrator', 0));

-- name: AdministratorExists :one
SELECT EXISTS (
    SELECT 1 FROM users WHERE role = 'administrator'
);

-- name: ListUsers :many
SELECT * FROM users
ORDER BY lower(email);

-- name: ListPendingPasswordTokens :many
-- Expiration du lien non utilisé le plus récent de chaque compte.
SELECT user_id, max(expires_at)::timestamptz AS expires_at
FROM user_password_tokens
WHERE used_at IS NULL
GROUP BY user_id;

-- name: CreateInvitedUser :one
-- Compte sans mot de passe : il sera choisi avec le lien d'activation.
INSERT INTO users (email, role, created_at, updated_at)
VALUES (sqlc.arg(email), sqlc.arg(role), sqlc.arg(at)::timestamptz, sqlc.arg(at)::timestamptz)
RETURNING *;

-- name: GetUserByIDForUpdate :one
SELECT * FROM users
WHERE id = $1
FOR UPDATE;

-- name: CountOtherActiveAdministrators :one
-- Administrateurs capables de se connecter, hors user_id.
SELECT count(*) FROM users
WHERE role = 'administrator'
  AND disabled_at IS NULL
  AND password_hash IS NOT NULL
  AND id <> sqlc.arg(user_id);

-- name: UpdateUserAccess :one
UPDATE users
SET role = sqlc.arg(role), disabled_at = sqlc.narg(disabled_at), updated_at = sqlc.arg(at)::timestamptz
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: SetUserPassword :exec
UPDATE users
SET password_hash = sqlc.arg(password_hash), updated_at = sqlc.arg(at)::timestamptz
WHERE id = sqlc.arg(id);

-- name: DeleteUser :execrows
DELETE FROM users
WHERE id = $1;

-- name: DeleteUnusedPasswordTokens :exec
DELETE FROM user_password_tokens
WHERE user_id = $1
  AND used_at IS NULL;

-- name: CreatePasswordToken :exec
INSERT INTO user_password_tokens (id, user_id, purpose, token_hash, created_by, created_at, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: GetPasswordTokenByHash :one
SELECT * FROM user_password_tokens
WHERE token_hash = $1;

-- name: UsePasswordToken :execrows
UPDATE user_password_tokens
SET used_at = sqlc.arg(used_at)::timestamptz
WHERE id = sqlc.arg(id)
  AND used_at IS NULL
  AND expires_at > sqlc.arg(used_at)::timestamptz;

-- name: RevokeOtherUserSessions :execrows
-- Toutes les sessions de l'utilisateur sauf keep (nil : aucune exception).
UPDATE sessions
SET revoked_at = sqlc.arg(revoked_at)::timestamptz
WHERE user_id = sqlc.arg(user_id)
  AND revoked_at IS NULL
  AND id IS DISTINCT FROM sqlc.narg(keep)::uuid;
