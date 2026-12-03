-- Valeurs chiffrées des tables sans requête de rechiffrement dédiée
-- (commande reencrypt, ADR-005). Chaque remplacement n'a lieu que si la
-- valeur n'a pas changé entre-temps.

-- name: ListDNSProviderTokens :many
SELECT id, encrypted_token FROM dns_providers
ORDER BY id;

-- name: ReplaceDNSProviderToken :execrows
UPDATE dns_providers
SET encrypted_token = sqlc.arg(new_token)
WHERE id = sqlc.arg(id)
  AND encrypted_token = sqlc.arg(old_token);

-- name: ListCertificateKeys :many
SELECT domain_id, encrypted_private_key::bytea AS encrypted_private_key FROM certificates
WHERE encrypted_private_key IS NOT NULL
ORDER BY domain_id;

-- name: ReplaceCertificateKey :execrows
UPDATE certificates
SET encrypted_private_key = sqlc.arg(new_key)
WHERE domain_id = sqlc.arg(domain_id)
  AND encrypted_private_key = sqlc.arg(old_key);

-- name: ListACMEAccountKeys :many
SELECT id, encrypted_private_key FROM acme_accounts
ORDER BY id;

-- name: ReplaceACMEAccountKey :execrows
UPDATE acme_accounts
SET encrypted_private_key = sqlc.arg(new_key)
WHERE id = sqlc.arg(id)
  AND encrypted_private_key = sqlc.arg(old_key);

-- name: ListNotificationChannelSecrets :many
SELECT id, encrypted_secret::bytea AS encrypted_secret FROM notification_channels
WHERE encrypted_secret IS NOT NULL
ORDER BY id;

-- name: ReplaceNotificationChannelSecret :execrows
UPDATE notification_channels
SET encrypted_secret = sqlc.arg(new_secret)
WHERE id = sqlc.arg(id)
  AND encrypted_secret = sqlc.arg(old_secret);
