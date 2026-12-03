-- name: CreateNotificationChannel :one
INSERT INTO notification_channels (
    id, kind, name, settings, encrypted_secret, events, enabled, created_by, created_at, updated_at
) VALUES (
    sqlc.arg(id), sqlc.arg(kind), sqlc.arg(name), sqlc.arg(settings), sqlc.narg(encrypted_secret), sqlc.arg(events)::text[],
    sqlc.arg(enabled), sqlc.narg(created_by), sqlc.arg(created_at)::timestamptz, sqlc.arg(created_at)::timestamptz
)
RETURNING *;

-- name: ListNotificationChannels :many
SELECT * FROM notification_channels
ORDER BY lower(name);

-- name: ListSubscribedNotificationChannels :many
SELECT id FROM notification_channels
WHERE enabled AND sqlc.arg(event_type)::text = ANY (events)
ORDER BY id;

-- name: GetNotificationChannel :one
SELECT * FROM notification_channels
WHERE id = $1;

-- name: UpdateNotificationChannel :one
UPDATE notification_channels
SET name = sqlc.arg(name), settings = sqlc.arg(settings), events = sqlc.arg(events)::text[], enabled = sqlc.arg(enabled),
    encrypted_secret = CASE WHEN sqlc.arg(replace_secret)::boolean THEN sqlc.narg(encrypted_secret) ELSE encrypted_secret END,
    updated_at = sqlc.arg(updated_at)::timestamptz
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: RecordNotificationChannelResult :exec
UPDATE notification_channels
SET last_status = sqlc.arg(last_status), last_error = sqlc.arg(last_error), last_sent_at = sqlc.arg(sent_at)::timestamptz
WHERE id = sqlc.arg(id);

-- name: DeleteNotificationChannel :execrows
DELETE FROM notification_channels
WHERE id = $1;

-- name: CreateNotificationDelivery :one
-- An existing delivery of the same key returns no row (deduplication).
INSERT INTO notification_deliveries (id, channel_id, event_type, payload, dedup_key, created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(channel_id), sqlc.arg(event_type), sqlc.arg(payload), sqlc.arg(dedup_key),
        sqlc.arg(created_at)::timestamptz, sqlc.arg(created_at)::timestamptz)
ON CONFLICT (channel_id, dedup_key) DO NOTHING
RETURNING id;

-- name: GetNotificationDelivery :one
SELECT * FROM notification_deliveries
WHERE id = $1;

-- name: RecordNotificationDelivery :exec
UPDATE notification_deliveries
SET status = sqlc.arg(status), attempts = attempts + 1, last_error = sqlc.arg(last_error),
    updated_at = sqlc.arg(at)::timestamptz,
    sent_at = CASE WHEN sqlc.arg(status) = 'sent' THEN sqlc.arg(at)::timestamptz ELSE sent_at END
WHERE id = sqlc.arg(id);

-- name: SkipNotificationDelivery :exec
UPDATE notification_deliveries
SET status = 'skipped', last_error = sqlc.arg(reason), updated_at = sqlc.arg(at)::timestamptz
WHERE id = sqlc.arg(id) AND status = 'pending';

-- name: ListStalePendingNotificationDeliveries :many
SELECT id FROM notification_deliveries
WHERE status = 'pending' AND updated_at < sqlc.arg(before)::timestamptz
ORDER BY created_at
LIMIT sqlc.arg(max_rows);

-- name: ListNotificationDeliveries :many
SELECT * FROM notification_deliveries
WHERE channel_id = $1
ORDER BY created_at DESC
LIMIT $2;

-- name: DeleteNotificationDeliveriesBefore :execrows
DELETE FROM notification_deliveries
WHERE created_at < sqlc.arg(before)::timestamptz;
