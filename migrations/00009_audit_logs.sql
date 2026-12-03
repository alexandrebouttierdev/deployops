-- Journal d'audit des actions sensibles (spécification §17).

-- +goose Up
CREATE TABLE audit_logs (
    id            bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    occurred_at   timestamptz NOT NULL,
    actor_id      uuid        REFERENCES users (id) ON DELETE SET NULL,
    -- Copié : reste lisible après la suppression de l'utilisateur.
    actor_email   text        NOT NULL DEFAULT '',
    action        text        NOT NULL,
    resource_type text        NOT NULL DEFAULT '',
    resource_id   text        NOT NULL DEFAULT '',
    outcome       text        NOT NULL,
    status_code   integer     NOT NULL,
    client_ip     text        NOT NULL DEFAULT '',
    request_id    text        NOT NULL DEFAULT '',
    -- Identifiants non sensibles uniquement (jamais de corps de requête).
    details       jsonb       NOT NULL DEFAULT '{}',
    CONSTRAINT audit_logs_outcome_valid CHECK (outcome IN ('success', 'denied', 'failure')),
    CONSTRAINT audit_logs_action_set    CHECK (action <> '')
);

CREATE INDEX audit_logs_occurred_idx ON audit_logs (occurred_at DESC, id DESC);
CREATE INDEX audit_logs_actor_idx ON audit_logs (actor_id, occurred_at DESC);
CREATE INDEX audit_logs_resource_idx ON audit_logs (resource_type, resource_id, occurred_at DESC);

-- +goose Down
DROP TABLE audit_logs;
