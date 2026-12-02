package scanner

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"

	"deployops/internal/domain/security"
)

// Paths as seen inside the scanner containers.
const (
	srcMount  = "/src"
	workMount = "/work"
	imageFile = workMount + "/image.tar"
)

// relative turns an in-container path into a path relative to the
// repository (or "image" for the image archive).
func relative(p string) string {
	switch {
	case strings.HasPrefix(p, imageFile):
		return "image" + strings.TrimPrefix(p, imageFile)
	case p == srcMount:
		return "."
	case strings.HasPrefix(p, srcMount+"/"):
		return strings.TrimPrefix(p, srcMount+"/")
	}
	return strings.TrimPrefix(path.Clean("/"+p), "/")
}

func location(file string, line int) string {
	if line > 0 {
		return relative(file) + ":" + strconv.Itoa(line)
	}
	return relative(file)
}

// ParseGitleaks reads a Gitleaks JSON report. Only the rule, the file and
// the line are kept: never the secret or the matched text (ADR-012).
func ParseGitleaks(data []byte) ([]security.Finding, error) {
	var leaks []struct {
		RuleID      string `json:"RuleID"`
		Description string `json:"Description"`
		File        string `json:"File"`
		StartLine   int    `json:"StartLine"`
	}
	if err := json.Unmarshal(data, &leaks); err != nil {
		return nil, fmt.Errorf("gitleaks report: %w", err)
	}
	out := make([]security.Finding, 0, len(leaks))
	for _, l := range leaks {
		out = append(out, security.Finding{
			Scanner: security.Gitleaks, Category: security.Secret, Severity: security.Critical,
			RuleID: l.RuleID, Title: l.Description, Location: location(l.File, l.StartLine),
		}.Normalize())
	}
	return out, nil
}

var hadolintLevels = map[string]security.Severity{
	"error": security.Medium, "warning": security.Low, "info": security.Info, "style": security.Info,
}

// ParseHadolint reads a Hadolint JSON report; dockerfile is the path of
// the Dockerfile in the repository.
func ParseHadolint(data []byte, dockerfile string) ([]security.Finding, error) {
	var issues []struct {
		Code    string `json:"code"`
		Level   string `json:"level"`
		Line    int    `json:"line"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(data, &issues); err != nil {
		return nil, fmt.Errorf("hadolint report: %w", err)
	}
	out := make([]security.Finding, 0, len(issues))
	for _, i := range issues {
		ref := ""
		switch {
		case strings.HasPrefix(i.Code, "DL"):
			ref = "https://github.com/hadolint/hadolint/wiki/" + i.Code
		case strings.HasPrefix(i.Code, "SC"):
			ref = "https://www.shellcheck.net/wiki/" + i.Code
		}
		sev, ok := hadolintLevels[i.Level]
		if !ok {
			sev = security.Info
		}
		out = append(out, security.Finding{
			Scanner: security.Hadolint, Category: security.Misconfiguration, Severity: sev,
			RuleID: i.Code, Title: i.Message, Location: location(srcMount+"/"+dockerfile, i.Line), Reference: ref,
		}.Normalize())
	}
	return out, nil
}

var semgrepLevels = map[string]security.Severity{
	"ERROR": security.High, "WARNING": security.Medium, "INFO": security.Low,
}

// ParseSemgrep reads a Semgrep JSON report and returns the tool version.
// Code excerpts (extra.lines) are not read: they may contain secrets.
func ParseSemgrep(data []byte) (string, []security.Finding, error) {
	var r struct {
		Version string `json:"version"`
		Results []struct {
			CheckID string `json:"check_id"`
			Path    string `json:"path"`
			Start   struct {
				Line int `json:"line"`
			} `json:"start"`
			Extra struct {
				Message  string `json:"message"`
				Severity string `json:"severity"`
				Metadata struct {
					References json.RawMessage `json:"references"`
					Source     string          `json:"source"`
				} `json:"metadata"`
			} `json:"extra"`
		} `json:"results"`
		Errors []struct {
			Level   string `json:"level"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return "", nil, fmt.Errorf("semgrep report: %w", err)
	}
	for _, e := range r.Errors {
		if e.Level == "error" && len(r.Results) == 0 && strings.Contains(strings.ToLower(e.Message), "config") {
			return r.Version, nil, errors.New("configuration Semgrep invalide ou inaccessible")
		}
	}
	out := make([]security.Finding, 0, len(r.Results))
	for _, res := range r.Results {
		sev, ok := semgrepLevels[res.Extra.Severity]
		if !ok {
			sev = security.Info
		}
		ref := res.Extra.Metadata.Source
		var refs []string
		if json.Unmarshal(res.Extra.Metadata.References, &refs) == nil && len(refs) > 0 {
			ref = refs[0]
		}
		out = append(out, security.Finding{
			Scanner: security.Semgrep, Category: security.Code, Severity: sev, RuleID: res.CheckID,
			Title: res.Extra.Message, Location: location(res.Path, res.Start.Line), Reference: ref,
		}.Normalize())
	}
	return r.Version, out, nil
}

