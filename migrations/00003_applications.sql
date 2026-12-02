-- Applications et environnements logiques (ADR-007).

-- +goose Up
CREATE TABLE applications (
    id                uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    slug              text        NOT NULL,
    name              text        NOT NULL,
    description       text        NOT NULL DEFAULT '',
    repository_id     uuid        NOT NULL REFERENCES repositories (id) ON DELETE RESTRICT,
    build_context     text        NOT NULL DEFAULT '.',
    dockerfile_path   text        NOT NULL DEFAULT 'Dockerfile',
    container_port    integer     NOT NULL,
    health_check_path text        NOT NULL DEFAULT '',
    created_by        uuid        REFERENCES users (id) ON DELETE SET NULL,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT applications_slug_key        UNIQUE (slug),
    CONSTRAINT applications_slug_valid      CHECK (slug ~ '^[a-z][a-z0-9-]{1,38}[a-z0-9]$' AND slug NOT LIKE '%--%'),
    CONSTRAINT applications_name_valid      CHECK (btrim(name) <> '' AND char_length(name) <= 100),
    CONSTRAINT applications_description_len CHECK (char_length(description) <= 500),
    CONSTRAINT applications_port_valid      CHECK (container_port BETWEEN 1 AND 65535)
);

CREATE INDEX applications_repository_id_idx ON applications (repository_id);
CREATE INDEX applications_name_idx ON applications (lower(name));

CREATE TABLE application_environments (
    application_id uuid        NOT NULL REFERENCES applications (id) ON DELETE CASCADE,
    environment    text        NOT NULL,
    branch         text        NOT NULL,
    auto_deploy    boolean     NOT NULL DEFAULT false,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (application_id, environment),
    CONSTRAINT application_environments_env_valid CHECK (environment IN ('development', 'staging', 'production')),
    CONSTRAINT application_environments_branch_set CHECK (branch <> '')
);

-- Recherche des environnements suivant une branche (webhooks).
CREATE INDEX application_environments_branch_idx ON application_environments (branch);

-- +goose Down
DROP TABLE application_environments;
DROP TABLE applications;
