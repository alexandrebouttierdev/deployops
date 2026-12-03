-- name: EnsureCertificate :exec
INSERT INTO certificates (domain_id, updated_at)
VALUES (sqlc.arg(domain_id), sqlc.arg(updated_at)::timestamptz)
ON CONFLICT (domain_id) DO NOTHING;

-- name: GetCertificate :one
SELECT * FROM certificates
WHERE domain_id = $1;

-- name: ListCertificates :many
SELECT domain_id, status, not_before, not_after, issuer, last_error, failures, next_attempt_at, updated_at
FROM certificates
WHERE domain_id = ANY(sqlc.arg(domain_ids)::uuid[]);

-- name: ListCertificatesToIssue :many
-- Domaines TLS sans certificat utilisable ou expirant bientôt, tentative échue.
SELECT d.id
FROM domains d
LEFT JOIN certificates c ON c.domain_id = d.id
WHERE d.tls <> 'none'
  AND (c.not_after IS NULL OR c.not_after < sqlc.arg(renew_before)::timestamptz)
  AND (c.next_attempt_at IS NULL OR c.next_attempt_at <= sqlc.arg(now)::timestamptz)
ORDER BY c.not_after NULLS FIRST
LIMIT sqlc.arg(max_items);

-- name: ListUsableCertificates :many
SELECT domain_id, certificate_pem, encrypted_private_key
FROM certificates
WHERE certificate_pem <> '' AND not_after > sqlc.arg(now)::timestamptz;

-- name: StoreIssuedCertificate :exec
INSERT INTO certificates (
    domain_id, status, not_before, not_after, issuer, certificate_pem, encrypted_private_key,
    last_error, failures, next_attempt_at, updated_at
) VALUES (
    sqlc.arg(domain_id), 'valid', sqlc.arg(not_before)::timestamptz, sqlc.arg(not_after)::timestamptz,
    sqlc.arg(issuer), sqlc.arg(certificate_pem), sqlc.arg(encrypted_private_key), '', 0, NULL,
    sqlc.arg(updated_at)::timestamptz
)
ON CONFLICT (domain_id) DO UPDATE
SET status = 'valid', not_before = EXCLUDED.not_before, not_after = EXCLUDED.not_after,
    issuer = EXCLUDED.issuer, certificate_pem = EXCLUDED.certificate_pem,
    encrypted_private_key = EXCLUDED.encrypted_private_key, last_error = '', failures = 0,
    next_attempt_at = NULL, updated_at = EXCLUDED.updated_at;

-- name: RecordCertificateFailure :one
-- Le certificat précédent reste « valid » tant qu'il n'a pas expiré.
INSERT INTO certificates (domain_id, status, last_error, failures, next_attempt_at, updated_at)
VALUES (sqlc.arg(domain_id), 'failed', sqlc.arg(last_error), 1, sqlc.arg(next_attempt_at)::timestamptz, sqlc.arg(now)::timestamptz)
ON CONFLICT (domain_id) DO UPDATE
SET status = CASE WHEN certificates.not_after > sqlc.arg(now)::timestamptz THEN 'valid' ELSE 'failed' END,
    last_error = EXCLUDED.last_error,
    failures = certificates.failures + 1,
    next_attempt_at = EXCLUDED.next_attempt_at,
    updated_at = EXCLUDED.updated_at
RETURNING failures;

-- name: SetCertificateNextAttempt :exec
UPDATE certificates SET next_attempt_at = sqlc.arg(next_attempt_at)::timestamptz
WHERE domain_id = sqlc.arg(domain_id);

-- name: ResetCertificateSchedule :exec
UPDATE certificates SET next_attempt_at = NULL, failures = 0
WHERE domain_id = $1;

-- name: DeleteCertificate :exec
DELETE FROM certificates
WHERE domain_id = $1;

-- name: GetACMEAccount :one
SELECT * FROM acme_accounts
WHERE directory_url = $1;

-- name: CreateACMEAccount :exec
INSERT INTO acme_accounts (id, directory_url, email, encrypted_private_key, account_uri, created_at)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (directory_url) DO NOTHING;

-- name: UpdateACMEAccount :exec
UPDATE acme_accounts SET account_uri = $2, email = $3
WHERE id = $1;

-- name: PutHTTPChallenge :exec
INSERT INTO acme_http_challenges (token, key_authorization, expires_at)
VALUES ($1, $2, $3)
ON CONFLICT (token) DO UPDATE SET key_authorization = EXCLUDED.key_authorization, expires_at = EXCLUDED.expires_at;

-- name: GetHTTPChallenge :one
SELECT key_authorization FROM acme_http_challenges
WHERE token = $1 AND expires_at > sqlc.arg(now)::timestamptz;

-- name: DeleteHTTPChallenge :exec
DELETE FROM acme_http_challenges
WHERE token = $1;

-- name: PurgeHTTPChallenges :execrows
DELETE FROM acme_http_challenges
WHERE expires_at <= $1;

-- name: ListExpiringCertificates :many
-- Certificats expirant avant la date donnée (avertissements, ADR-013).
SELECT d.id, d.hostname, c.not_after::timestamptz AS not_after
FROM domains d
JOIN certificates c ON c.domain_id = d.id
WHERE d.tls <> 'none' AND c.not_after IS NOT NULL AND c.not_after < sqlc.arg(before)::timestamptz
ORDER BY c.not_after
LIMIT sqlc.arg(max_items);
