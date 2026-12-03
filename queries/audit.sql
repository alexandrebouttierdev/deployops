-- name: InsertAuditLog :exec
INSERT INTO audit_logs (
    occurred_at, actor_id, actor_email, action, resource_type, resource_id, outcome, status_code,
    client_ip, request_id, details
) VALUES (
    sqlc.arg(occurred_at)::timestamptz, sqlc.narg(actor_id), sqlc.arg(actor_email), sqlc.arg(action),
    sqlc.arg(resource_type), sqlc.arg(resource_id), sqlc.arg(outcome), sqlc.arg(status_code),
    sqlc.arg(client_ip), sqlc.arg(request_id), sqlc.arg(details)
);

-- name: ListAuditLogs :many
SELECT * FROM audit_logs
WHERE (sqlc.narg(actor_id)::uuid IS NULL OR actor_id = sqlc.narg(actor_id)::uuid)
  AND (sqlc.arg(action)::text = '' OR action = sqlc.arg(action)::text OR action LIKE sqlc.arg(action)::text || '.%')
  AND (sqlc.arg(resource_type)::text = '' OR resource_type = sqlc.arg(resource_type)::text)
  AND (sqlc.arg(resource_id)::text = '' OR resource_id = sqlc.arg(resource_id)::text)
ORDER BY occurred_at DESC, id DESC
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);

-- name: CountAuditLogs :one
SELECT count(*) FROM audit_logs
WHERE (sqlc.narg(actor_id)::uuid IS NULL OR actor_id = sqlc.narg(actor_id)::uuid)
  AND (sqlc.arg(action)::text = '' OR action = sqlc.arg(action)::text OR action LIKE sqlc.arg(action)::text || '.%')
  AND (sqlc.arg(resource_type)::text = '' OR resource_type = sqlc.arg(resource_type)::text)
  AND (sqlc.arg(resource_id)::text = '' OR resource_id = sqlc.arg(resource_id)::text);

-- name: DeleteAuditLogsBefore :execrows
DELETE FROM audit_logs
WHERE occurred_at < $1;
