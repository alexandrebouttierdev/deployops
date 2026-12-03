// Package scanner runs the security scanners of the pipeline in confined
// containers and normalizes their reports (ADR-012).
package scanner

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"deployops/internal/domain/security"
	"deployops/internal/infrastructure/cmdexec"
)

// DefaultImages are the pinned scanner images (ADR-012).
var DefaultImages = map[security.Scanner]string{
	security.Semgrep:  "semgrep/semgrep:1.185.0",
	security.Gitleaks: "zricethezav/gitleaks:v8.30.1",
	security.Hadolint: "hadolint/hadolint:v2.15.1",
	security.Trivy:    "aquasec/trivy:0.76.2",
	security.Grype:    "anchore/grype:v0.121.3",
	security.Syft:     "anchore/syft:v1.57.1",
}

// Options configures the runner.
type Options struct {
	DockerBin string
	// Images overrides DefaultImages.
	Images map[security.Scanner]string
	// CacheDir holds the vulnerability databases (host path).
	CacheDir string
	// CAFile is a CA bundle trusted by the scanners (TLS proxy).
	CAFile string
	// SemgrepConfig is a registry rule set (p/default) or the absolute
	// path of a local rules file.
	SemgrepConfig string
	// User runs the scanners (non-root).
	User           string
	Memory, CPUs   string
	PIDs           int
	ScannerTimeout time.Duration
	Now            func() time.Time
}

func (o Options) withDefaults() Options {
	if o.DockerBin == "" {
		o.DockerBin = "docker"
	}
	if o.SemgrepConfig == "" {
		o.SemgrepConfig = "p/default"
	}
	if o.User == "" {
		o.User = "65534:65534"
	}
	if o.Memory == "" {
		o.Memory = "2g"
	}
	if o.CPUs == "" {
		o.CPUs = "2"
	}
	if o.PIDs == 0 {
		o.PIDs = 1024
	}
	if o.ScannerTimeout == 0 {
		o.ScannerTimeout = 5 * time.Minute
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	images := map[security.Scanner]string{}
	for k, v := range DefaultImages {
		images[k] = v
	}
	for k, v := range o.Images {
		images[k] = v
	}
	o.Images = images
	return o
}

// gitleaksConfig is the configuration imposed on Gitleaks: its default
// rules, nothing from the analysed repository.
const gitleaksConfig = "[extend]\nuseDefault = true\n"

// Runner runs scanners with the Docker CLI.
type Runner struct{ o Options }

// New returns a runner.
func New(o Options) *Runner { return &Runner{o: o.withDefaults()} }

// Image returns the image of a scanner.
func (r *Runner) Image(s security.Scanner) string { return r.o.Images[s] }

// Request describes what to scan.
type Request struct {
	// SourceDir is the checked-out repository, a disposable copy: the
	// runner may remove files that would let the repository weaken its
	// own scan.
	SourceDir string
	// Dockerfile is relative to SourceDir.
	Dockerfile string
	// ImageID is the built image (image scanners).
	ImageID string
	// WorkDir is a writable scratch directory, removed by the caller.
	WorkDir  string
	Scanners []security.Scanner
}

var (
	imageIDPattern    = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	dockerfilePattern = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)
)

func needsImage(s security.Scanner) bool {
	return s == security.Trivy || s == security.Grype || s == security.Syft
}

// Run executes the requested scanners one after the other. A scanner that
// cannot run yields a failed result; Run itself only fails on ctx.
func (r *Runner) Run(ctx context.Context, req Request, log func(string)) ([]security.ScanResult, error) {
	if log == nil {
		log = func(string) {}
	}
	var results []security.ScanResult
	imageErr := r.prepare(ctx, req)
	for _, s := range req.Scanners {
		if ctx.Err() != nil {
			return results, ctx.Err()
		}
		started := r.o.Now()
		res := security.ScanResult{Scanner: s, Version: imageTag(r.o.Images[s]), StartedAt: started}
		var err error
		if needsImage(s) && imageErr != nil {
			err = imageErr
		} else {
			err = r.scan(ctx, s, req, &res)
		}
		res.FinishedAt = r.o.Now()
		if ctx.Err() != nil {
			return results, ctx.Err()
		}
		if err != nil {
			res.Status, res.Error, res.Findings, res.Counts = security.ScanFailed, summarize(err), nil, nil
			log(fmt.Sprintf("%s : échec (%s).", s, res.Error))
		} else {
			res.Status = security.ScanSucceeded
			res.Counts = security.Count(res.Findings)
			log(describe(res))
		}
		results = append(results, res)
	}
	return results, nil
}

func describe(res security.ScanResult) string {
	d := res.FinishedAt.Sub(res.StartedAt).Round(100 * time.Millisecond)
	if res.Scanner == security.Syft {
		return fmt.Sprintf("syft : SBOM de %d composants (%s).", res.Components, d)
	}
	var parts []string
	for _, sev := range security.Severities {
		if n := res.Counts[sev]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, sev))
		}
	}
	if len(parts) == 0 {
		return fmt.Sprintf("%s : aucun constat (%s).", res.Scanner, d)
	}
	return fmt.Sprintf("%s : %s (%s).", res.Scanner, strings.Join(parts, ", "), d)
}

