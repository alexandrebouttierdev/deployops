package scans

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/application"
	"deployops/internal/domain/authz"
	"deployops/internal/domain/deployment"
	"deployops/internal/domain/security"
	"deployops/internal/domain/user"
)

type fakeStore struct {
	policy *security.Policy
	gate   security.Gate
	filter security.FindingFilter
}

func (f *fakeStore) GetPolicy(context.Context, uuid.UUID) (security.Policy, *time.Time, bool, error) {
	if f.policy == nil {
		return security.DefaultPolicy(), nil, false, nil
	}
	now := time.Now()
	return *f.policy, &now, true, nil
}
func (f *fakeStore) PutPolicy(_ context.Context, _ uuid.UUID, p security.Policy, _ uuid.UUID, _ time.Time) error {
	f.policy = &p
	return nil
}
func (f *fakeStore) GetGate(context.Context, uuid.UUID) (security.Gate, error) { return f.gate, nil }
func (f *fakeStore) ListScans(context.Context, uuid.UUID) ([]security.StoredScan, error) {
	return []security.StoredScan{{Scanner: security.Trivy, Status: security.ScanSucceeded}}, nil
}
func (f *fakeStore) ListFindings(_ context.Context, _ uuid.UUID, filter security.FindingFilter) ([]security.Finding, int, error) {
	f.filter = filter
	return nil, 0, nil
}

type fakeApps map[uuid.UUID]bool

func (f fakeApps) GetApplication(_ context.Context, id uuid.UUID) (application.Application, error) {
	if !f[id] {
		return application.Application{}, application.ErrNotFound
	}
	return application.Application{ID: id}, nil
}

type fakeDeps map[uuid.UUID]bool

func (f fakeDeps) Get(_ context.Context, id uuid.UUID) (deployment.Deployment, error) {
	if !f[id] {
		return deployment.Deployment{}, deployment.ErrNotFound
	}
	return deployment.Deployment{ID: id}, nil
}

var (
	dev    = authz.Principal{UserID: uuid.New(), Role: user.RoleDeveloper}
	viewer = authz.Principal{UserID: uuid.New(), Role: user.RoleViewer}
)

func kind(err error) apperror.Kind {
	var e *apperror.Error
	if errors.As(err, &e) {
		return e.Kind
	}
	return ""
}

func TestPolicy(t *testing.T) {
	app := uuid.New()
	store := &fakeStore{}
	svc := NewService(store, fakeApps{app: true}, fakeDeps{}, t.TempDir(), nil)
	ctx := context.Background()

	v, err := svc.GetPolicy(ctx, viewer, app)
	if err != nil || !v.IsDefault || v.Policy.Mode != security.Enforce {
		t.Fatalf("%+v %v", v, err)
	}
	if _, err := svc.UpdatePolicy(ctx, viewer, app, security.DefaultPolicy()); kind(err) != apperror.KindForbidden {
		t.Fatalf("viewer update: %v", err)
	}
	if _, err := svc.UpdatePolicy(ctx, dev, app, security.Policy{Mode: "strict"}); kind(err) != apperror.KindValidation {
		t.Fatalf("invalid: %v", err)
	}
	v, err = svc.UpdatePolicy(ctx, dev, app, security.Policy{Mode: security.Inform, Scanners: []security.Scanner{security.Syft, security.Gitleaks}})
	if err != nil || v.IsDefault || v.Policy.Scanners[0] != security.Gitleaks || store.policy == nil {
		t.Fatalf("%+v %v", v, err)
	}
	if _, err := svc.GetPolicy(ctx, dev, uuid.New()); kind(err) != apperror.KindNotFound {
		t.Fatalf("unknown app: %v", err)
	}
}

func TestReportFindingsAndSBOM(t *testing.T) {
	dep := uuid.New()
	dataDir := t.TempDir()
	store := &fakeStore{gate: security.Gate{Status: security.GateFailed, Summary: "1 secret", SBOMPath: "reports/" + dep.String() + "/sbom.cdx.json"}}
	svc := NewService(store, fakeApps{}, fakeDeps{dep: true}, dataDir, nil)
	ctx := context.Background()

	r, err := svc.Report(ctx, viewer, dep)
	if err != nil || r.Gate.Status != security.GateFailed || len(r.Scans) != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := svc.Report(ctx, viewer, uuid.New()); kind(err) != apperror.KindNotFound {
		t.Fatalf("unknown: %v", err)
	}

	if _, _, err := svc.Findings(ctx, viewer, dep, security.FindingFilter{Severity: "urgent"}); kind(err) != apperror.KindValidation {
		t.Fatalf("bad severity: %v", err)
	}
	if _, _, err := svc.Findings(ctx, viewer, dep, security.FindingFilter{Category: "malware"}); kind(err) != apperror.KindValidation {
		t.Fatalf("bad category: %v", err)
	}
	if _, _, err := svc.Findings(ctx, viewer, dep, security.FindingFilter{Limit: 100000, Offset: -3, Scanner: security.Trivy}); err != nil ||
		store.filter.Limit != 50 || store.filter.Offset != 0 {
		t.Fatalf("paging %+v %v", store.filter, err)
	}

	if _, err := svc.SBOM(ctx, viewer, dep); kind(err) != apperror.KindNotFound {
		t.Fatalf("missing file: %v", err)
	}
	dir := filepath.Join(dataDir, "reports", dep.String())
	_ = os.MkdirAll(dir, 0o750)
	_ = os.WriteFile(filepath.Join(dir, "sbom.cdx.json"), []byte(`{"bomFormat":"CycloneDX"}`), 0o640)
	if b, err := svc.SBOM(ctx, viewer, dep); err != nil || string(b) != `{"bomFormat":"CycloneDX"}` {
		t.Fatalf("%s %v", b, err)
	}
	// A path outside the deployment's report directory is never read.
	store.gate.SBOMPath = "reports/" + dep.String() + "/../../../etc/passwd"
	if _, err := svc.SBOM(ctx, viewer, dep); kind(err) != apperror.KindNotFound {
		t.Fatalf("traversal: %v", err)
	}
	store.gate.SBOMPath = "reports/" + uuid.NewString() + "/sbom.cdx.json"
	if _, err := svc.SBOM(ctx, viewer, dep); kind(err) != apperror.KindNotFound {
		t.Fatalf("other deployment: %v", err)
	}
}
