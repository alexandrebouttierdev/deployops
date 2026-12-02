package security

import (
	"strings"
	"testing"
)

func vuln(scanner Scanner, id, pkg, version string, sev Severity) Finding {
	return Finding{Scanner: scanner, Category: Vulnerability, Severity: sev, RuleID: id, Component: pkg, Version: version}
}

func secret(rule, location string) Finding {
	return Finding{Scanner: Gitleaks, Category: Secret, Severity: Critical, RuleID: rule, Location: location}
}

func TestDedupeAcrossScanners(t *testing.T) {
	fs := Dedupe([]Finding{
		vuln(Trivy, "CVE-2026-1", "openssl", "3.0.1", High),
		vuln(Grype, "CVE-2026-1", "openssl", "3.0.1", Critical),
		vuln(Grype, "CVE-2026-1", "openssl", "3.0.2", High), // other version: other finding
		{Scanner: Semgrep, Category: Code, Severity: Medium, RuleID: "r1", Location: "a.go:1"},
		{Scanner: Semgrep, Category: Code, Severity: Medium, RuleID: "r1", Location: "a.go:2"},
	})
	if len(fs) != 4 || fs[0].Severity != Critical {
		t.Fatalf("%+v", fs)
	}
}

func TestNormalizeBoundsText(t *testing.T) {
	f := Finding{Title: strings.Repeat("é", 400), Reference: "javascript:alert(1)", Severity: "bogus", RuleID: "a\n b"}.Normalize()
	if len(f.Title) > maxTitle+len("…") || f.Reference != "" || f.Severity != Info || f.RuleID != "a b" {
		t.Fatalf("%+v", f)
	}
	if g := (Finding{Reference: "https://nvd.nist.gov/vuln/detail/CVE-2026-1", Severity: High}).Normalize(); g.Reference == "" {
		t.Fatal("https reference dropped")
	}
}

func TestPolicyValidate(t *testing.T) {
	p, err := Policy{Mode: Inform, Scanners: []Scanner{Syft, Trivy, Trivy, Gitleaks}, RequiredScanners: []Scanner{Trivy}, MaxFindings: map[Severity]int{High: 3}}.Validate()
	if err != nil || len(p.Scanners) != 3 || p.Scanners[0] != Gitleaks || p.Scanners[2] != Syft {
		t.Fatalf("%+v %v", p, err)
	}
	bad := []Policy{
		{Mode: "strict"},
		{Mode: Enforce, Scanners: []Scanner{"nessus"}},
		{Mode: Enforce, Scanners: []Scanner{Trivy}, RequiredScanners: []Scanner{Grype}},
		{Mode: Enforce, MaxFindings: map[Severity]int{High: -1}},
		{Mode: Enforce, MaxFindings: map[Severity]int{"urgent": 1}},
	}
	for i, b := range bad {
		if _, err := b.Validate(); err == nil {
			t.Errorf("case %d accepted", i)
		}
	}
	if _, err := DefaultPolicy().Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestEvaluate(t *testing.T) {
	clean := []ScanResult{{Scanner: Trivy, Status: ScanSucceeded, Findings: []Finding{vuln(Trivy, "CVE-1", "zlib", "1", Low)}}}
	if g := Evaluate(DefaultPolicy(), clean); g.Status != GatePassed || g.Counts[Low] != 1 {
		t.Fatalf("clean %+v", g)
	}

	critical := []ScanResult{
		{Scanner: Trivy, Status: ScanSucceeded, Findings: []Finding{vuln(Trivy, "CVE-9", "openssl", "3", Critical), vuln(Trivy, "CVE-8", "curl", "8", Critical)}},
		{Scanner: Grype, Status: ScanSucceeded, Findings: []Finding{vuln(Grype, "CVE-9", "openssl", "3", Critical)}},
	}
	g := Evaluate(DefaultPolicy(), critical)
	if g.Status != GateFailed || g.Counts[Critical] != 2 || !strings.Contains(g.Summary(), "2 constats de sévérité critique (maximum 0)") {
		t.Fatalf("critical %+v %q", g, g.Summary())
	}
	inform := DefaultPolicy()
	inform.Mode = Inform
	if g := Evaluate(inform, critical); g.Status != GateWarning || len(g.Violations) != 1 {
		t.Fatalf("inform %+v", g)
	}

	leaks := []ScanResult{{Scanner: Gitleaks, Status: ScanSucceeded, Findings: []Finding{
		secret("aws-access-token", "config/prod.env:3"), secret("generic-api-key", "a.js:1"),
		secret("generic-api-key", "b.js:1"), secret("generic-api-key", "c.js:1"), secret("generic-api-key", "d.js:1"),
	}}}
	g = Evaluate(DefaultPolicy(), leaks)
	if g.Status != GateFailed || g.Secrets != 5 || g.Counts[Critical] != 0 {
		t.Fatalf("secrets %+v", g)
	}
	if s := g.Summary(); !strings.Contains(s, "5 secrets détectés") || !strings.Contains(s, "règle aws-access-token dans config/prod.env:3") || !strings.Contains(s, "et 2 autre(s)") {
		t.Fatalf("summary %q", s)
	}
	allow := DefaultPolicy()
	allow.BlockOnSecrets = false
	if g := Evaluate(allow, leaks); g.Status != GateWarning {
		t.Fatalf("secrets allowed %+v", g)
	}

	failed := []ScanResult{{Scanner: Grype, Status: ScanFailed, Error: "base de vulnérabilités inaccessible"}}
	if g := Evaluate(DefaultPolicy(), failed); g.Status != GateWarning || !strings.Contains(g.Summary(), "Le scanner grype a échoué (base de vulnérabilités inaccessible)") {
		t.Fatalf("optional failure %+v %q", g, g.Summary())
	}
	required := DefaultPolicy()
	required.RequiredScanners = []Scanner{Grype}
	if g := Evaluate(required, failed); g.Status != GateFailed || !strings.Contains(g.Summary(), "Scanner requis en échec") {
		t.Fatalf("required failure %+v", g)
	}

	strict := DefaultPolicy()
	strict.MaxFindings = map[Severity]int{High: 1, Medium: 0}
	many := []ScanResult{{Scanner: Semgrep, Status: ScanSucceeded, Findings: []Finding{
		{Scanner: Semgrep, Category: Code, Severity: High, RuleID: "a", Location: "x:1"},
		{Scanner: Semgrep, Category: Code, Severity: Medium, RuleID: "b", Location: "x:2"},
	}}}
	if g := Evaluate(strict, many); g.Status != GateFailed || len(g.Violations) != 1 || !strings.Contains(g.Violations[0], "1 constat de sévérité moyenne (maximum 0)") {
		t.Fatalf("thresholds %+v", g)
	}
}

func TestSortAndCount(t *testing.T) {
	fs := []Finding{{Severity: Low, RuleID: "b"}, {Severity: Critical, RuleID: "z"}, {Severity: Low, RuleID: "a"}}
	SortFindings(fs)
	if fs[0].Severity != Critical || fs[1].RuleID != "a" {
		t.Fatalf("%+v", fs)
	}
	if c := Count(fs); c[Low] != 2 || c.Total() != 3 {
		t.Fatalf("%+v", c)
	}
}
