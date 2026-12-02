// Package scans exposes security policies and the security reports of
// deployments (specification §15.3, §15.4, ADR-012). Scans themselves run
// in the pipeline.
package scans

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/application"
	"deployops/internal/domain/authz"
	"deployops/internal/domain/deployment"
	"deployops/internal/domain/security"
)

// Store reads and writes policies and scan results.
type Store interface {
	GetPolicy(ctx context.Context, appID uuid.UUID) (security.Policy, *time.Time, bool, error)
	PutPolicy(ctx context.Context, appID uuid.UUID, p security.Policy, by uuid.UUID, at time.Time) error
	GetGate(ctx context.Context, deploymentID uuid.UUID) (security.Gate, error)
	ListScans(ctx context.Context, deploymentID uuid.UUID) ([]security.StoredScan, error)
	ListFindings(ctx context.Context, deploymentID uuid.UUID, f security.FindingFilter) ([]security.Finding, int, error)
}

// Applications reads applications.
type Applications interface {
	GetApplication(ctx context.Context, id uuid.UUID) (application.Application, error)
}

// Deployments reads deployments.
type Deployments interface {
	Get(ctx context.Context, id uuid.UUID) (deployment.Deployment, error)
}

// Service is the security report use case.
type Service struct {
	store   Store
	apps    Applications
	deps    Deployments
	dataDir string
	now     func() time.Time
}

// NewService assembles the use case; dataDir holds the SBOM files.
func NewService(store Store, apps Applications, deps Deployments, dataDir string, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{store: store, apps: apps, deps: deps, dataDir: dataDir, now: now}
}

var (
	errAppNotFound        = apperror.New(apperror.KindNotFound, "Application introuvable.")
	errDeploymentNotFound = apperror.New(apperror.KindNotFound, "Déploiement introuvable.")
	errNoSBOM             = apperror.New(apperror.KindNotFound, "Aucune SBOM pour ce déploiement (analyse non exécutée, Syft désactivé ou rétention dépassée).")
)

// PolicyView is a policy and whether it is the default one.
type PolicyView struct {
	Policy    security.Policy
	IsDefault bool
	UpdatedAt *time.Time
}

// GetPolicy returns the policy of an application.
func (s *Service) GetPolicy(ctx context.Context, p authz.Principal, appID uuid.UUID) (PolicyView, error) {
	if err := authz.Require(p, authz.ApplicationsRead); err != nil {
		return PolicyView{}, err
	}
	if err := s.appExists(ctx, appID); err != nil {
		return PolicyView{}, err
	}
	pol, at, found, err := s.store.GetPolicy(ctx, appID)
	if err != nil {
		return PolicyView{}, err
	}
	return PolicyView{Policy: pol, IsDefault: !found, UpdatedAt: at}, nil
}

// UpdatePolicy validates and stores the policy of an application. It
// applies to the next deployments.
func (s *Service) UpdatePolicy(ctx context.Context, p authz.Principal, appID uuid.UUID, pol security.Policy) (PolicyView, error) {
	if err := authz.Require(p, authz.ApplicationsWrite); err != nil {
		return PolicyView{}, err
	}
	if err := s.appExists(ctx, appID); err != nil {
		return PolicyView{}, err
	}
	pol, err := pol.Validate()
	if err != nil {
		return PolicyView{}, err
	}
	at := s.now()
	if err := s.store.PutPolicy(ctx, appID, pol, p.UserID, at); err != nil {
		return PolicyView{}, err
	}
	return PolicyView{Policy: pol, UpdatedAt: &at}, nil
}

func (s *Service) appExists(ctx context.Context, id uuid.UUID) error {
	_, err := s.apps.GetApplication(ctx, id)
	if errors.Is(err, application.ErrNotFound) {
		return errAppNotFound
	}
	return err
}

// Report is the security report of a deployment.
type Report struct {
	Gate  security.Gate
	Scans []security.StoredScan
}

func (s *Service) deployment(ctx context.Context, p authz.Principal, id uuid.UUID) (deployment.Deployment, error) {
	if err := authz.Require(p, authz.DeploymentsRead); err != nil {
		return deployment.Deployment{}, err
	}
	d, err := s.deps.Get(ctx, id)
	if errors.Is(err, deployment.ErrNotFound) {
		return d, errDeploymentNotFound
	}
	return d, err
}

// Report returns the Security Gate outcome and the scan summaries.
func (s *Service) Report(ctx context.Context, p authz.Principal, id uuid.UUID) (Report, error) {
	if _, err := s.deployment(ctx, p, id); err != nil {
		return Report{}, err
	}
	gate, err := s.store.GetGate(ctx, id)
	if err != nil {
		return Report{}, err
	}
	scans, err := s.store.ListScans(ctx, id)
	if err != nil {
		return Report{}, err
	}
	return Report{Gate: gate, Scans: scans}, nil
}

// MaxFindingsPage bounds one page of findings.
const MaxFindingsPage = 200

// Findings returns one page of the stored findings of a deployment.
func (s *Service) Findings(ctx context.Context, p authz.Principal, id uuid.UUID, f security.FindingFilter) ([]security.Finding, int, error) {
	if _, err := s.deployment(ctx, p, id); err != nil {
		return nil, 0, err
	}
	if f.Severity != "" && !f.Severity.Valid() {
		return nil, 0, invalid("severity", "Valeurs possibles : critical, high, medium, low, info.")
	}
	if f.Scanner != "" && !f.Scanner.Valid() {
		return nil, 0, invalid("scanner", "Scanner inconnu.")
	}
	switch f.Category {
	case "", security.Vulnerability, security.Secret, security.Code, security.Misconfiguration:
	default:
		return nil, 0, invalid("category", "Valeurs possibles : vulnerability, secret, code, misconfiguration.")
	}
	if f.Limit <= 0 || f.Limit > MaxFindingsPage {
		f.Limit = 50
	}
	if f.Offset < 0 {
		f.Offset = 0
	}
	return s.store.ListFindings(ctx, id, f)
}

// SBOM returns the CycloneDX document of a deployment.
func (s *Service) SBOM(ctx context.Context, p authz.Principal, id uuid.UUID) ([]byte, error) {
	if _, err := s.deployment(ctx, p, id); err != nil {
		return nil, err
	}
	gate, err := s.store.GetGate(ctx, id)
	if err != nil {
		return nil, err
	}
	rel := gate.SBOMPath
	if rel == "" || path.Clean(rel) != rel || !strings.HasPrefix(rel, "reports/"+id.String()+"/") {
		return nil, errNoSBOM
	}
	b, err := os.ReadFile(filepath.Join(s.dataDir, filepath.FromSlash(rel)))
	if errors.Is(err, os.ErrNotExist) {
		return nil, errNoSBOM
	}
	return b, err
}

func invalid(field, message string) error {
	return apperror.New(apperror.KindValidation, "Filtre invalide.", apperror.Detail{Field: field, Message: message})
}
