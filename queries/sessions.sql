-- name: CreateSession :one
-- Les dates viennent de l'horloge applicative (domaine session).
INSERT INTO sessions (user_id, token_hash, created_at, last_seen_at, expires_at)
VALUES ($1, $2, $3, $4, $5)
RETURNING *;

-- name: GetSessionByTokenHash :one
-- Renvoie la session quel que soit son état : le domaine décide si elle est active.
SELECT * FROM sessions
WHERE token_hash = $1;

-- name: TouchSession :exec
UPDATE sessions
SET last_seen_at = sqlc.arg(seen_at)::timestamptz
WHERE id = sqlc.arg(id)
  AND last_seen_at < sqlc.arg(seen_at)::timestamptz;

-- name: RevokeSession :execrows
UPDATE sessions
SET revoked_at = sqlc.arg(revoked_at)::timestamptz
WHERE id = sqlc.arg(id)
  AND revoked_at IS NULL;

-- name: RevokeUserSessions :execrows
UPDATE sessions
SET revoked_at = sqlc.arg(revoked_at)::timestamptz
WHERE user_id = sqlc.arg(user_id)
  AND revoked_at IS NULL;

-- name: PurgeSessions :execrows
-- Supprime les sessions terminées avant cutoff (expiration, révocation) ou
-- inactives depuis idle_cutoff.
DELETE FROM sessions
WHERE expires_at <= sqlc.arg(cutoff)::timestamptz
   OR revoked_at <= sqlc.arg(cutoff)::timestamptz
   OR last_seen_at <= sqlc.arg(idle_cutoff)::timestamptz;
