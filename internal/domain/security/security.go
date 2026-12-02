// Package security holds scan results, security policies and the Security
// Gate evaluation (specification §15, ADR-012).
package security

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"deployops/internal/domain/apperror"
)

// Scanner names a security tool.
type Scanner string

const (
	Semgrep  Scanner = "semgrep"
	Gitleaks Scanner = "gitleaks"
	Hadolint Scanner = "hadolint"
	Trivy    Scanner = "trivy"
	Grype    Scanner = "grype"
	Syft     Scanner = "syft"
)

// Scanners lists every scanner, in execution order.
var Scanners = []Scanner{Gitleaks, Hadolint, Semgrep, Trivy, Grype, Syft}

// Valid reports whether s is a known scanner.
func (s Scanner) Valid() bool { return slices.Contains(Scanners, s) }

// Severity of a finding, normalized across tools.
type Severity string

const (
	Critical Severity = "critical"
	High     Severity = "high"
	Medium   Severity = "medium"
	Low      Severity = "low"
	Info     Severity = "info"
)

// Severities lists severities from the most to the least serious.
var Severities = []Severity{Critical, High, Medium, Low, Info}

// Valid reports whether s is a known severity.
func (s Severity) Valid() bool { return slices.Contains(Severities, s) }

// Rank orders severities: 0 is the most serious.
func (s Severity) Rank() int {
	if i := slices.Index(Severities, s); i >= 0 {
		return i
	}
	return len(Severities)
}

// Category of a finding.
type Category string

const (
	Vulnerability    Category = "vulnerability"
	Secret           Category = "secret"
	Code             Category = "code"
	Misconfiguration Category = "misconfiguration"
)

// Finding is one normalized result. It never contains a secret value.
type Finding struct {
	Scanner      Scanner
	Category     Category
	Severity     Severity
	RuleID       string
	Title        string
	Component    string
	Version      string
	FixedVersion string
	Location     string
	Reference    string
}

// Limits of stored text (ADR-012).
const (
	MaxFindingsPerScan = 1000
	maxShort           = 200
	maxTitle           = 500
	maxReference       = 1000
)

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}

// Normalize bounds the text fields of f.
func (f Finding) Normalize() Finding {
	f.RuleID = clip(f.RuleID, maxShort)
	f.Title = clip(f.Title, maxTitle)
	f.Component = clip(f.Component, maxShort)
	f.Version = clip(f.Version, maxShort)
	f.FixedVersion = clip(f.FixedVersion, maxShort)
	f.Location = clip(f.Location, maxShort)
	if !strings.HasPrefix(f.Reference, "https://") && !strings.HasPrefix(f.Reference, "http://") {
		f.Reference = ""
	}
	f.Reference = clip(f.Reference, maxReference)
	if !f.Severity.Valid() {
		f.Severity = Info
	}
	return f
}

// key identifies the same issue reported by several scanners.
func (f Finding) key() string {
	if f.Category == Vulnerability {
		return strings.Join([]string{string(f.Category), f.RuleID, f.Component, f.Version}, "\x00")
	}
	return strings.Join([]string{string(f.Scanner), string(f.Category), f.RuleID, f.Location, f.Component}, "\x00")
}

// Dedupe keeps one finding per issue (a vulnerability reported by Trivy
// and Grype counts once), keeping the most serious severity.
func Dedupe(fs []Finding) []Finding {
	index := map[string]int{}
	var out []Finding
	for _, f := range fs {
		k := f.key()
		if i, ok := index[k]; ok {
			if f.Severity.Rank() < out[i].Severity.Rank() {
				out[i].Severity = f.Severity
			}
			continue
		}
		index[k] = len(out)
		out = append(out, f)
	}
	return out
}

// SortFindings orders findings by severity, then rule and location.
func SortFindings(fs []Finding) {
	slices.SortStableFunc(fs, func(a, b Finding) int {
		if a.Severity.Rank() != b.Severity.Rank() {
			return a.Severity.Rank() - b.Severity.Rank()
		}
		if c := strings.Compare(a.RuleID, b.RuleID); c != 0 {
			return c
		}
		return strings.Compare(a.Location+a.Component, b.Location+b.Component)
	})
}

