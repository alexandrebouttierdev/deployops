package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"deployops/internal/domain/security"
	"deployops/internal/repository/postgres/sqlcgen"
)

// Security persists policies, scan summaries, findings and Security Gate
// outcomes (ADR-012).
type Security struct {
	pool *pgxpool.Pool
	q    *sqlcgen.Queries
}

// NewSecurity returns the security repository.
func NewSecurity(pool *pgxpool.Pool) *Security {
	return &Security{pool: pool, q: sqlcgen.New(pool)}
}

// policyJSON is the stored shape of a policy.
type policyJSON struct {
	Mode             security.Mode             `json:"mode"`
	Scanners         []security.Scanner        `json:"scanners"`
	RequiredScanners []security.Scanner        `json:"required_scanners"`
	MaxFindings      map[security.Severity]int `json:"max_findings"`
	BlockOnSecrets   bool                      `json:"block_on_secrets"`
}

func encodePolicy(p security.Policy) ([]byte, error) {
	return json.Marshal(policyJSON{
		Mode: p.Mode, Scanners: nonNil(p.Scanners), RequiredScanners: nonNil(p.RequiredScanners),
		MaxFindings: p.MaxFindings, BlockOnSecrets: p.BlockOnSecrets,
	})
}

func nonNil(s []security.Scanner) []security.Scanner {
	if s == nil {
		return []security.Scanner{}
	}
	return s
}

func decodePolicy(b []byte) (security.Policy, error) {
	var j policyJSON
	if err := json.Unmarshal(b, &j); err != nil {
		return security.Policy{}, fmt.Errorf("decode security policy: %w", err)
	}
	if j.MaxFindings == nil {
		j.MaxFindings = map[security.Severity]int{}
	}
	return security.Policy{
		Mode: j.Mode, Scanners: j.Scanners, RequiredScanners: j.RequiredScanners,
		MaxFindings: j.MaxFindings, BlockOnSecrets: j.BlockOnSecrets,
	}, nil
}

// GetPolicy returns the policy of an application; found is false when
// none was stored (the default applies).
func (r *Security) GetPolicy(ctx context.Context, appID uuid.UUID) (p security.Policy, updatedAt *time.Time, found bool, err error) {
	row, err := r.q.GetSecurityPolicy(ctx, appID)
	if errors.Is(err, pgx.ErrNoRows) {
		return security.DefaultPolicy(), nil, false, nil
	}
	if err != nil {
		return p, nil, false, fmt.Errorf("get security policy: %w", err)
	}
	p, err = decodePolicy(row.Policy)
	return p, &row.UpdatedAt, true, err
}

// PutPolicy stores the policy of an application.
func (r *Security) PutPolicy(ctx context.Context, appID uuid.UUID, p security.Policy, by uuid.UUID, at time.Time) error {
	b, err := encodePolicy(p)
	if err != nil {
		return err
	}
	_, err = r.q.PutSecurityPolicy(ctx, sqlcgen.PutSecurityPolicyParams{
		ApplicationID: appID, Policy: b, UpdatedBy: nullUUID(by), UpdatedAt: at,
	})
	if pgErrCode(err) == pgForeignKeyViolation {
		return fmt.Errorf("put security policy: application %s not found", appID)
	}
	return wrap("put security policy", err)
}

// SaveScan stores the results of a deployment's scanners and the Security
// Gate outcome in one transaction. Findings are capped per scanner, the
// most serious first (ADR-012).
func (r *Security) SaveScan(ctx context.Context, deploymentID uuid.UUID, results []security.ScanResult, gate security.GateResult,
	policy security.Policy, sbomPath string, at time.Time,
) error {
	pol, err := encodePolicy(policy)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		q := r.q.WithTx(tx)
		if err := q.DeleteSecurityFindings(ctx, deploymentID); err != nil {
			return wrap("delete findings", err)
		}
		var rows []sqlcgen.InsertSecurityFindingsParams
		for _, res := range results {
			findings := append([]security.Finding(nil), res.Findings...)
			security.SortFindings(findings)
			if len(findings) > security.MaxFindingsPerScan {
				findings = findings[:security.MaxFindingsPerScan]
			}
			counts, err := json.Marshal(res.Counts)
			if err != nil {
				return err
			}
			if err := q.InsertSecurityScan(ctx, sqlcgen.InsertSecurityScanParams{
				DeploymentID: deploymentID, Scanner: string(res.Scanner), Version: res.Version, Status: string(res.Status),
				StartedAt: res.StartedAt, FinishedAt: res.FinishedAt, Counts: counts, FindingsStored: int32(len(findings)),
				Components: int32(res.Components), ErrorSummary: res.Error,
			}); err != nil {
				return wrap("insert scan", err)
			}
			for _, f := range findings {
				rows = append(rows, sqlcgen.InsertSecurityFindingsParams{
					DeploymentID: deploymentID, Scanner: string(f.Scanner), Category: string(f.Category),
					Severity: string(f.Severity), SeverityRank: int16(f.Severity.Rank()), RuleID: f.RuleID, Title: f.Title,
					Component: f.Component, Version: f.Version, FixedVersion: f.FixedVersion, Location: f.Location,
					Reference: f.Reference, CreatedAt: at,
				})
			}
		}
		if len(rows) > 0 {
			if _, err := q.InsertSecurityFindings(ctx, rows); err != nil {
				return wrap("insert findings", err)
			}
		}
		return wrap("set gate", q.SetDeploymentGate(ctx, sqlcgen.SetDeploymentGateParams{
			ID: deploymentID, GateStatus: string(gate.Status), GateSummary: gate.Summary(), SecurityPolicy: pol,
			SbomPath: sbomPath, UpdatedAt: at,
		}))
	})
}