// prepare makes the directories readable by the scanner user and exports
// the image, so that no scanner needs the Docker socket.
func (r *Runner) prepare(ctx context.Context, req Request) error {
	_ = os.Chmod(req.SourceDir, 0o755)
	if err := os.MkdirAll(req.WorkDir, 0o755); err != nil {
		return err
	}
	needed := false
	for _, s := range req.Scanners {
		needed = needed || needsImage(s)
	}
	if !needed {
		return nil
	}
	if !imageIDPattern.MatchString(req.ImageID) {
		return fmt.Errorf("image invalide %q", req.ImageID)
	}
	dir := filepath.Join(req.WorkDir, "image")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tar := filepath.Join(dir, "image.tar")
	if _, err := cmdexec.Output(ctx, cmdexec.Command{Name: r.o.DockerBin, Args: []string{"image", "save", "-o", tar, req.ImageID}}); err != nil {
		return fmt.Errorf("export de l'image impossible : %w", err)
	}
	return os.Chmod(tar, 0o644)
}

func imageTag(image string) string {
	if i := strings.LastIndex(image, ":"); i >= 0 && !strings.Contains(image[i:], "/") {
		return strings.TrimPrefix(image[i+1:], "v")
	}
	return ""
}

// container describes one scanner run.
type container struct {
	scanner security.Scanner
	network bool
	mounts  []string // host:container[:ro]
	env     []string
	args    []string
}

func (r *Runner) outDir(req Request, s security.Scanner) (string, error) {
	dir := filepath.Join(req.WorkDir, "out", string(s))
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return "", err
	}
	return dir, os.Chmod(dir, 0o777)
}

func (r *Runner) cacheDir(s security.Scanner) (string, error) {
	if r.o.CacheDir == "" {
		return "", errors.New("répertoire de cache non configuré")
	}
	dir := filepath.Join(r.o.CacheDir, string(s))
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return "", err
	}
	return dir, os.Chmod(dir, 0o777)
}

func (r *Runner) scan(ctx context.Context, s security.Scanner, req Request, res *security.ScanResult) error {
	out, err := r.outDir(req, s)
	if err != nil {
		return err
	}
	src := req.SourceDir + ":" + srcMount + ":ro"
	work := filepath.Join(req.WorkDir, "image") + ":" + workMount + ":ro"
	report := func(name string) ([]byte, error) { return os.ReadFile(filepath.Join(out, name)) }

	switch s {
	case security.Gitleaks:
		// The analysed repository must not weaken its own scan: DeployOps
		// imposes the default rules (above a .gitleaks.toml of the
		// repository), ignores gitleaks:allow comments and removes the
		// .gitleaksignore that Gitleaks always reads from the scanned
		// directory (the checkout is disposable, the build is done).
		if err := os.Remove(filepath.Join(req.SourceDir, ".gitleaksignore")); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("neutralisation du .gitleaksignore impossible : %w", err)
		}
		if _, err := r.docker(ctx, container{scanner: s, mounts: []string{src, out + ":/out"},
			env: []string{"GITLEAKS_CONFIG_TOML=" + gitleaksConfig}, args: []string{
				"dir", srcMount, "--report-format", "json", "--report-path", "/out/report.json",
				"--redact=100", "--no-banner", "--exit-code", "0", "--log-level", "error",
				"--ignore-gitleaks-allow", "--gitleaks-ignore-path", "/tmp",
			}}); err != nil {
			return err
		}
		data, err := report("report.json")
		if err != nil {
			return err
		}
		res.Findings, err = ParseGitleaks(data)
		return err

	case security.Hadolint:
		if !dockerfilePattern.MatchString(req.Dockerfile) || strings.Contains(req.Dockerfile, "..") {
			return fmt.Errorf("chemin de Dockerfile invalide")
		}
		stdout, err := r.docker(ctx, container{scanner: s, mounts: []string{src}, args: []string{
			"hadolint", "--format", "json", "--no-fail", path.Join(srcMount, req.Dockerfile),
		}})
		if err != nil {
			return err
		}
		res.Findings, err = ParseHadolint([]byte(stdout), req.Dockerfile)
		return err

	case security.Semgrep:
		c := container{scanner: s, network: true, mounts: []string{src, out + ":/out"}}
		cfg := r.o.SemgrepConfig
		if filepath.IsAbs(cfg) {
			c.mounts = append(c.mounts, cfg+":/rules/semgrep.yaml:ro")
			cfg, c.network = "/rules/semgrep.yaml", false
		}
		c.args = []string{"semgrep", "scan", "--config", cfg, "--json", "--output", "/out/report.json",
			"--metrics", "off", "--disable-version-check", "--quiet", srcMount}
		if _, err := r.docker(ctx, c); err != nil {
			return err
		}
		data, err := report("report.json")
		if err != nil {
			return err
		}
		version, fs, err := ParseSemgrep(data)
		if version != "" {
			res.Version = version
		}
		res.Findings = fs
		return err

	case security.Trivy:
		cache, err := r.cacheDir(s)
		if err != nil {
			return err
		}
		common := []string{"--scanners", "vuln", "--format", "json", "--cache-dir", "/cache", "--quiet", "--skip-version-check"}
		mounts := []string{cache + ":/cache", out + ":/out"}
		// Dependencies of the sources, then the image.
		if _, err := r.docker(ctx, container{scanner: s, network: true, mounts: append(mounts, src),
			args: append(append([]string{"fs"}, common...), "--output", "/out/fs.json", srcMount)}); err != nil {
			return err
		}
		if _, err := r.docker(ctx, container{scanner: s, network: true, mounts: append(mounts, work),
			args: append(append([]string{"image", "--input", imageFile}, common...), "--output", "/out/image.json")}); err != nil {
			return err
		}
		for _, name := range []string{"fs.json", "image.json"} {
			data, err := report(name)
			if err != nil {
				return err
			}
			version, fs, err := ParseTrivy(data)
			if err != nil {
				return err
			}
			if version != "" {
				res.Version = version
			}
			res.Findings = append(res.Findings, fs...)
		}
		return nil

	case security.Grype:
		cache, err := r.cacheDir(s)
		if err != nil {
			return err
		}
		if _, err := r.docker(ctx, container{scanner: s, network: true, mounts: []string{cache + ":/cache", out + ":/out", work},
			env:  []string{"GRYPE_DB_CACHE_DIR=/cache", "GRYPE_CHECK_FOR_APP_UPDATE=false"},
			args: []string{"docker-archive:" + imageFile, "-o", "json", "--file", "/out/report.json", "-q"}}); err != nil {
			return err
		}
		data, err := report("report.json")
		if err != nil {
			return err
		}
		version, fs, err := ParseGrype(data)
		if version != "" {
			res.Version = version
		}
		res.Findings = fs
		return err

	case security.Syft:
		if _, err := r.docker(ctx, container{scanner: s, mounts: []string{out + ":/out", work},
			env:  []string{"SYFT_CHECK_FOR_APP_UPDATE=false"},
			args: []string{"docker-archive:" + imageFile, "-o", "cyclonedx-json=/out/sbom.cdx.json", "-q"}}); err != nil {
			return err
		}
		data, err := report("sbom.cdx.json")
		if err != nil {
			return err
		}
		n, err := SBOMInfo(data)
		res.SBOM, res.Components = data, n
		return err
	}
	return fmt.Errorf("scanner inconnu %q", s)
}

