-- name: GetSecurityPolicy :one
SELECT * FROM security_policies
WHERE application_id = $1;

-- name: PutSecurityPolicy :one
INSERT INTO security_policies (application_id, policy, updated_by, updated_at)
VALUES (sqlc.arg(application_id), sqlc.arg(policy), sqlc.narg(updated_by), sqlc.arg(updated_at)::timestamptz)
ON CONFLICT (application_id) DO UPDATE
SET policy = EXCLUDED.policy, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at
RETURNING *;

-- name: InsertSecurityScan :exec
INSERT INTO security_scans (
    deployment_id, scanner, version, status, started_at, finished_at, counts, findings_stored, components, error_summary
) VALUES (
    sqlc.arg(deployment_id), sqlc.arg(scanner), sqlc.arg(version), sqlc.arg(status),
    sqlc.arg(started_at)::timestamptz, sqlc.arg(finished_at)::timestamptz, sqlc.arg(counts),
    sqlc.arg(findings_stored), sqlc.arg(components), sqlc.arg(error_summary)
)
ON CONFLICT (deployment_id, scanner) DO UPDATE
SET version = EXCLUDED.version, status = EXCLUDED.status, started_at = EXCLUDED.started_at,
    finished_at = EXCLUDED.finished_at, counts = EXCLUDED.counts, findings_stored = EXCLUDED.findings_stored,
    components = EXCLUDED.components, error_summary = EXCLUDED.error_summary;

-- name: DeleteSecurityFindings :exec
DELETE FROM security_findings
WHERE deployment_id = $1;

-- name: InsertSecurityFindings :copyfrom
INSERT INTO security_findings (
    deployment_id, scanner, category, severity, severity_rank, rule_id, title, component, version,
    fixed_version, location, reference, created_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13);

-- name: SetDeploymentGate :exec
UPDATE deployments
SET gate_status = sqlc.arg(gate_status), gate_summary = sqlc.arg(gate_summary),
    security_policy = sqlc.arg(security_policy), sbom_path = sqlc.arg(sbom_path),
    updated_at = sqlc.arg(updated_at)::timestamptz
WHERE id = sqlc.arg(id);

-- name: ListSecurityScans :many
SELECT * FROM security_scans
WHERE deployment_id = $1
ORDER BY array_position(ARRAY['gitleaks', 'hadolint', 'semgrep', 'trivy', 'grype', 'syft'], scanner);

-- name: ListSecurityFindings :many
SELECT * FROM security_findings
WHERE deployment_id = sqlc.arg(deployment_id)
  AND (sqlc.arg(severity)::text = '' OR severity = sqlc.arg(severity)::text)
  AND (sqlc.arg(scanner)::text = '' OR scanner = sqlc.arg(scanner)::text)
  AND (sqlc.arg(category)::text = '' OR category = sqlc.arg(category)::text)
ORDER BY severity_rank, id
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);

-- name: CountSecurityFindings :one
SELECT count(*) FROM security_findings
WHERE deployment_id = sqlc.arg(deployment_id)
  AND (sqlc.arg(severity)::text = '' OR severity = sqlc.arg(severity)::text)
  AND (sqlc.arg(scanner)::text = '' OR scanner = sqlc.arg(scanner)::text)
  AND (sqlc.arg(category)::text = '' OR category = sqlc.arg(category)::text);

-- name: GetDeploymentSecurity :one
SELECT gate_status, gate_summary, security_policy, sbom_path FROM deployments
WHERE id = $1;

-- name: DeleteSecurityFindingsBefore :execrows
DELETE FROM security_findings
WHERE created_at < $1;

-- name: ClearSBOMsBefore :many
-- Rétention : retire la référence des SBOM des anciens déploiements et
-- renvoie les chemins des fichiers à supprimer.
UPDATE deployments d
SET sbom_path = ''
FROM (
    SELECT x.id, x.sbom_path FROM deployments x
    WHERE x.sbom_path <> '' AND x.queued_at < sqlc.arg(before)::timestamptz
    FOR UPDATE
) old
WHERE d.id = old.id
RETURNING old.sbom_path;
