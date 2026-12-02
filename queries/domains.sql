-- name: LockApplicationEnvironment :one
-- Sérialise les changements de domaines d'un environnement (domaine principal).
SELECT application_id FROM application_environments
WHERE application_id = $1 AND environment = $2
FOR UPDATE;

-- name: CreateDomain :one
INSERT INTO domains (
    id, application_id, environment, hostname, target_port, tls, redirect_https,
    is_primary, redirect_to_primary, dns_provider_id, manage_dns, created_by,
    created_at, updated_at
) VALUES (
    sqlc.arg(id), sqlc.arg(application_id), sqlc.arg(environment), sqlc.arg(hostname),
    sqlc.arg(target_port), sqlc.arg(tls), sqlc.arg(redirect_https), sqlc.arg(is_primary),
    sqlc.arg(redirect_to_primary), sqlc.narg(dns_provider_id), sqlc.arg(manage_dns),
    sqlc.narg(created_by), sqlc.arg(created_at)::timestamptz, sqlc.arg(created_at)::timestamptz
)
RETURNING *;

-- name: GetDomain :one
SELECT * FROM domains
WHERE id = $1;

-- name: ListEnvironmentDomains :many
SELECT * FROM domains
WHERE application_id = $1 AND environment = $2
ORDER BY is_primary DESC, hostname;

-- name: ListApplicationDomains :many
SELECT * FROM domains
WHERE application_id = $1
ORDER BY environment, is_primary DESC, hostname;

-- name: ListAllDomains :many
SELECT * FROM domains
ORDER BY application_id, environment, hostname;

-- name: UpdateDomain :one
UPDATE domains
SET target_port         = sqlc.arg(target_port),
    tls                 = sqlc.arg(tls),
    redirect_https      = sqlc.arg(redirect_https),
    redirect_to_primary = sqlc.arg(redirect_to_primary),
    dns_provider_id     = sqlc.narg(dns_provider_id),
    manage_dns          = sqlc.arg(manage_dns),
    zone_id             = CASE WHEN dns_provider_id IS DISTINCT FROM sqlc.narg(dns_provider_id) THEN '' ELSE zone_id END,
    updated_at          = sqlc.arg(updated_at)::timestamptz
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: ClearPrimaryDomain :exec
UPDATE domains
SET is_primary = false, updated_at = sqlc.arg(updated_at)::timestamptz
WHERE application_id = sqlc.arg(application_id) AND environment = sqlc.arg(environment) AND is_primary;

-- name: SetPrimaryDomain :one
UPDATE domains
SET is_primary = true, redirect_to_primary = false, updated_at = sqlc.arg(updated_at)::timestamptz
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: DeleteDomain :execrows
DELETE FROM domains
WHERE id = $1;

-- name: RecordDomainDNSCheck :one
UPDATE domains
SET dns_status = sqlc.arg(dns_status), dns_detail = sqlc.arg(dns_detail),
    dns_checked_at = sqlc.arg(checked_at)::timestamptz
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: SetDomainZone :exec
UPDATE domains
SET zone_id = sqlc.arg(zone_id)
WHERE id = sqlc.arg(id);

-- name: ListDomainEnvironments :many
-- Environnements ayant des domaines (réconciliation des routes).
SELECT DISTINCT application_id, environment FROM domains;
