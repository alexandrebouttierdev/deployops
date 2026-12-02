-- Variables d'environnement par application et environnement (ADR-005, ADR-007).
-- Une variable secrète n'a que encrypted_value (contexte
-- application_env_var:<application_id>:<environment>:<key>) ; une variable
-- ordinaire n'a que value.

-- +goose Up
CREATE TABLE application_env_vars (
    id              uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    application_id  uuid        NOT NULL,
    environment     text        NOT NULL,
    key             text        NOT NULL,
    value           text,
    encrypted_value bytea,
    is_secret       boolean     NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT application_env_vars_environment_fk
        FOREIGN KEY (application_id, environment)
        REFERENCES application_environments (application_id, environment) ON DELETE CASCADE,
    CONSTRAINT application_env_vars_key_unique UNIQUE (application_id, environment, key),
    CONSTRAINT application_env_vars_key_valid  CHECK (key ~ '^[A-Za-z_][A-Za-z0-9_]{0,127}$'),
    CONSTRAINT application_env_vars_storage    CHECK (
        (is_secret AND value IS NULL AND encrypted_value IS NOT NULL AND octet_length(encrypted_value) > 0)
        OR (NOT is_secret AND value IS NOT NULL AND encrypted_value IS NULL)
    )
);

-- +goose Down
DROP TABLE application_env_vars;
