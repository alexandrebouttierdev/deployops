package pipeline

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/deployment"
	"deployops/internal/domain/security"
)

// ScanRequest describes what the scanners analyse.
type ScanRequest struct {
	SourceDir  string
	Dockerfile string // relative to SourceDir
	ImageID    string
	WorkDir    string
	Scanners   []security.Scanner
}

// Scanner runs the security scanners (ADR-012). It returns an error only
// when ctx ends; a scanner that cannot run yields a failed result.
type Scanner interface {
	Run(ctx context.Context, req ScanRequest, log func(string)) ([]security.ScanResult, error)
}

// SecurityStore reads policies and records scan results.
type SecurityStore interface {
	GetPolicy(ctx context.Context, appID uuid.UUID) (security.Policy, *time.Time, bool, error)
	SaveScan(ctx context.Context, deploymentID uuid.UUID, results []security.ScanResult, gate security.GateResult,
		policy security.Policy, sbomPath string, at time.Time) error
	// PruneBefore deletes old findings and returns the SBOM paths to remove.
	PruneBefore(ctx context.Context, before time.Time) (int64, []string, error)
}

// blockedError stops a deployment refused by the Security Gate.
type blockedError struct{ summary string }

func (e *blockedError) Error() string { return "blocked by the security gate: " + e.summary }

// scan runs the scanners on the sources and the built image, records the
// results and applies the Security Gate (§15.3).
func (r *run) scan(ctx context.Context, work string) error {
	s := r.s
	if err := r.transition(ctx, deployment.Scanning); err != nil {
		return err
	}
	if err := r.startStep(ctx, deployment.StepScan); err != nil {
		return err
	}
	if s.scanner == nil || s.security == nil {
		return r.endStep(ctx, deployment.StepSkipped, "Analyses de sécurité non configurées sur ce Worker.")
	}
	policy, _, _, err := s.security.GetPolicy(ctx, r.d.ApplicationID)
	if err != nil {
		return failf(err, "Politique de sécurité illisible")
	}

	var results []security.ScanResult
	if len(policy.Scanners) > 0 {
		r.logs.system(fmt.Sprintf("Analyses de sécurité : %d scanner(s), politique %s.", len(policy.Scanners), policy.Mode))
		sctx, cancel := context.WithTimeout(ctx, s.opts.ScanTimeout)
		cfg := r.d.Config
		results, err = s.scanner.Run(sctx, ScanRequest{
			SourceDir:  work,
			Dockerfile: path.Clean(path.Join(cfg.BuildContext, cfg.DockerfilePath)),
			ImageID:    r.d.ImageDigest,
			WorkDir:    filepath.Join(work + "-scan"),
			Scanners:   policy.Scanners,
		}, r.logs.system)
		timedOut := errors.Is(sctx.Err(), context.DeadlineExceeded)
		cancel()
		defer os.RemoveAll(work + "-scan")
		if err != nil && !timedOut {
			return err // the pipeline itself is cancelled
		}
		reason := "scanner non exécuté"
		if timedOut {
			reason = fmt.Sprintf("délai global des analyses dépassé (%s)", s.opts.ScanTimeout)
		}
		for _, sc := range policy.Scanners {
			if !slices.ContainsFunc(results, func(res security.ScanResult) bool { return res.Scanner == sc }) {
				results = append(results, security.ScanResult{
					Scanner: sc, Status: security.ScanFailed, StartedAt: s.now(), FinishedAt: s.now(), Error: reason,
				})
			}
		}
	} else {
		r.logs.system("Aucun scanner activé par la politique de sécurité.")
	}

	sbomPath, err := r.writeSBOM(results)
	if err != nil {
		r.logs.system("SBOM non enregistrée : " + err.Error())
	}
	gate := security.Evaluate(policy, results)
	if err := s.security.SaveScan(ctx, r.d.ID, results, gate, policy, sbomPath, s.now()); err != nil {
		return failf(err, "Résultats des analyses non enregistrés")
	}
	r.logs.system(fmt.Sprintf("Security Gate : %s. %s", gate.Status, gate.Summary()))

	switch gate.Status {
	case security.GateFailed:
		return &blockedError{summary: gate.Summary()}
	case security.GateWarning:
		return r.endStep(ctx, deployment.StepSucceeded, "Avertissement : "+gate.Summary())
	}
	return r.endStep(ctx, deployment.StepSucceeded, "")
}

// writeSBOM stores the SBOM produced by Syft under the data directory and
// returns its path relative to it.
func (r *run) writeSBOM(results []security.ScanResult) (string, error) {
	for _, res := range results {
		if res.Scanner != security.Syft || len(res.SBOM) == 0 {
			continue
		}
		rel := path.Join("reports", r.d.ID.String(), "sbom.cdx.json")
		dir := filepath.Join(r.s.opts.DataDir, "reports", r.d.ID.String())
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(dir, "sbom.cdx.json"), res.SBOM, 0o640); err != nil {
			return "", err
		}
		return rel, nil
	}
	return "", nil
}
