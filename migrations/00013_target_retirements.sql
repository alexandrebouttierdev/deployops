-- Retrait d'une cible (application ou environnement) : la ligne reste, et
-- donc l'identifiant Compose, tant que les routes et les conteneurs n'ont
-- pas été arrêtés. Les volumes nommés ne sont pas supprimés.

-- +goose Up
ALTER TABLE applications
    ADD COLUMN retiring_at timestamptz;

ALTER TABLE application_environments
    ADD COLUMN retiring_at timestamptz;

CREATE TABLE target_retirements (
    id             uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    application_id uuid        NOT NULL REFERENCES applications (id) ON DELETE CASCADE,
    environment    text        NOT NULL,
    slug           text        NOT NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT target_retirements_target_key UNIQUE (application_id, environment),
    CONSTRAINT target_retirements_env_valid CHECK (environment IN ('development', 'staging', 'production'))
);

CREATE INDEX target_retirements_created_idx ON target_retirements (created_at, id);

-- +goose Down
DROP TABLE target_retirements;
ALTER TABLE application_environments DROP COLUMN retiring_at;
ALTER TABLE applications DROP COLUMN retiring_at;
