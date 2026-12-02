package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/deployment"
	"deployops/internal/domain/security"
)

type fakeScanner struct {
	mu      sync.Mutex
	results []security.ScanResult
	reqs    []ScanRequest
	block   bool // wait for ctx (timeout)
}

func (f *fakeScanner) Run(ctx context.Context, req ScanRequest, log func(string)) ([]security.ScanResult, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	f.mu.Unlock()
	if f.block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	log("analyse simulée")
	var out []security.ScanResult
	for _, s := range req.Scanners {
		res := ok(s)
		for _, r := range f.results {
			if r.Scanner == s {
				res = r
			}
		}
		out = append(out, res)
	}
	return out, nil
}

type fakeSecurity struct {
	mu     sync.Mutex
	policy *security.Policy
	saved  map[uuid.UUID]savedScan
}

type savedScan struct {
	results []security.ScanResult
	gate    security.GateResult
	policy  security.Policy
	sbom    string
}

func (f *fakeSecurity) GetPolicy(context.Context, uuid.UUID) (security.Policy, *time.Time, bool, error) {
	if f.policy == nil {
		return security.DefaultPolicy(), nil, false, nil
	}
	return *f.policy, nil, true, nil
}

func (f *fakeSecurity) SaveScan(_ context.Context, id uuid.UUID, results []security.ScanResult, gate security.GateResult,
	policy security.Policy, sbom string, _ time.Time,
) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.saved[id] = savedScan{results: results, gate: gate, policy: policy, sbom: sbom}
	return nil
}

func (f *fakeSecurity) PruneBefore(context.Context, time.Time) (int64, []string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var paths []string
	for id, s := range f.saved {
		if s.sbom != "" {
			paths = append(paths, s.sbom)
			s.sbom = ""
			f.saved[id] = s
		}
	}
	return 3, append(paths, "../etc/passwd"), nil
}

func scanFixture(t *testing.T, results ...security.ScanResult) (*fixture, *fakeScanner, *fakeSecurity, string) {
	t.Helper()
	f := newFixture(t)
	sc := &fakeScanner{results: results}
	sec := &fakeSecurity{saved: map[uuid.UUID]savedScan{}}
	dataDir := t.TempDir()
	f.svc = NewService(Deps{
		Store: f.store, Applications: &fakeApps{app: f.app}, Git: fakeGit{}, Variables: fakeVars{},
		Sources: f.src, Engine: f.engine, Prober: f.prober, Queue: f.queue, Logger: discard(),
		Scanner: sc, Security: sec,
	}, Options{
		DataDir: dataDir, Stabilization: 5 * time.Millisecond, PollInterval: time.Millisecond,
		HealthTimeout: 50 * time.Millisecond, Heartbeat: time.Hour, ScanTimeout: 200 * time.Millisecond,
	})
	return f, sc, sec, dataDir
}

func ok(s security.Scanner, fs ...security.Finding) security.ScanResult {
	return security.ScanResult{Scanner: s, Status: security.ScanSucceeded, Findings: fs, Counts: security.Count(fs)}
}

func TestSecurityGatePassesAndKeepsSBOM(t *testing.T) {
	sbom := []byte(`{"bomFormat":"CycloneDX","components":[]}`)
	syft := ok(security.Syft)
	syft.SBOM, syft.Components = sbom, 0
	f, sc, sec, dataDir := scanFixture(t,
		ok(security.Trivy, security.Finding{Scanner: security.Trivy, Category: security.Vulnerability, Severity: security.High, RuleID: "CVE-1", Component: "x", Version: "1"}),
		syft)
	d := f.manual(t)
	if err := f.svc.Run(context.Background(), d.ID); err != nil {
		t.Fatal(err)
	}
	got := f.get(t, d.ID)
	if got.Status != deployment.Succeeded || stepStatuses(got)[deployment.StepScan] != deployment.StepSucceeded {
		t.Fatalf("deployment %+v", got)
	}
	req := sc.reqs[0]
	if req.ImageID != imageID || req.Dockerfile != "Dockerfile" || req.SourceDir == "" || len(req.Scanners) != len(security.Scanners) {
		t.Fatalf("scan request %+v", req)
	}
	s := sec.saved[d.ID]
	if s.gate.Status != security.GatePassed || s.sbom != "reports/"+d.ID.String()+"/sbom.cdx.json" {
		t.Fatalf("saved %+v", s)
	}
	b, err := os.ReadFile(filepath.Join(dataDir, s.sbom))
	if err != nil || string(b) != string(sbom) {
		t.Fatalf("sbom file %q %v", b, err)
	}
	if fi, _ := os.Stat(filepath.Join(dataDir, s.sbom)); fi.Mode().Perm() != 0o640 {
		t.Fatalf("sbom mode %v", fi.Mode().Perm())
	}
	if _, err := os.Stat(req.WorkDir); !os.IsNotExist(err) {
		t.Fatal("scan work directory not removed")
	}
	if logs := f.store.logText(d.ID); !strings.Contains(logs, "scan|system|Security Gate : passed.") {
		t.Fatalf("logs %s", logs)
	}
}

