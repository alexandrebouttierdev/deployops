-- Canaux et livraisons de notifications (spécification §16, ADR-013).

-- +goose Up
CREATE TABLE notification_channels (
    id               uuid        PRIMARY KEY,
    kind             text        NOT NULL,
    name             text        NOT NULL,
    -- Réglages lisibles (URL, conversation, destinataires) : jamais de secret.
    settings         jsonb       NOT NULL DEFAULT '{}',
    -- Jeton ou secret de signature chiffré (contexte notification_channel:<id>:secret).
    encrypted_secret bytea,
    events           text[]      NOT NULL,
    enabled          boolean     NOT NULL DEFAULT true,
    last_status      text        NOT NULL DEFAULT '',
    last_error       text        NOT NULL DEFAULT '',
    last_sent_at     timestamptz,
    created_by       uuid        REFERENCES users (id) ON DELETE SET NULL,
    created_at       timestamptz NOT NULL,
    updated_at       timestamptz NOT NULL,
    CONSTRAINT notification_channels_kind_valid   CHECK (kind IN ('gotify', 'telegram', 'email', 'webhook')),
    CONSTRAINT notification_channels_name_valid   CHECK (char_length(name) BETWEEN 1 AND 100),
    CONSTRAINT notification_channels_status_valid CHECK (last_status IN ('', 'ok', 'failed')),
    CONSTRAINT notification_channels_events_set   CHECK (cardinality(events) > 0)
);

CREATE UNIQUE INDEX notification_channels_name_key ON notification_channels (lower(name));

CREATE TABLE notification_deliveries (
    id          uuid        PRIMARY KEY,
    channel_id  uuid        NOT NULL REFERENCES notification_channels (id) ON DELETE CASCADE,
    event_type  text        NOT NULL,
    -- Titre, texte et lien de l'événement : aucun secret (ADR-013).
    payload     jsonb       NOT NULL,
    dedup_key   text        NOT NULL,
    status      text        NOT NULL DEFAULT 'pending',
    attempts    integer     NOT NULL DEFAULT 0,
    last_error  text        NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL,
    updated_at  timestamptz NOT NULL,
    sent_at     timestamptz,
    CONSTRAINT notification_deliveries_status_valid CHECK (status IN ('pending', 'sent', 'failed', 'skipped')),
    CONSTRAINT notification_deliveries_dedup UNIQUE (channel_id, dedup_key)
);

CREATE INDEX notification_deliveries_pending_idx ON notification_deliveries (created_at) WHERE status = 'pending';
CREATE INDEX notification_deliveries_created_idx ON notification_deliveries (created_at);

-- +goose Down
DROP TABLE notification_deliveries;
DROP TABLE notification_channels;