// GetGate returns the Security Gate outcome of a deployment.
func (r *Security) GetGate(ctx context.Context, deploymentID uuid.UUID) (security.Gate, error) {
	row, err := r.q.GetDeploymentSecurity(ctx, deploymentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return security.Gate{}, fmt.Errorf("deployment %s: %w", deploymentID, pgx.ErrNoRows)
	}
	if err != nil {
		return security.Gate{}, fmt.Errorf("get gate: %w", err)
	}
	g := security.Gate{Status: security.GateStatus(row.GateStatus), Summary: row.GateSummary, SBOMPath: row.SbomPath}
	if len(row.SecurityPolicy) > 0 {
		p, err := decodePolicy(row.SecurityPolicy)
		if err != nil {
			return g, err
		}
		g.Policy = &p
	}
	return g, nil
}

// ListScans returns the scan summaries of a deployment.
func (r *Security) ListScans(ctx context.Context, deploymentID uuid.UUID) ([]security.StoredScan, error) {
	rows, err := r.q.ListSecurityScans(ctx, deploymentID)
	if err != nil {
		return nil, fmt.Errorf("list scans: %w", err)
	}
	out := make([]security.StoredScan, len(rows))
	for i, row := range rows {
		counts := security.Counts{}
		_ = json.Unmarshal(row.Counts, &counts)
		out[i] = security.StoredScan{
			Scanner: security.Scanner(row.Scanner), Version: row.Version, Status: security.ScanStatus(row.Status),
			StartedAt: row.StartedAt, FinishedAt: row.FinishedAt, Counts: counts,
			FindingsStored: int(row.FindingsStored), Components: int(row.Components), Error: row.ErrorSummary,
		}
	}
	return out, nil
}

// ListFindings returns stored findings matching f and their total.
func (r *Security) ListFindings(ctx context.Context, deploymentID uuid.UUID, f security.FindingFilter) ([]security.Finding, int, error) {
	rows, err := r.q.ListSecurityFindings(ctx, sqlcgen.ListSecurityFindingsParams{
		DeploymentID: deploymentID, Severity: string(f.Severity), Scanner: string(f.Scanner), Category: string(f.Category),
		PageLimit: int32(f.Limit), PageOffset: int32(f.Offset),
	})
	if err != nil {
		return nil, 0, fmt.Errorf("list findings: %w", err)
	}
	total, err := r.q.CountSecurityFindings(ctx, sqlcgen.CountSecurityFindingsParams{
		DeploymentID: deploymentID, Severity: string(f.Severity), Scanner: string(f.Scanner), Category: string(f.Category),
	})
	if err != nil {
		return nil, 0, fmt.Errorf("count findings: %w", err)
	}
	out := make([]security.Finding, len(rows))
	for i, row := range rows {
		out[i] = security.Finding{
			Scanner: security.Scanner(row.Scanner), Category: security.Category(row.Category), Severity: security.Severity(row.Severity),
			RuleID: row.RuleID, Title: row.Title, Component: row.Component, Version: row.Version, FixedVersion: row.FixedVersion,
			Location: row.Location, Reference: row.Reference,
		}
	}
	return out, int(total), nil
}

// PruneBefore deletes findings older than before and detaches the SBOMs
// of deployments queued before it; it returns the SBOM paths to delete.
func (r *Security) PruneBefore(ctx context.Context, before time.Time) (int64, []string, error) {
	n, err := r.q.DeleteSecurityFindingsBefore(ctx, before)
	if err != nil {
		return 0, nil, fmt.Errorf("prune findings: %w", err)
	}
	paths, err := r.q.ClearSBOMsBefore(ctx, before)
	if err != nil {
		return n, nil, fmt.Errorf("prune sboms: %w", err)
	}
	return n, paths, nil
}