// docker runs one confined scanner container and returns its stdout.
func (r *Runner) docker(ctx context.Context, c container) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, r.o.ScannerTimeout)
	defer cancel()
	suffix := make([]byte, 6)
	_, _ = rand.Read(suffix)
	name := "dop-scan-" + string(c.scanner) + "-" + hex.EncodeToString(suffix)
	args := []string{"run", "--rm", "--name", name,
		"--user", r.o.User, "--read-only", "--tmpfs", "/tmp:rw,mode=1777,size=2g",
		"--cap-drop", "ALL", "--security-opt", "no-new-privileges:true",
		"--memory", r.o.Memory, "--cpus", r.o.CPUs, "--pids-limit", strconv.Itoa(r.o.PIDs),
		"-e", "HOME=/tmp", "-e", "TMPDIR=/tmp",
	}
	if !c.network {
		args = append(args, "--network", "none")
	}
	if r.o.CAFile != "" {
		args = append(args, "-v", r.o.CAFile+":/etc/deployops/ca.crt:ro", "-e", "SSL_CERT_FILE=/etc/deployops/ca.crt")
	}
	for _, m := range c.mounts {
		args = append(args, "-v", m)
	}
	for _, e := range c.env {
		args = append(args, "-e", e)
	}
	args = append(args, r.o.Images[c.scanner])
	args = append(args, c.args...)
	out, err := cmdexec.Output(ctx, cmdexec.Command{Name: r.o.DockerBin, Args: args})
	if ctx.Err() != nil {
		// The docker CLI is gone; the container may still run.
		kctx, kcancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer kcancel()
		_, _ = cmdexec.Output(kctx, cmdexec.Command{Name: r.o.DockerBin, Args: []string{"rm", "-f", name}})
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("délai dépassé (%s)", r.o.ScannerTimeout)
		}
		return "", ctx.Err()
	}
	return out, err
}

// summarize turns a failure into a short, single-line reason.
func summarize(err error) string {
	var exit *cmdexec.ExitError
	if errors.As(err, &exit) {
		msg := fmt.Sprintf("code de sortie %d", exit.Code)
		for i := len(exit.Tail) - 1; i >= 0; i-- {
			if line := strings.TrimSpace(exit.Tail[i]); line != "" {
				msg += " : " + line
				break
			}
		}
		err = errors.New(msg)
	}
	s := strings.Join(strings.Fields(err.Error()), " ")
	if len(s) > 300 {
		s = strings.ToValidUTF8(s[:300], "") + "…"
	}
	return s
}
