-- name: CreateDNSProvider :one
INSERT INTO dns_providers (
    id, kind, name, encrypted_token, status, last_verified_at, created_by, created_at, updated_at
) VALUES (
    sqlc.arg(id), sqlc.arg(kind), sqlc.arg(name), sqlc.arg(encrypted_token), 'active',
    sqlc.arg(created_at)::timestamptz, sqlc.narg(created_by),
    sqlc.arg(created_at)::timestamptz, sqlc.arg(created_at)::timestamptz
)
RETURNING *;

-- name: ListDNSProviders :many
SELECT * FROM dns_providers
ORDER BY name;

-- name: GetDNSProvider :one
SELECT * FROM dns_providers
WHERE id = $1;

-- name: UpdateDNSProviderName :one
UPDATE dns_providers
SET name = sqlc.arg(name), updated_at = sqlc.arg(updated_at)::timestamptz
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: UpdateDNSProviderToken :one
UPDATE dns_providers
SET encrypted_token = sqlc.arg(encrypted_token), status = 'active', last_error = '',
    last_verified_at = sqlc.arg(verified_at)::timestamptz, updated_at = sqlc.arg(verified_at)::timestamptz
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: RecordDNSProviderVerification :one
UPDATE dns_providers
SET status = sqlc.arg(status), last_error = sqlc.arg(last_error),
    last_verified_at = sqlc.arg(verified_at)::timestamptz
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: DeleteDNSProvider :execrows
DELETE FROM dns_providers
WHERE id = $1;

-- name: CreateDNSRecord :one
INSERT INTO dns_records (domain_id, dns_provider_id, zone_id, provider_record_id, type, name, content, created_at, updated_at)
VALUES (sqlc.arg(domain_id), sqlc.arg(dns_provider_id), sqlc.arg(zone_id), sqlc.arg(provider_record_id),
        sqlc.arg(type), sqlc.arg(name), sqlc.arg(content), sqlc.arg(created_at)::timestamptz, sqlc.arg(created_at)::timestamptz)
RETURNING *;

-- name: ListDomainDNSRecords :many
SELECT * FROM dns_records
WHERE domain_id = $1
ORDER BY type, content;

-- name: ListOrphanDNSRecords :many
SELECT * FROM dns_records
WHERE domain_id IS NULL
ORDER BY created_at
LIMIT $1;

-- name: UpdateDNSRecordContent :exec
UPDATE dns_records
SET content = sqlc.arg(content), updated_at = sqlc.arg(updated_at)::timestamptz
WHERE id = sqlc.arg(id);

-- name: DeleteDNSRecord :exec
DELETE FROM dns_records
WHERE id = $1;
