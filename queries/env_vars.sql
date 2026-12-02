-- name: ListEnvVars :many
SELECT * FROM application_env_vars
WHERE application_id = $1 AND environment = $2
ORDER BY key;

-- name: UpsertEnvVar :one
INSERT INTO application_env_vars (application_id, environment, key, value, encrypted_value, is_secret, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, sqlc.arg(at)::timestamptz, sqlc.arg(at)::timestamptz)
ON CONFLICT (application_id, environment, key) DO UPDATE
SET value           = EXCLUDED.value,
    encrypted_value = EXCLUDED.encrypted_value,
    is_secret       = EXCLUDED.is_secret,
    updated_at      = EXCLUDED.updated_at
RETURNING *;

-- name: DeleteEnvVar :execrows
DELETE FROM application_env_vars
WHERE application_id = $1 AND environment = $2 AND key = $3;

-- name: ApplicationEnvironmentExists :one
SELECT EXISTS (
    SELECT 1 FROM application_environments
    WHERE application_id = $1 AND environment = $2
);

-- name: ListSecretEnvVars :many
-- Pour la commande reencrypt (ADR-005).
SELECT id, application_id, environment, key, encrypted_value
FROM application_env_vars
WHERE is_secret
ORDER BY id;

-- name: ReplaceEnvVarSecret :execrows
UPDATE application_env_vars
SET encrypted_value = sqlc.arg(new_value)
WHERE id = sqlc.arg(id)
  AND encrypted_value = sqlc.arg(old_value);
