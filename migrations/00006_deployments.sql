-- Déploiements, étapes et logs (ADR-009).

-- +goose Up
CREATE TABLE deployments (
    id                   uuid        PRIMARY KEY,
    application_id       uuid        NOT NULL,
    environment          text        NOT NULL,
    status               text        NOT NULL DEFAULT 'queued',
    trigger              text        NOT NULL,
    triggered_by         uuid        REFERENCES users (id) ON DELETE SET NULL,
    webhook_delivery_id  uuid        REFERENCES webhook_deliveries (id) ON DELETE SET NULL,
    source_deployment_id uuid        REFERENCES deployments (id) ON DELETE SET NULL,
    branch               text        NOT NULL DEFAULT '',
    commit_sha           text        NOT NULL,
    commit_message       text        NOT NULL DEFAULT '',
    image_ref            text        NOT NULL DEFAULT '',
    image_digest         text        NOT NULL DEFAULT '',
    -- Configuration figée de l'application (deployment.Config).
    config               jsonb       NOT NULL,
    compose_file         text        NOT NULL DEFAULT '',
    error_summary        text        NOT NULL DEFAULT '',
    queued_at            timestamptz NOT NULL,
    started_at           timestamptz,
    finished_at          timestamptz,
    cancel_requested_at  timestamptz,
    updated_at           timestamptz NOT NULL,
    CONSTRAINT deployments_environment_fk
        FOREIGN KEY (application_id, environment)
        REFERENCES application_environments (application_id, environment) ON DELETE CASCADE,
    CONSTRAINT deployments_status_valid CHECK (status IN
        ('queued', 'preparing', 'building', 'scanning', 'blocked', 'deploying', 'verifying', 'succeeded', 'failed', 'cancelled')),
    CONSTRAINT deployments_trigger_valid CHECK (trigger IN ('webhook', 'manual', 'redeploy')),
    CONSTRAINT deployments_commit_set    CHECK (commit_sha <> ''),
    CONSTRAINT deployments_digest_valid  CHECK (image_digest = '' OR image_digest ~ '^sha256:[0-9a-f]{64}$'),
    -- Un webhook crée au plus un déploiement par environnement.
    CONSTRAINT deployments_delivery_env_key UNIQUE (webhook_delivery_id, environment)
);

CREATE INDEX deployments_history_idx ON deployments (application_id, environment, queued_at DESC);
CREATE INDEX deployments_pending_idx ON deployments (status, updated_at)
    WHERE status NOT IN ('succeeded', 'failed', 'cancelled', 'blocked');

CREATE TABLE deployment_steps (
    deployment_id uuid        NOT NULL REFERENCES deployments (id) ON DELETE CASCADE,
    name          text        NOT NULL,
    position      smallint    NOT NULL,
    status        text        NOT NULL DEFAULT 'pending',
    started_at    timestamptz,
    ended_at      timestamptz,
    error_summary text        NOT NULL DEFAULT '',
    PRIMARY KEY (deployment_id, name),
    CONSTRAINT deployment_steps_name_valid   CHECK (name IN ('prepare', 'clone', 'build', 'scan', 'deploy', 'verify')),
    CONSTRAINT deployment_steps_status_valid CHECK (status IN ('pending', 'running', 'succeeded', 'failed', 'skipped', 'cancelled'))
);

CREATE TABLE deployment_logs (
    deployment_id uuid        NOT NULL REFERENCES deployments (id) ON DELETE CASCADE,
    seq           integer     NOT NULL,
    step          text        NOT NULL,
    stream        text        NOT NULL,
    line          text        NOT NULL,
    created_at    timestamptz NOT NULL,
    PRIMARY KEY (deployment_id, seq),
    CONSTRAINT deployment_logs_stream_valid CHECK (stream IN ('stdout', 'stderr', 'system'))
);

CREATE INDEX deployment_logs_created_idx ON deployment_logs (created_at);

-- +goose Down
DROP TABLE deployment_logs;
DROP TABLE deployment_steps;
DROP TABLE deployments;
