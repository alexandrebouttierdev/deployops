//go:build docker

// Runs the six pinned scanners for real on a sample project (ADR-012).
// The vulnerability databases are downloaded on first use. Behind a TLS
// proxy, set DEPLOYOPS_SCAN_CA_FILE. Run with make test-docker.
package scanner

import (
	"context"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deployops/internal/domain/security"
)

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fakeGitHubToken has the shape of a GitHub token; it is generated so that
// no token-like literal is committed.
func fakeGitHubToken() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	b := make([]byte, 36)
	for i := range b {
		b[i] = alphabet[rand.IntN(len(alphabet))]
	}
	return "gh" + "p_" + string(b)
}

func TestRunAllScanners(t *testing.T) {
	src := t.TempDir()
	token := fakeGitHubToken()
	write(t, src, "Dockerfile", "FROM alpine:3\nRUN apk add curl\nCOPY . /app\nCMD node /app/server.js\n")
	write(t, src, "server.js", "const http = require(\"http\");\nhttp.createServer((q, r) => r.end(eval(q.url.slice(1)))).listen(8080);\n")
	write(t, src, "package.json", `{"name":"sample","version":"1.0.0","dependencies":{"lodash":"4.17.15"}}`)
	write(t, src, "package-lock.json", `{"name":"sample","version":"1.0.0","lockfileVersion":3,"requires":true,"packages":{"":{"name":"sample","version":"1.0.0","dependencies":{"lodash":"4.17.15"}},"node_modules/lodash":{"version":"4.17.15","resolved":"https://registry.npmjs.org/lodash/-/lodash-4.17.15.tgz"}}}`)
	write(t, src, "config/prod.env", "API_URL=https://api.example.com\nGITHUB_TOKEN="+token+"\n")
	// The repository tries to silence its own secret scan: an allowlist
	// for every path, an ignore file and an inline gitleaks:allow.
	write(t, src, ".gitleaks.toml", "[extend]\nuseDefault = true\n[[allowlists]]\npaths = [\".*\"]\n")
	write(t, src, ".gitleaksignore", "/src/config/prod.env:github-pat:2\n")
	write(t, src, "config/other.env", "TOKEN="+fakeGitHubToken()+" # gitleaks:allow\n")

	if exec.Command("docker", "image", "inspect", "alpine:3").Run() != nil {
		if out, err := exec.Command("docker", "pull", "-q", "alpine:3").CombinedOutput(); err != nil {
			t.Fatalf("pull: %v %s", err, out)
		}
	}
	id, err := exec.Command("docker", "image", "inspect", "--format", "{{.Id}}", "alpine:3").Output()
	if err != nil {
		t.Fatal(err)
	}
	rules, _ := filepath.Abs("testdata/semgrep-rules.yaml")
	cache := filepath.Join(os.TempDir(), "deployops-scan-cache-test")
	r := New(Options{CacheDir: cache, CAFile: os.Getenv("DEPLOYOPS_SCAN_CA_FILE"), SemgrepConfig: rules})

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	var logs []string
	results, err := r.Run(ctx, Request{
		SourceDir: src, Dockerfile: "Dockerfile", ImageID: strings.TrimSpace(string(id)),
		WorkDir: t.TempDir(), Scanners: security.Scanners,
	}, func(l string) { logs = append(logs, l) })
	if err != nil {
		t.Fatal(err)
	}
	t.Log(strings.Join(logs, "\n"))
	by := map[security.Scanner]security.ScanResult{}
	for _, res := range results {
		if res.Status != security.ScanSucceeded {
			t.Errorf("%s failed: %s", res.Scanner, res.Error)
		}
		by[res.Scanner] = res
		for _, f := range res.Findings {
			for _, field := range []string{f.Title, f.RuleID, f.Location, f.Component, f.Reference} {
				if strings.Contains(field, token) {
					t.Fatalf("%s leaked the secret in a finding", res.Scanner)
				}
			}
		}
	}
	if len(results) != len(security.Scanners) {
		t.Fatalf("%d results", len(results))
	}
	if g := by[security.Gitleaks]; len(g.Findings) != 2 {
		t.Fatalf("gitleaks must ignore the repository's own allowlists: %+v", g.Findings)
	}
	if h := by[security.Hadolint]; len(h.Findings) == 0 || !strings.HasPrefix(h.Findings[0].Location, "Dockerfile:") {
		t.Fatalf("hadolint %+v", h.Findings)
	}
	if s := by[security.Semgrep]; len(s.Findings) != 1 || s.Findings[0].Location != "server.js:2" || s.Version == "" {
		t.Fatalf("semgrep %+v", s)
	}
	lodash := false
	for _, f := range by[security.Trivy].Findings {
		lodash = lodash || (f.Component == "lodash" && f.Location == "package-lock.json")
	}
	if !lodash {
		t.Fatalf("trivy did not report lodash: %+v", by[security.Trivy].Findings)
	}
	if sb := by[security.Syft]; sb.Components < 5 || len(sb.SBOM) == 0 {
		t.Fatalf("sbom of %d components", sb.Components)
	}

	gate := security.Evaluate(security.DefaultPolicy(), results)
	if gate.Status != security.GateFailed || gate.Secrets != 2 || strings.Contains(gate.Summary(), token) {
		t.Fatalf("gate %+v", gate)
	}

	// A missing image fails the scanner, not the run.
	r = New(Options{CacheDir: cache, Images: map[security.Scanner]string{security.Hadolint: "deployops/does-not-exist:0"}})
	results, err = r.Run(ctx, Request{SourceDir: src, Dockerfile: "Dockerfile", WorkDir: t.TempDir(), Scanners: []security.Scanner{security.Hadolint}}, nil)
	if err != nil || len(results) != 1 || results[0].Status != security.ScanFailed || results[0].Error == "" {
		t.Fatalf("missing image %+v %v", results, err)
	}
}
