-- name: InsertDeployment :one
INSERT INTO deployments (
    id, application_id, environment, status, trigger, triggered_by, webhook_delivery_id,
    source_deployment_id, branch, commit_sha, commit_message, image_ref, image_digest, config,
    queued_at, updated_at
) VALUES (
    $1, $2, $3, 'queued', $4, $5, $6, $7, $8, $9, $10, $11, $12, $13,
    sqlc.arg(queued_at)::timestamptz, sqlc.arg(queued_at)::timestamptz
)
ON CONFLICT (webhook_delivery_id, environment) DO NOTHING
RETURNING id;

-- name: InsertDeploymentStep :exec
INSERT INTO deployment_steps (deployment_id, name, position, status)
VALUES ($1, $2, $3, $4);

-- name: GetDeployment :one
SELECT * FROM deployments
WHERE id = $1;

-- name: ListDeploymentSteps :many
SELECT * FROM deployment_steps
WHERE deployment_id = ANY(sqlc.arg(deployment_ids)::uuid[])
ORDER BY deployment_id, position;

-- name: ListDeployments :many
SELECT * FROM deployments
WHERE application_id = sqlc.arg(application_id)
  AND (sqlc.arg(environment)::text = '' OR environment = sqlc.arg(environment)::text)
ORDER BY queued_at DESC, id
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);

-- name: CountDeployments :one
SELECT count(*) FROM deployments
WHERE application_id = sqlc.arg(application_id)
  AND (sqlc.arg(environment)::text = '' OR environment = sqlc.arg(environment)::text);

-- name: ListRecentDeployments :many
-- Historique de toute l'instance, toutes applications (tableau de bord).
SELECT sqlc.embed(d), a.name AS application_name, a.slug AS application_slug
FROM deployments d
JOIN applications a ON a.id = d.application_id
WHERE sqlc.arg(environment)::text = '' OR d.environment = sqlc.arg(environment)::text
ORDER BY d.queued_at DESC, d.id
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);

-- name: CountRecentDeployments :one
SELECT count(*) FROM deployments
WHERE sqlc.arg(environment)::text = '' OR environment = sqlc.arg(environment)::text;

-- name: TransitionDeployment :execrows
-- Transition conditionnelle : n'agit que si l'état courant est from_status.
UPDATE deployments
SET status        = sqlc.arg(to_status),
    started_at    = CASE WHEN sqlc.arg(to_status) = 'preparing' THEN sqlc.arg(at)::timestamptz ELSE started_at END,
    finished_at   = CASE WHEN sqlc.arg(to_status) IN ('succeeded', 'failed', 'cancelled', 'blocked') THEN sqlc.arg(at)::timestamptz ELSE finished_at END,
    error_summary = CASE WHEN sqlc.arg(error_summary)::text <> '' THEN sqlc.arg(error_summary)::text ELSE error_summary END,
    updated_at    = sqlc.arg(at)::timestamptz
WHERE id = sqlc.arg(id) AND status = sqlc.arg(from_status)
  AND (cancel_requested_at IS NULL OR sqlc.arg(to_status) IN ('cancelled', 'failed', 'blocked'));

-- name: SetDeploymentImage :exec
UPDATE deployments
SET image_ref = $2, image_digest = $3, updated_at = sqlc.arg(at)::timestamptz
WHERE id = $1;

-- name: SetDeploymentCommit :exec
UPDATE deployments
SET commit_message = $2, updated_at = sqlc.arg(at)::timestamptz
WHERE id = $1;

-- name: SetDeploymentCompose :exec
UPDATE deployments
SET compose_file = $2, updated_at = sqlc.arg(at)::timestamptz
WHERE id = $1;

-- name: TouchDeployment :one
UPDATE deployments SET updated_at = sqlc.arg(at)::timestamptz WHERE id = $1
RETURNING (cancel_requested_at IS NOT NULL)::boolean AS cancel_requested;

