-- name: GetWebhookTarget :one
SELECT a.id, a.encrypted_webhook_secret, a.webhook_secret_updated_at,
       r.external_id AS repository_external_id, c.provider
FROM applications a
JOIN repositories r ON r.id = a.repository_id
JOIN git_connections c ON c.id = r.git_connection_id
WHERE a.id = $1;

-- name: SetWebhookSecret :execrows
UPDATE applications
SET encrypted_webhook_secret  = sqlc.arg(encrypted_secret),
    webhook_secret_updated_at = sqlc.arg(at)::timestamptz
WHERE id = sqlc.arg(id);

-- name: InsertWebhookDelivery :one
-- Renvoie la ligne insérée, ou rien si la livraison existe déjà.
INSERT INTO webhook_deliveries (
    application_id, provider, delivery_id, event, ref, commit_sha, status, reason, environments, received_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT (provider, delivery_id) DO NOTHING
RETURNING *;

-- name: GetWebhookDeliveryByProviderID :one
SELECT * FROM webhook_deliveries
WHERE provider = $1 AND delivery_id = $2;

-- name: GetWebhookDelivery :one
SELECT * FROM webhook_deliveries
WHERE id = $1;

-- name: MarkWebhookDeliveryProcessed :execrows
UPDATE webhook_deliveries
SET processed_at = sqlc.arg(at)::timestamptz
WHERE id = sqlc.arg(id) AND processed_at IS NULL;

-- name: ListWebhookDeliveries :many
SELECT * FROM webhook_deliveries
WHERE application_id = $1
ORDER BY received_at DESC
LIMIT $2;

-- name: ListWebhookSecrets :many
-- Pour la commande reencrypt (ADR-005).
SELECT id, encrypted_webhook_secret FROM applications
WHERE encrypted_webhook_secret IS NOT NULL
ORDER BY id;

-- name: ReplaceWebhookSecret :execrows
UPDATE applications
SET encrypted_webhook_secret = sqlc.arg(new_secret)
WHERE id = sqlc.arg(id)
  AND encrypted_webhook_secret = sqlc.arg(old_secret);