func TestSecurityGateBlocksWithoutLeakingSecrets(t *testing.T) {
	f, _, _, _ := scanFixture(t, ok(security.Gitleaks, security.Finding{
		Scanner: security.Gitleaks, Category: security.Secret, Severity: security.Critical, RuleID: "github-pat", Location: "config/prod.env:2",
	}))
	d := f.manual(t)
	if err := f.svc.Run(context.Background(), d.ID); err != nil {
		t.Fatal(err)
	}
	got := f.get(t, d.ID)
	if got.Status != deployment.Blocked || !strings.Contains(got.ErrorSummary, "Bloqué par le Security Gate : 1 secret détecté : règle github-pat dans config/prod.env:2") {
		t.Fatalf("deployment %+v", got)
	}
	st := stepStatuses(got)
	if st[deployment.StepScan] != deployment.StepFailed || st[deployment.StepDeploy] != deployment.StepSkipped || st[deployment.StepVerify] != deployment.StepSkipped {
		t.Fatalf("steps %v", st)
	}
	if len(f.engine.deploys) != 0 {
		t.Fatal("blocked image deployed")
	}
}

func TestSecurityGateWarningAndInformMode(t *testing.T) {
	critical := security.Finding{Scanner: security.Trivy, Category: security.Vulnerability, Severity: security.Critical, RuleID: "CVE-9", Component: "openssl", Version: "3"}
	f, _, sec, _ := scanFixture(t, ok(security.Trivy, critical), security.ScanResult{Scanner: security.Grype, Status: security.ScanFailed, Error: "base inaccessible"})
	sec.policy = &security.Policy{Mode: security.Inform, Scanners: []security.Scanner{security.Trivy, security.Grype}, MaxFindings: map[security.Severity]int{security.Critical: 0}}
	d := f.manual(t)
	if err := f.svc.Run(context.Background(), d.ID); err != nil {
		t.Fatal(err)
	}
	got := f.get(t, d.ID)
	if got.Status != deployment.Succeeded {
		t.Fatalf("inform mode must deploy: %+v", got)
	}
	for _, s := range got.Steps {
		if s.Name == deployment.StepScan && !strings.HasPrefix(s.ErrorSummary, "Avertissement : 1 constat de sévérité critique (maximum 0)") {
			t.Fatalf("scan step summary %q", s.ErrorSummary)
		}
	}
	if g := sec.saved[d.ID].gate; g.Status != security.GateWarning || len(g.Warnings) != 1 {
		t.Fatalf("gate %+v", g)
	}
}

func TestScanTimeoutFailsScanners(t *testing.T) {
	f, sc, sec, _ := scanFixture(t)
	sc.block = true
	sec.policy = &security.Policy{Mode: security.Enforce, Scanners: []security.Scanner{security.Trivy}, RequiredScanners: []security.Scanner{security.Trivy}}
	d := f.manual(t)
	if err := f.svc.Run(context.Background(), d.ID); err != nil {
		t.Fatal(err)
	}
	got := f.get(t, d.ID)
	if got.Status != deployment.Blocked || !strings.Contains(got.ErrorSummary, "délai global des analyses dépassé") {
		t.Fatalf("deployment %+v", got)
	}
}

func TestScanSkippedWithoutScanner(t *testing.T) {
	f := newFixture(t) // no scanner configured
	d := f.manual(t)
	if err := f.svc.Run(context.Background(), d.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.get(t, d.ID); got.Status != deployment.Succeeded || stepStatuses(got)[deployment.StepScan] != deployment.StepSkipped {
		t.Fatalf("%+v", got)
	}
}

func TestPruneRemovesSBOMs(t *testing.T) {
	syft := ok(security.Syft)
	syft.SBOM = []byte(`{"bomFormat":"CycloneDX"}`)
	f, _, sec, dataDir := scanFixture(t, syft)
	d := f.manual(t)
	if err := f.svc.Run(context.Background(), d.ID); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dataDir, sec.saved[d.ID].sbom)
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	rep, err := f.svc.Prune(context.Background())
	if err != nil || rep.Findings != 3 || rep.SBOMs != 1 {
		t.Fatalf("%+v %v", rep, err)
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatal("report directory kept")
	}
}
