-- Connexions Git et dépôts sélectionnés (ADR-006). Le token est chiffré par
-- l'application (ADR-005) avec le contexte git_connection:<id>:token.

-- +goose Up
CREATE TABLE git_connections (
    id                  uuid        PRIMARY KEY,
    provider            text        NOT NULL,
    name                text        NOT NULL,
    api_url             text        NOT NULL,
    credential_kind     text        NOT NULL DEFAULT 'access_token',
    external_account_id text        NOT NULL,
    account_login       text        NOT NULL,
    encrypted_token     bytea       NOT NULL,
    token_expires_at    timestamptz,
    status              text        NOT NULL DEFAULT 'active',
    last_verified_at    timestamptz NOT NULL,
    -- Message public, jamais de secret ni de réponse brute du fournisseur.
    last_error          text        NOT NULL DEFAULT '',
    created_by          uuid        REFERENCES users (id) ON DELETE SET NULL,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT git_connections_provider_valid   CHECK (provider IN ('github', 'gitlab')),
    CONSTRAINT git_connections_name_valid       CHECK (btrim(name) <> '' AND char_length(name) <= 100),
    CONSTRAINT git_connections_api_url_valid    CHECK (api_url ~ '^https?://'),
    CONSTRAINT git_connections_credential_valid CHECK (credential_kind IN ('access_token')),
    CONSTRAINT git_connections_status_valid     CHECK (status IN ('active', 'invalid')),
    CONSTRAINT git_connections_token_set        CHECK (octet_length(encrypted_token) > 0),
    CONSTRAINT git_connections_account_key      UNIQUE (provider, api_url, external_account_id)
);

CREATE TABLE repositories (
    id                uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    git_connection_id uuid        NOT NULL REFERENCES git_connections (id) ON DELETE RESTRICT,
    external_id       text        NOT NULL,
    full_name         text        NOT NULL,
    default_branch    text        NOT NULL,
    clone_url         text        NOT NULL,
    web_url           text        NOT NULL,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT repositories_external_key UNIQUE (git_connection_id, external_id),
    CONSTRAINT repositories_full_name_set CHECK (full_name <> '')
);

-- +goose Down
DROP TABLE repositories;
DROP TABLE git_connections;
