-- Analyses de sécurité, constats, SBOM et Security Gate (ADR-012).

-- +goose Up
CREATE TABLE security_policies (
    application_id uuid        PRIMARY KEY REFERENCES applications (id) ON DELETE CASCADE,
    -- security.Policy (mode, scanners, required_scanners, max_findings, block_on_secrets).
    policy         jsonb       NOT NULL,
    updated_by     uuid        REFERENCES users (id) ON DELETE SET NULL,
    updated_at     timestamptz NOT NULL
);

ALTER TABLE deployments
    ADD COLUMN gate_status     text  NOT NULL DEFAULT '',
    ADD COLUMN gate_summary    text  NOT NULL DEFAULT '',
    -- Politique appliquée, copiée à l'évaluation.
    ADD COLUMN security_policy jsonb,
    -- Chemin de la SBOM sous DEPLOYOPS_DATA_DIR/reports, vide si aucune.
    ADD COLUMN sbom_path       text  NOT NULL DEFAULT '',
    ADD CONSTRAINT deployments_gate_status_valid CHECK (gate_status IN ('', 'passed', 'warning', 'failed'));

CREATE TABLE security_scans (
    deployment_id   uuid        NOT NULL REFERENCES deployments (id) ON DELETE CASCADE,
    scanner         text        NOT NULL,
    version         text        NOT NULL DEFAULT '',
    status          text        NOT NULL,
    started_at      timestamptz NOT NULL,
    finished_at     timestamptz NOT NULL,
    -- Nombre de constats par sévérité, avant plafonnement.
    counts          jsonb       NOT NULL DEFAULT '{}',
    findings_stored integer     NOT NULL DEFAULT 0,
    components      integer     NOT NULL DEFAULT 0,
    error_summary   text        NOT NULL DEFAULT '',
    PRIMARY KEY (deployment_id, scanner),
    CONSTRAINT security_scans_scanner_valid CHECK (scanner IN ('semgrep', 'gitleaks', 'hadolint', 'trivy', 'grype', 'syft')),
    CONSTRAINT security_scans_status_valid  CHECK (status IN ('succeeded', 'failed', 'skipped'))
);

CREATE TABLE security_findings (
    id            bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    deployment_id uuid        NOT NULL REFERENCES deployments (id) ON DELETE CASCADE,
    scanner       text        NOT NULL,
    category      text        NOT NULL,
    severity      text        NOT NULL,
    -- 0 = critical … 4 = info, pour trier.
    severity_rank smallint    NOT NULL,
    rule_id       text        NOT NULL DEFAULT '',
    title         text        NOT NULL DEFAULT '',
    component     text        NOT NULL DEFAULT '',
    version       text        NOT NULL DEFAULT '',
    fixed_version text        NOT NULL DEFAULT '',
    location      text        NOT NULL DEFAULT '',
    reference     text        NOT NULL DEFAULT '',
    created_at    timestamptz NOT NULL,
    CONSTRAINT security_findings_category_valid CHECK (category IN ('vulnerability', 'secret', 'code', 'misconfiguration')),
    CONSTRAINT security_findings_severity_valid CHECK (severity IN ('critical', 'high', 'medium', 'low', 'info'))
);

CREATE INDEX security_findings_deployment_idx ON security_findings (deployment_id, severity_rank, id);
CREATE INDEX security_findings_created_idx ON security_findings (created_at);

-- +goose Down
DROP TABLE security_findings;
DROP TABLE security_scans;
ALTER TABLE deployments
    DROP CONSTRAINT deployments_gate_status_valid,
    DROP COLUMN sbom_path,
    DROP COLUMN security_policy,
    DROP COLUMN gate_summary,
    DROP COLUMN gate_status;
DROP TABLE security_policies;
