-- name: MarkApplicationRetiring :one
UPDATE applications
SET retiring_at = sqlc.arg(at)::timestamptz
WHERE id = sqlc.arg(id) AND retiring_at IS NULL
RETURNING id, slug;

-- name: ListLiveEnvironments :many
SELECT environment FROM application_environments
WHERE application_id = $1 AND retiring_at IS NULL
ORDER BY environment;

-- name: MarkEnvironmentRetiring :execrows
UPDATE application_environments
SET retiring_at = sqlc.arg(at)::timestamptz
WHERE application_id = sqlc.arg(application_id)
  AND environment = sqlc.arg(environment)
  AND retiring_at IS NULL;

-- name: InsertTargetRetirement :one
INSERT INTO target_retirements (application_id, environment, slug, created_at)
VALUES ($1, $2, $3, sqlc.arg(at)::timestamptz)
RETURNING id, application_id, environment, slug, created_at;

-- name: GetTargetRetirement :one
SELECT id, application_id, environment, slug, created_at
FROM target_retirements
WHERE id = $1;

-- name: ListTargetRetirements :many
SELECT id, application_id, environment, slug, created_at
FROM target_retirements
ORDER BY created_at, id;

-- name: DeleteTargetRetirement :one
DELETE FROM target_retirements
WHERE id = $1
RETURNING application_id, environment;

-- name: DeleteRetiredEnvironment :exec
DELETE FROM application_environments
WHERE application_id = $1 AND environment = $2;

-- name: CountTargetRetirements :one
SELECT count(*) FROM target_retirements
WHERE application_id = $1;

-- name: DeleteRetiredApplication :execrows
DELETE FROM applications
WHERE id = $1 AND retiring_at IS NOT NULL;

-- name: EnvironmentIsRetiring :one
SELECT (retiring_at IS NOT NULL)::boolean AS retiring
FROM application_environments
WHERE application_id = $1 AND environment = $2;

-- name: ApplicationIsRetiring :one
SELECT (retiring_at IS NOT NULL)::boolean AS retiring
FROM applications
WHERE id = $1;