// Counts is the number of findings per severity.
type Counts map[Severity]int

// Count tallies findings per severity.
func Count(fs []Finding) Counts {
	c := Counts{}
	for _, f := range fs {
		c[f.Severity]++
	}
	return c
}

// Total is the number of findings.
func (c Counts) Total() int {
	n := 0
	for _, v := range c {
		n += v
	}
	return n
}

// ScanStatus is the outcome of one scanner run.
type ScanStatus string

const (
	ScanSucceeded ScanStatus = "succeeded"
	ScanFailed    ScanStatus = "failed"
	ScanSkipped   ScanStatus = "skipped"
)

// ScanResult is the result of one scanner for a deployment.
type ScanResult struct {
	Scanner    Scanner
	Version    string
	Status     ScanStatus
	StartedAt  time.Time
	FinishedAt time.Time
	// Findings are normalized and not yet capped; Counts covers all.
	Findings []Finding
	Counts   Counts
	// Error is a non-sensitive summary when Status is failed.
	Error string
	// SBOM is the CycloneDX document and Components its number of
	// components (Syft only).
	SBOM       []byte
	Components int
}

// Mode of a policy.
type Mode string

const (
	Enforce Mode = "enforce"
	Inform  Mode = "inform"
)

// Policy is the Security Gate configuration of an application (§15.3).
type Policy struct {
	Mode             Mode
	Scanners         []Scanner
	RequiredScanners []Scanner
	// MaxFindings bounds the number of findings per severity (secrets
	// excluded); a severity absent from the map is unlimited.
	MaxFindings    map[Severity]int
	BlockOnSecrets bool
}

// DefaultPolicy applies when an application has none (ADR-012).
func DefaultPolicy() Policy {
	return Policy{
		Mode:           Enforce,
		Scanners:       slices.Clone(Scanners),
		MaxFindings:    map[Severity]int{Critical: 0},
		BlockOnSecrets: true,
	}
}

// Enabled reports whether p runs s.
func (p Policy) Enabled(s Scanner) bool { return slices.Contains(p.Scanners, s) }

