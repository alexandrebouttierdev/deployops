//go:build integration

package postgres

import (
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/application"
	"deployops/internal/domain/deployment"
	"deployops/internal/domain/security"
)

func TestSecurityPolicyAndScans(t *testing.T) {
	ctx, deployments, app := deploymentFixture(t)
	sec := NewSecurity(testPool)

	p, updated, found, err := sec.GetPolicy(ctx, app.ID)
	if err != nil || found || updated != nil || p.Mode != security.Enforce || p.MaxFindings[security.Critical] != 0 {
		t.Fatalf("default %+v %v %v", p, found, err)
	}
	custom := security.Policy{Mode: security.Inform, Scanners: []security.Scanner{security.Trivy}, RequiredScanners: []security.Scanner{security.Trivy},
		MaxFindings: map[security.Severity]int{security.High: 2}, BlockOnSecrets: false}
	if err := sec.PutPolicy(ctx, app.ID, custom, uuid.Nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	p, updated, found, err = sec.GetPolicy(ctx, app.ID)
	if err != nil || !found || updated == nil || p.Mode != security.Inform || p.MaxFindings[security.High] != 2 || len(p.RequiredScanners) != 1 || p.BlockOnSecrets {
		t.Fatalf("stored %+v %v", p, err)
	}

	d, err := deployments.Create(ctx, newDeployment(app, application.Production, deployment.TriggerManual))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	var many []security.Finding
	for i := range security.MaxFindingsPerScan + 5 {
		sev := security.Low
		if i == security.MaxFindingsPerScan+4 { // the last one is the most serious: kept
			sev = security.Critical
		}
		many = append(many, security.Finding{Scanner: security.Trivy, Category: security.Vulnerability, Severity: sev,
			RuleID: fmt.Sprintf("CVE-2026-%05d", i), Component: "pkg", Version: "1"})
	}
	results := []security.ScanResult{
		{Scanner: security.Trivy, Version: "0.76.2", Status: security.ScanSucceeded, StartedAt: now, FinishedAt: now,
			Findings: many, Counts: security.Count(many)},
		{Scanner: security.Gitleaks, Version: "8.30.1", Status: security.ScanSucceeded, StartedAt: now, FinishedAt: now,
			Findings: []security.Finding{{Scanner: security.Gitleaks, Category: security.Secret, Severity: security.Critical, RuleID: "github-pat", Location: "a.env:1"}},
			Counts:   security.Counts{security.Critical: 1}},
		{Scanner: security.Grype, Status: security.ScanFailed, StartedAt: now, FinishedAt: now, Error: "base inaccessible"},
		{Scanner: security.Syft, Status: security.ScanSucceeded, StartedAt: now, FinishedAt: now, Components: 42},
	}
	gate := security.Evaluate(security.DefaultPolicy(), results)
	if err := sec.SaveScan(ctx, d.ID, results, gate, security.DefaultPolicy(), "reports/x/sbom.cdx.json", now); err != nil {
		t.Fatal(err)
	}
	// Saving again replaces (task re-run).
	if err := sec.SaveScan(ctx, d.ID, results, gate, security.DefaultPolicy(), "reports/x/sbom.cdx.json", now); err != nil {
		t.Fatal(err)
	}

	g, err := sec.GetGate(ctx, d.ID)
	if err != nil || g.Status != security.GateFailed || g.Summary == "" || g.Policy == nil || g.Policy.Mode != security.Enforce || g.SBOMPath == "" {
		t.Fatalf("gate %+v %v", g, err)
	}
	got, _ := deployments.Get(ctx, d.ID)
	if got.GateStatus != "failed" || !got.HasSBOM || got.GateSummary != g.Summary {
		t.Fatalf("deployment %+v", got)
	}
	scans, err := sec.ListScans(ctx, d.ID)
	if err != nil || len(scans) != 4 || scans[0].Scanner != security.Gitleaks || scans[1].Scanner != security.Trivy {
		t.Fatalf("scans %+v %v", scans, err)
	}
	if scans[1].FindingsStored != security.MaxFindingsPerScan || scans[1].Counts[security.Low] != security.MaxFindingsPerScan+4 ||
		scans[2].Status != security.ScanFailed || scans[2].Error == "" || scans[3].Components != 42 {
		t.Fatalf("summaries %+v", scans)
	}

	fs, total, err := sec.ListFindings(ctx, d.ID, security.FindingFilter{Limit: 10})
	if err != nil || total != security.MaxFindingsPerScan+1 || len(fs) != 10 || fs[0].Severity != security.Critical {
		t.Fatalf("findings %d %+v %v", total, fs[:1], err)
	}
	fs, total, _ = sec.ListFindings(ctx, d.ID, security.FindingFilter{Category: security.Secret, Limit: 10})
	if total != 1 || fs[0].RuleID != "github-pat" {
		t.Fatalf("secret filter %d %+v", total, fs)
	}
	if _, total, _ := sec.ListFindings(ctx, d.ID, security.FindingFilter{Scanner: security.Trivy, Severity: security.Critical, Limit: 10}); total != 1 {
		t.Fatalf("critical trivy %d", total)
	}

	n, paths, err := sec.PruneBefore(ctx, now.Add(time.Hour))
	if err != nil || n != int64(security.MaxFindingsPerScan+1) || len(paths) != 1 || paths[0] != "reports/x/sbom.cdx.json" {
		t.Fatalf("prune %d %v %v", n, paths, err)
	}
	if got, _ := deployments.Get(ctx, d.ID); got.HasSBOM || got.GateStatus != "failed" {
		t.Fatalf("after prune %+v", got)
	}
}