-- name: UpdateDeploymentStep :exec
UPDATE deployment_steps
SET status        = sqlc.arg(status),
    started_at    = CASE WHEN sqlc.arg(status) = 'running' THEN sqlc.arg(at)::timestamptz ELSE started_at END,
    ended_at      = CASE WHEN sqlc.arg(status) IN ('succeeded', 'failed', 'skipped', 'cancelled') THEN sqlc.arg(at)::timestamptz ELSE ended_at END,
    error_summary = sqlc.arg(error_summary)
WHERE deployment_id = sqlc.arg(deployment_id) AND name = sqlc.arg(name);

-- name: CancelPendingSteps :exec
UPDATE deployment_steps
SET status = sqlc.arg(status), ended_at = sqlc.arg(at)::timestamptz
WHERE deployment_id = sqlc.arg(deployment_id) AND status IN ('pending', 'running');

-- name: RequestDeploymentCancel :one
UPDATE deployments
SET cancel_requested_at = CASE WHEN status IN ('succeeded', 'failed', 'cancelled', 'blocked')
        THEN cancel_requested_at ELSE COALESCE(cancel_requested_at, sqlc.arg(at)::timestamptz) END,
    updated_at = CASE WHEN status IN ('succeeded', 'failed', 'cancelled', 'blocked')
        THEN updated_at ELSE sqlc.arg(at)::timestamptz END
WHERE id = sqlc.arg(id)
RETURNING status;

-- name: ListQueuedDeploymentsBefore :many
SELECT id FROM deployments
WHERE status = 'queued' AND updated_at < sqlc.arg(before)::timestamptz
ORDER BY queued_at
LIMIT 100;

-- name: ListStaleActiveDeployments :many
SELECT id, status FROM deployments
WHERE status IN ('preparing', 'building', 'scanning', 'deploying', 'verifying')
  AND updated_at < sqlc.arg(before)::timestamptz
ORDER BY updated_at
LIMIT 100;

-- name: LastSucceededDeployment :one
SELECT * FROM deployments
WHERE application_id = $1 AND environment = $2 AND status = 'succeeded'
ORDER BY finished_at DESC
LIMIT 1;

-- name: ListRetainedImages :many
-- Images à conserver : les N derniers déploiements réussis par
-- (application, environnement), et celles des déploiements en cours (une
-- image construite n'est pas encore utilisée par un conteneur).
SELECT DISTINCT image_digest FROM (
    SELECT image_digest,
           row_number() OVER (PARTITION BY application_id, environment ORDER BY finished_at DESC) AS rank
    FROM deployments
    WHERE status = 'succeeded' AND image_digest <> ''
) ranked
WHERE rank <= sqlc.arg(keep)::int
UNION
SELECT image_digest FROM deployments
WHERE status NOT IN ('succeeded', 'failed', 'cancelled', 'blocked') AND image_digest <> '';

-- name: LockDeploymentTarget :exec
-- Verrou de session : un seul déploiement actif par (application, environnement).
SELECT pg_advisory_lock(hashtextextended(sqlc.arg(application_id)::text || ':' || sqlc.arg(environment)::text, 42));

-- name: UnlockDeploymentTarget :exec
SELECT pg_advisory_unlock(hashtextextended(sqlc.arg(application_id)::text || ':' || sqlc.arg(environment)::text, 42));

-- name: NextLogSeq :one
SELECT COALESCE(max(seq), 0)::int FROM deployment_logs WHERE deployment_id = $1;

-- name: InsertDeploymentLogs :copyfrom
INSERT INTO deployment_logs (deployment_id, seq, step, stream, line, created_at)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: ListDeploymentLogs :many
SELECT * FROM deployment_logs
WHERE deployment_id = $1 AND seq > sqlc.arg(after)::int
ORDER BY seq
LIMIT sqlc.arg(page_limit);

-- name: DeleteLogsBefore :execrows
DELETE FROM deployment_logs WHERE created_at < sqlc.arg(before)::timestamptz;

-- name: ListAcceptedUnprocessedDeliveries :many
SELECT id FROM webhook_deliveries
WHERE status = 'accepted' AND processed_at IS NULL AND received_at < sqlc.arg(before)::timestamptz
ORDER BY received_at
LIMIT 100;
