-- Webhooks Git (ADR-006) : secret par application, chiffré avec le contexte
-- webhook:<application_id>:secret (ADR-005), et livraisons dédupliquées.

-- +goose Up
ALTER TABLE applications
    ADD COLUMN encrypted_webhook_secret  bytea,
    ADD COLUMN webhook_secret_updated_at timestamptz,
    ADD CONSTRAINT applications_webhook_secret_set
        CHECK (encrypted_webhook_secret IS NULL OR octet_length(encrypted_webhook_secret) > 0);

CREATE TABLE webhook_deliveries (
    id             uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    application_id uuid        NOT NULL REFERENCES applications (id) ON DELETE CASCADE,
    provider       text        NOT NULL,
    -- Identifiant de livraison du fournisseur (X-GitHub-Delivery, X-Gitlab-Event-UUID).
    delivery_id    text        NOT NULL,
    event          text        NOT NULL,
    ref            text        NOT NULL DEFAULT '',
    commit_sha     text        NOT NULL DEFAULT '',
    status         text        NOT NULL,
    reason         text        NOT NULL DEFAULT '',
    -- Environnements à déployer (auto_deploy sur la branche poussée).
    environments   text[]      NOT NULL DEFAULT '{}',
    received_at    timestamptz NOT NULL,
    processed_at   timestamptz,
    CONSTRAINT webhook_deliveries_provider_valid CHECK (provider IN ('github', 'gitlab')),
    CONSTRAINT webhook_deliveries_status_valid   CHECK (status IN ('accepted', 'ignored')),
    CONSTRAINT webhook_deliveries_delivery_set   CHECK (delivery_id <> '' AND char_length(delivery_id) <= 200),
    CONSTRAINT webhook_deliveries_delivery_key   UNIQUE (provider, delivery_id)
);

CREATE INDEX webhook_deliveries_application_idx ON webhook_deliveries (application_id, received_at DESC);
-- Livraisons acceptées en attente de traitement (réconciliation, ADR-003).
CREATE INDEX webhook_deliveries_pending_idx ON webhook_deliveries (received_at)
    WHERE status = 'accepted' AND processed_at IS NULL;

-- +goose Down
DROP TABLE webhook_deliveries;
ALTER TABLE applications
    DROP CONSTRAINT applications_webhook_secret_set,
    DROP COLUMN webhook_secret_updated_at,
    DROP COLUMN encrypted_webhook_secret;