var trivySeverities = map[string]security.Severity{
	"CRITICAL": security.Critical, "HIGH": security.High, "MEDIUM": security.Medium, "LOW": security.Low,
}

// ParseTrivy reads a Trivy JSON report (filesystem or image).
func ParseTrivy(data []byte) (string, []security.Finding, error) {
	var r struct {
		Trivy struct {
			Version string `json:"Version"`
		} `json:"Trivy"`
		Results []struct {
			Target          string `json:"Target"`
			Vulnerabilities []struct {
				VulnerabilityID  string `json:"VulnerabilityID"`
				PkgName          string `json:"PkgName"`
				InstalledVersion string `json:"InstalledVersion"`
				FixedVersion     string `json:"FixedVersion"`
				Severity         string `json:"Severity"`
				Title            string `json:"Title"`
				Description      string `json:"Description"`
				PrimaryURL       string `json:"PrimaryURL"`
			} `json:"Vulnerabilities"`
		} `json:"Results"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return "", nil, fmt.Errorf("trivy report: %w", err)
	}
	var out []security.Finding
	for _, res := range r.Results {
		target := relative(strings.SplitN(res.Target, " ", 2)[0])
		for _, v := range res.Vulnerabilities {
			sev, ok := trivySeverities[v.Severity]
			if !ok {
				sev = security.Info
			}
			title := v.Title
			if title == "" {
				title = firstSentence(v.Description)
			}
			out = append(out, security.Finding{
				Scanner: security.Trivy, Category: security.Vulnerability, Severity: sev, RuleID: v.VulnerabilityID,
				Title: title, Component: v.PkgName, Version: v.InstalledVersion, FixedVersion: v.FixedVersion,
				Location: target, Reference: v.PrimaryURL,
			}.Normalize())
		}
	}
	return r.Trivy.Version, out, nil
}

var grypeSeverities = map[string]security.Severity{
	"Critical": security.Critical, "High": security.High, "Medium": security.Medium, "Low": security.Low,
}

// ParseGrype reads a Grype JSON report.
func ParseGrype(data []byte) (string, []security.Finding, error) {
	var r struct {
		Matches []struct {
			Vulnerability struct {
				ID          string   `json:"id"`
				Severity    string   `json:"severity"`
				Description string   `json:"description"`
				DataSource  string   `json:"dataSource"`
				URLs        []string `json:"urls"`
				Fix         struct {
					Versions []string `json:"versions"`
				} `json:"fix"`
			} `json:"vulnerability"`
			Artifact struct {
				Name      string `json:"name"`
				Version   string `json:"version"`
				Locations []struct {
					Path string `json:"path"`
				} `json:"locations"`
			} `json:"artifact"`
		} `json:"matches"`
		Descriptor struct {
			Version string `json:"version"`
		} `json:"descriptor"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return "", nil, fmt.Errorf("grype report: %w", err)
	}
	out := make([]security.Finding, 0, len(r.Matches))
	for _, m := range r.Matches {
		v := m.Vulnerability
		sev, ok := grypeSeverities[v.Severity]
		if !ok {
			sev = security.Info // Negligible, Unknown
		}
		ref := v.DataSource
		if ref == "" && len(v.URLs) > 0 {
			ref = v.URLs[0]
		}
		loc := ""
		if len(m.Artifact.Locations) > 0 {
			loc = "image:" + m.Artifact.Locations[0].Path
		}
		out = append(out, security.Finding{
			Scanner: security.Grype, Category: security.Vulnerability, Severity: sev, RuleID: v.ID,
			Title: firstSentence(v.Description), Component: m.Artifact.Name, Version: m.Artifact.Version,
			FixedVersion: strings.Join(v.Fix.Versions, ", "), Location: loc, Reference: ref,
		}.Normalize())
	}
	return r.Descriptor.Version, out, nil
}

// SBOMInfo validates a CycloneDX document and counts its components.
func SBOMInfo(data []byte) (int, error) {
	var b struct {
		BOMFormat  string            `json:"bomFormat"`
		Components []json.RawMessage `json:"components"`
	}
	if err := json.Unmarshal(data, &b); err != nil {
		return 0, fmt.Errorf("sbom: %w", err)
	}
	if b.BOMFormat != "CycloneDX" {
		return 0, fmt.Errorf("sbom: unexpected format %q", b.BOMFormat)
	}
	return len(b.Components), nil
}

func firstSentence(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, ". "); i > 0 && i < 300 {
		return s[:i+1]
	}
	return s
}
