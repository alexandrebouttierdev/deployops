-- name: CreateApplication :one
INSERT INTO applications (
    slug, name, description, repository_id, build_context, dockerfile_path,
    container_port, health_check_path, created_by
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
RETURNING *;

-- name: GetApplication :one
SELECT a.*,
       r.git_connection_id, r.external_id AS repository_external_id,
       r.full_name AS repository_full_name, r.default_branch AS repository_default_branch,
       r.web_url AS repository_web_url, r.clone_url AS repository_clone_url
FROM applications a
JOIN repositories r ON r.id = a.repository_id
WHERE a.id = $1;

-- name: ListApplications :many
SELECT a.*,
       r.git_connection_id, r.external_id AS repository_external_id,
       r.full_name AS repository_full_name, r.default_branch AS repository_default_branch,
       r.web_url AS repository_web_url, r.clone_url AS repository_clone_url
FROM applications a
JOIN repositories r ON r.id = a.repository_id
WHERE a.retiring_at IS NULL
  AND (sqlc.arg(search)::text = ''
   OR strpos(lower(a.name), lower(sqlc.arg(search)::text)) > 0
   OR strpos(a.slug, lower(sqlc.arg(search)::text)) > 0)
ORDER BY lower(a.name), a.slug
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);

-- name: CountApplications :one
SELECT count(*) FROM applications a
WHERE a.retiring_at IS NULL
  AND (sqlc.arg(search)::text = ''
   OR strpos(lower(a.name), lower(sqlc.arg(search)::text)) > 0
   OR strpos(a.slug, lower(sqlc.arg(search)::text)) > 0);

-- name: UpdateApplication :one
UPDATE applications
SET name              = sqlc.arg(name),
    description       = sqlc.arg(description),
    build_context     = sqlc.arg(build_context),
    dockerfile_path   = sqlc.arg(dockerfile_path),
    container_port    = sqlc.arg(container_port),
    health_check_path = sqlc.arg(health_check_path),
    updated_at        = sqlc.arg(updated_at)::timestamptz
WHERE id = sqlc.arg(id)
RETURNING id;

-- name: DeleteApplication :one
DELETE FROM applications
WHERE id = $1
RETURNING repository_id;

-- name: DeleteRepositoryIfUnused :exec
DELETE FROM repositories r
WHERE r.id = $1
  AND NOT EXISTS (SELECT 1 FROM applications a WHERE a.repository_id = r.id);

-- name: ListApplicationEnvironments :many
SELECT * FROM application_environments
WHERE application_id = ANY(sqlc.arg(application_ids)::uuid[])
  AND retiring_at IS NULL
ORDER BY application_id,
         array_position(ARRAY['development', 'staging', 'production'], environment);

-- name: UpsertApplicationEnvironment :exec
INSERT INTO application_environments (application_id, environment, branch, auto_deploy, created_at, updated_at)
VALUES ($1, $2, $3, $4, sqlc.arg(at)::timestamptz, sqlc.arg(at)::timestamptz)
ON CONFLICT (application_id, environment) DO UPDATE
SET branch      = EXCLUDED.branch,
    auto_deploy = EXCLUDED.auto_deploy,
    updated_at  = EXCLUDED.updated_at;

-- name: CountApplicationEnvironments :one
SELECT count(*) FROM application_environments
WHERE application_id = $1;

-- name: DeleteApplicationEnvironment :execrows
DELETE FROM application_environments
WHERE application_id = $1 AND environment = $2;

-- name: LockApplication :one
-- Sérialise les modifications d'environnements d'une application.
SELECT id FROM applications
WHERE id = $1
FOR UPDATE;
