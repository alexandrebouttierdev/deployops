-- Domaines, fournisseurs DNS, enregistrements gérés et certificats ACME
-- (ADR-010, ADR-011).

-- +goose Up
CREATE TABLE dns_providers (
    id               uuid        PRIMARY KEY,
    kind             text        NOT NULL,
    name             text        NOT NULL,
    -- Jeton d'API chiffré (ADR-005, contexte dns_provider:<id>:token).
    encrypted_token  bytea       NOT NULL,
    status           text        NOT NULL DEFAULT 'active',
    last_error       text        NOT NULL DEFAULT '',
    last_verified_at timestamptz,
    created_by       uuid        REFERENCES users (id) ON DELETE SET NULL,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT dns_providers_name_key     UNIQUE (name),
    CONSTRAINT dns_providers_kind_valid   CHECK (kind IN ('cloudflare')),
    CONSTRAINT dns_providers_status_valid CHECK (status IN ('active', 'invalid')),
    CONSTRAINT dns_providers_name_valid   CHECK (btrim(name) <> '' AND char_length(name) <= 100),
    CONSTRAINT dns_providers_token_set    CHECK (octet_length(encrypted_token) > 0)
);

CREATE TABLE domains (
    id                  uuid        PRIMARY KEY,
    application_id      uuid        NOT NULL,
    environment         text        NOT NULL,
    hostname            text        NOT NULL,
    target_port         integer     NOT NULL,
    tls                 text        NOT NULL,
    redirect_https      boolean     NOT NULL,
    is_primary          boolean     NOT NULL DEFAULT false,
    redirect_to_primary boolean     NOT NULL DEFAULT false,
    dns_provider_id     uuid        REFERENCES dns_providers (id) ON DELETE RESTRICT,
    manage_dns          boolean     NOT NULL DEFAULT false,
    zone_id             text        NOT NULL DEFAULT '',
    dns_status          text        NOT NULL DEFAULT 'unknown',
    dns_detail          text        NOT NULL DEFAULT '',
    dns_checked_at      timestamptz,
    created_by          uuid        REFERENCES users (id) ON DELETE SET NULL,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT domains_environment_fk
        FOREIGN KEY (application_id, environment)
        REFERENCES application_environments (application_id, environment) ON DELETE CASCADE,
    CONSTRAINT domains_hostname_key   UNIQUE (hostname),
    -- Même grammaire que route.ValidHostname (contrôle de dernier recours).
    CONSTRAINT domains_hostname_valid CHECK (
        char_length(hostname) <= 253
        AND hostname ~ '^(\*\.)?([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
    CONSTRAINT domains_port_valid     CHECK (target_port BETWEEN 1 AND 65535),
    CONSTRAINT domains_tls_valid      CHECK (tls IN ('none', 'http01', 'dns01')),
    CONSTRAINT domains_https_needs_tls CHECK (NOT redirect_https OR tls <> 'none'),
    CONSTRAINT domains_wildcard_rules CHECK (hostname NOT LIKE '*.%' OR (tls = 'dns01' AND NOT is_primary)),
    CONSTRAINT domains_provider_needed CHECK ((tls <> 'dns01' AND NOT manage_dns) OR dns_provider_id IS NOT NULL),
    CONSTRAINT domains_primary_redirect CHECK (NOT (is_primary AND redirect_to_primary)),
    CONSTRAINT domains_dns_status_valid CHECK (dns_status IN ('unknown', 'ok', 'mismatch', 'unresolved', 'error'))
);

-- Au plus un domaine principal par environnement.
CREATE UNIQUE INDEX domains_primary_key ON domains (application_id, environment) WHERE is_primary;
CREATE INDEX domains_environment_idx ON domains (application_id, environment);
CREATE INDEX domains_dns_provider_idx ON domains (dns_provider_id) WHERE dns_provider_id IS NOT NULL;

-- Enregistrements créés par DeployOps chez le fournisseur : seuls ceux-ci
-- sont modifiés ou supprimés. domain_id devient NULL quand le domaine
-- disparaît ; la tâche dns:cleanup supprime alors l'enregistrement.
CREATE TABLE dns_records (
    id                 uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    domain_id          uuid        REFERENCES domains (id) ON DELETE SET NULL,
    dns_provider_id    uuid        NOT NULL REFERENCES dns_providers (id) ON DELETE RESTRICT,
    zone_id            text        NOT NULL,
    provider_record_id text        NOT NULL,
    type               text        NOT NULL,
    name               text        NOT NULL,
    content            text        NOT NULL,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT dns_records_provider_record_key UNIQUE (dns_provider_id, provider_record_id),
    CONSTRAINT dns_records_type_valid CHECK (type IN ('A', 'AAAA'))
);

CREATE INDEX dns_records_domain_idx ON dns_records (domain_id);
CREATE INDEX dns_records_orphan_idx ON dns_records (created_at) WHERE domain_id IS NULL;

CREATE TABLE certificates (
    domain_id             uuid        PRIMARY KEY REFERENCES domains (id) ON DELETE CASCADE,
    status                text        NOT NULL DEFAULT 'pending',
    not_before            timestamptz,
    not_after             timestamptz,
    issuer                text        NOT NULL DEFAULT '',
    -- Chaîne publique en clair ; clé privée chiffrée (certificate:<domaine>:key).
    certificate_pem       text        NOT NULL DEFAULT '',
    encrypted_private_key bytea,
    last_error            text        NOT NULL DEFAULT '',
    failures              integer     NOT NULL DEFAULT 0,
    next_attempt_at       timestamptz,
    updated_at            timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT certificates_status_valid CHECK (status IN ('pending', 'valid', 'failed')),
    CONSTRAINT certificates_material CHECK (
        (certificate_pem = '' AND encrypted_private_key IS NULL AND not_after IS NULL)
        OR (certificate_pem <> '' AND octet_length(encrypted_private_key) > 0 AND not_after IS NOT NULL))
);

CREATE INDEX certificates_schedule_idx ON certificates (not_after, next_attempt_at);

CREATE TABLE acme_accounts (
    id                    uuid        PRIMARY KEY,
    directory_url         text        NOT NULL,
    email                 text        NOT NULL DEFAULT '',
    -- Clé du compte chiffrée (acme_account:<id>:key).
    encrypted_private_key bytea       NOT NULL,
    account_uri           text        NOT NULL DEFAULT '',
    created_at            timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT acme_accounts_directory_key UNIQUE (directory_url)
);

-- Réponses aux défis HTTP-01, servies par l'API.
CREATE TABLE acme_http_challenges (
    token             text        PRIMARY KEY,
    key_authorization text        NOT NULL,
    expires_at        timestamptz NOT NULL,
    CONSTRAINT acme_http_challenges_token_valid CHECK (token ~ '^[A-Za-z0-9_-]{16,255}$')
);

CREATE INDEX acme_http_challenges_expiry_idx ON acme_http_challenges (expires_at);

-- +goose Down
DROP TABLE acme_http_challenges;
DROP TABLE acme_accounts;
DROP TABLE certificates;
DROP TABLE dns_records;
DROP TABLE domains;
DROP TABLE dns_providers;