// Validate checks a policy given by a user and returns it normalized.
func (p Policy) Validate() (Policy, error) {
	if p.Mode != Enforce && p.Mode != Inform {
		return p, invalid("mode", "Valeurs possibles : enforce, inform.")
	}
	norm := func(field string, list []Scanner) ([]Scanner, error) {
		var out []Scanner
		for _, s := range list {
			if !s.Valid() {
				return nil, invalid(field, fmt.Sprintf("Scanner inconnu : %q.", s))
			}
			if !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
		slices.SortFunc(out, func(a, b Scanner) int { return slices.Index(Scanners, a) - slices.Index(Scanners, b) })
		return out, nil
	}
	var err error
	if p.Scanners, err = norm("scanners", p.Scanners); err != nil {
		return p, err
	}
	if p.RequiredScanners, err = norm("required_scanners", p.RequiredScanners); err != nil {
		return p, err
	}
	for _, s := range p.RequiredScanners {
		if !p.Enabled(s) {
			return p, invalid("required_scanners", fmt.Sprintf("%s est requis mais n'est pas exécuté.", s))
		}
	}
	for sev, n := range p.MaxFindings {
		if !sev.Valid() || n < 0 || n > 1_000_000 {
			return p, invalid("max_findings", "Un maximum positif par sévérité (critical, high, medium, low, info).")
		}
	}
	return p, nil
}

// GateStatus is the Security Gate outcome.
type GateStatus string

const (
	GatePassed  GateStatus = "passed"
	GateWarning GateStatus = "warning"
	GateFailed  GateStatus = "failed"
)

// GateResult is the outcome and its reasons, safe to show (no secret).
type GateResult struct {
	Status     GateStatus
	Violations []string
	Warnings   []string
	// Counts are the deduplicated counts per severity, secrets excluded.
	Counts  Counts
	Secrets int
}

// Summary is a one-line explanation.
func (g GateResult) Summary() string {
	switch {
	case len(g.Violations) > 0:
		return strings.Join(g.Violations, " ; ")
	case len(g.Warnings) > 0:
		return strings.Join(g.Warnings, " ; ")
	}
	return "Aucune violation de la politique de sécurité."
}

var severityLabels = map[Severity]string{
	Critical: "critique", High: "élevée", Medium: "moyenne", Low: "faible", Info: "informative",
}

// s is the plural mark of n.
func s(n int) string {
	if n > 1 {
		return "s"
	}
	return ""
}

// maxSecretsListed bounds the secret locations named in a reason.
const maxSecretsListed = 3

// Evaluate applies policy p to the scan results (§15.3, ADR-012).
func Evaluate(p Policy, scans []ScanResult) GateResult {
	var all []Finding
	var g GateResult
	for _, scan := range scans {
		if scan.Status == ScanFailed {
			msg := fmt.Sprintf("le scanner %s a échoué", scan.Scanner)
			if scan.Error != "" {
				msg += " (" + scan.Error + ")"
			}
			if slices.Contains(p.RequiredScanners, scan.Scanner) {
				g.Violations = append(g.Violations, "Scanner requis en échec : "+msg)
			} else {
				g.Warnings = append(g.Warnings, strings.ToUpper(msg[:1])+msg[1:])
			}
		}
		all = append(all, scan.Findings...)
	}
	all = Dedupe(all)
	var secrets, others []Finding
	for _, f := range all {
		if f.Category == Secret {
			secrets = append(secrets, f)
		} else {
			others = append(others, f)
		}
	}
	g.Counts, g.Secrets = Count(others), len(secrets)
	for _, sev := range Severities {
		max, limited := p.MaxFindings[sev]
		if n := g.Counts[sev]; limited && n > max {
			g.Violations = append(g.Violations, fmt.Sprintf("%d constat%s de sévérité %s (maximum %d)",
				n, s(n), severityLabels[sev], max))
		}
	}
	if len(secrets) > 0 {
		SortFindings(secrets)
		var where []string
		for i, f := range secrets {
			if i == maxSecretsListed {
				where = append(where, fmt.Sprintf("et %d autre(s)", len(secrets)-maxSecretsListed))
				break
			}
			where = append(where, fmt.Sprintf("règle %s dans %s", f.RuleID, f.Location))
		}
		msg := fmt.Sprintf("%d secret%s détecté%s : %s", len(secrets), s(len(secrets)), s(len(secrets)), strings.Join(where, ", "))
		if p.BlockOnSecrets {
			g.Violations = append(g.Violations, msg)
		} else {
			g.Warnings = append(g.Warnings, msg)
		}
	}
	switch {
	case len(g.Violations) > 0 && p.Mode == Enforce:
		g.Status = GateFailed
	case len(g.Violations) > 0 || len(g.Warnings) > 0:
		g.Status = GateWarning
	default:
		g.Status = GatePassed
	}
	return g
}

func invalid(field, message string) error {
	return apperror.New(apperror.KindValidation, "Politique de sécurité invalide.", apperror.Detail{Field: field, Message: message})
}

// StoredScan is the summary of a scanner run kept with a deployment.
type StoredScan struct {
	Scanner        Scanner
	Version        string
	Status         ScanStatus
	StartedAt      time.Time
	FinishedAt     time.Time
	Counts         Counts
	FindingsStored int
	Components     int
	Error          string
}

// Gate is the Security Gate outcome kept with a deployment.
type Gate struct {
	Status  GateStatus // empty until evaluated
	Summary string
	// Policy is the policy applied, nil until evaluated.
	Policy   *Policy
	SBOMPath string
}

// FindingFilter selects stored findings.
type FindingFilter struct {
	Severity Severity
	Scanner  Scanner
	Category Category
	Limit    int
	Offset   int
}
