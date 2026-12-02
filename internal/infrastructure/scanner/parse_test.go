package scanner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"deployops/internal/domain/security"
)

// The fixtures are trimmed real outputs of the pinned tools (ADR-012).

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParseGitleaksNeverKeepsTheSecret(t *testing.T) {
	fs, err := ParseGitleaks(fixture(t, "gitleaks.json"))
	if err != nil || len(fs) != 1 {
		t.Fatalf("%v %v", fs, err)
	}
	f := fs[0]
	if f.Category != security.Secret || f.Severity != security.Critical || f.RuleID != "github-pat" || f.Location != "config/prod.env:2" {
		t.Fatalf("%+v", f)
	}
	// Even an unredacted report must not leak through the finding.
	raw := strings.ReplaceAll(string(fixture(t, "gitleaks.json")), `"REDACTED"`, `"ghp_notreallyasecret0000000000000000000"`)
	fs, _ = ParseGitleaks([]byte(raw))
	for _, field := range []string{fs[0].Title, fs[0].RuleID, fs[0].Location, fs[0].Component, fs[0].Reference} {
		if strings.Contains(field, "ghp_") {
			t.Fatalf("secret kept in %q", field)
		}
	}
	if _, err := ParseGitleaks([]byte("{")); err == nil {
		t.Fatal("invalid report accepted")
	}
}

func TestParseHadolint(t *testing.T) {
	fs, err := ParseHadolint(fixture(t, "hadolint.json"), "docker/Dockerfile")
	if err != nil || len(fs) != 3 {
		t.Fatalf("%v %v", fs, err)
	}
	if f := fs[0]; f.RuleID != "DL3018" || f.Severity != security.Low || f.Location != "docker/Dockerfile:2" ||
		f.Reference != "https://github.com/hadolint/hadolint/wiki/DL3018" || f.Category != security.Misconfiguration {
		t.Fatalf("%+v", f)
	}
	if fs[1].Severity != security.Info {
		t.Fatalf("info level %+v", fs[1])
	}
}

func TestParseSemgrep(t *testing.T) {
	version, fs, err := ParseSemgrep(fixture(t, "semgrep.json"))
	if err != nil || version != "1.185.0" || len(fs) != 1 {
		t.Fatalf("%s %v %v", version, fs, err)
	}
	if f := fs[0]; f.RuleID != "deployops.js-eval" || f.Severity != security.High || f.Location != "server.js:2" ||
		f.Reference != "https://owasp.org/www-community/attacks/Code_Injection" || !strings.HasPrefix(f.Title, "eval()") {
		t.Fatalf("%+v", f)
	}
	_, _, err = ParseSemgrep([]byte(`{"version":"1.185.0","results":[],"errors":[{"level":"error","message":"Failed to download configuration from https://semgrep.dev/c/p/default"}]}`))
	if err == nil {
		t.Fatal("unreachable configuration not reported")
	}
}

func TestParseTrivy(t *testing.T) {
	version, fs, err := ParseTrivy(fixture(t, "trivy-fs.json"))
	if err != nil || version != "0.76.2" || len(fs) != 2 {
		t.Fatalf("%s %v %v", version, fs, err)
	}
	if f := fs[0]; f.RuleID != "CVE-2020-8203" || f.Component != "lodash" || f.Version != "4.17.15" || f.FixedVersion != "4.17.19" ||
		f.Severity != security.High || f.Location != "package-lock.json" || !strings.HasPrefix(f.Reference, "https://") {
		t.Fatalf("%+v", f)
	}

	_, fs, err = ParseTrivy(fixture(t, "trivy-image.json"))
	if err != nil || len(fs) != 8 {
		t.Fatalf("%v %v", fs, err)
	}
	counts := security.Count(fs)
	if counts[security.Critical] != 1 || counts[security.Info] != 1 {
		t.Fatalf("counts %v", counts)
	}
	if fs[0].Location != "image" {
		t.Fatalf("os package target %q", fs[0].Location)
	}
	if fs[4].Location != "usr/bin/gitleaks" {
		t.Fatalf("binary target %q", fs[4].Location)
	}
}

func TestParseGrype(t *testing.T) {
	version, fs, err := ParseGrype(fixture(t, "grype.json"))
	if err != nil || version != "0.121.3" || len(fs) != 5 {
		t.Fatalf("%s %v %v", version, fs, err)
	}
	if f := fs[0]; f.Severity != security.Critical || f.RuleID == "" || f.Component == "" || f.FixedVersion == "" || f.Reference == "" {
		t.Fatalf("%+v", f)
	}
	if fs[4].Severity != security.Info {
		t.Fatalf("unknown severity %+v", fs[4])
	}
	// Trivy and Grype on the same image: duplicates collapse.
	_, tr, _ := ParseTrivy(fixture(t, "trivy-image.json"))
	if all := security.Dedupe(append(tr, fs...)); len(all) > len(tr)+len(fs) {
		t.Fatal("dedupe grew the list")
	}
}

func TestSBOMInfo(t *testing.T) {
	n, err := SBOMInfo(fixture(t, "sbom.cdx.json"))
	if err != nil || n != 3 {
		t.Fatalf("%d %v", n, err)
	}
	if _, err := SBOMInfo([]byte(`{"spdxVersion":"SPDX-2.3"}`)); err == nil {
		t.Fatal("non CycloneDX accepted")
	}
}

func TestRelative(t *testing.T) {
	cases := map[string]string{
		"/src/a/b.go":                     "a/b.go",
		"/src":                            ".",
		"/work/image.tar":                 "image",
		"usr/bin/gitleaks":                "usr/bin/gitleaks",
		"/etc/../../passwd":               "passwd",
		"/work/image.tar (alpine 3.22.3)": "image (alpine 3.22.3)",
	}
	for in, want := range cases {
		if got := relative(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
