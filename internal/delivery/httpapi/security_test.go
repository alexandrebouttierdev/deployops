package httpapi

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/authz"
	"deployops/internal/domain/security"
	"deployops/internal/usecase/scans"
)

type stubSecurity struct {
	lastPolicy security.Policy
	lastFilter security.FindingFilter
}

func (s *stubSecurity) GetPolicy(context.Context, authz.Principal, uuid.UUID) (scans.PolicyView, error) {
	return scans.PolicyView{Policy: security.DefaultPolicy(), IsDefault: true}, nil
}
func (s *stubSecurity) UpdatePolicy(_ context.Context, _ authz.Principal, _ uuid.UUID, p security.Policy) (scans.PolicyView, error) {
	s.lastPolicy = p
	if p.Mode == "strict" {
		return scans.PolicyView{}, apperror.New(apperror.KindValidation, "Politique de sécurité invalide.")
	}
	now := time.Now()
	return scans.PolicyView{Policy: p, UpdatedAt: &now}, nil
}
func (s *stubSecurity) Report(context.Context, authz.Principal, uuid.UUID) (scans.Report, error) {
	p := security.DefaultPolicy()
	return scans.Report{
		Gate:  security.Gate{Status: security.GateFailed, Summary: "1 secret détecté : règle github-pat dans config/prod.env:2", Policy: &p, SBOMPath: "reports/x/sbom.cdx.json"},
		Scans: []security.StoredScan{{Scanner: security.Gitleaks, Version: "8.30.1", Status: security.ScanSucceeded, Counts: security.Counts{security.Critical: 1}, FindingsStored: 1}},
	}, nil
}
func (s *stubSecurity) Findings(_ context.Context, _ authz.Principal, _ uuid.UUID, f security.FindingFilter) ([]security.Finding, int, error) {
	s.lastFilter = f
	return []security.Finding{{Scanner: security.Gitleaks, Category: security.Secret, Severity: security.Critical, RuleID: "github-pat", Location: "config/prod.env:2"}}, 1, nil
}
func (s *stubSecurity) SBOM(context.Context, authz.Principal, uuid.UUID) ([]byte, error) {
	return []byte(`{"bomFormat":"CycloneDX"}`), nil
}

func TestSecurityRoutes(t *testing.T) {
	stub := &stubSecurity{}
	h, ck := newFeatureRouter(t, Dependencies{Security: stub})
	app := "/api/v1/applications/" + appID.String() + "/security-policy"

	rec := send(h, authed(req{method: "GET", path: app}, ck))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"is_default":true`) || !strings.Contains(rec.Body.String(), `"max_findings":{"critical":0}`) {
		t.Fatalf("get policy = %d %s", rec.Code, rec.Body.String())
	}
	rec = send(h, authed(req{method: "PUT", path: app, body: `{"mode":"inform","scanners":["trivy","syft"],"required_scanners":["trivy"],"max_findings":{"high":3},"block_on_secrets":false}`}, ck))
	if rec.Code != http.StatusOK || stub.lastPolicy.Mode != security.Inform || len(stub.lastPolicy.Scanners) != 2 || stub.lastPolicy.MaxFindings[security.High] != 3 {
		t.Fatalf("put policy = %d %s %+v", rec.Code, rec.Body.String(), stub.lastPolicy)
	}
	if rec := send(h, authed(req{method: "PUT", path: app, body: `{"mode":"strict"}`}, ck)); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid policy = %d", rec.Code)
	}

	dep := "/api/v1/deployments/" + uuid.NewString()
	rec = send(h, authed(req{method: "GET", path: dep + "/security"}, ck))
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, `"status":"failed"`) || !strings.Contains(body, `"has_sbom":true`) ||
		!strings.Contains(body, `"counts":{"critical":1,"high":0,"info":0,"low":0,"medium":0}`) || strings.Contains(body, "reports/x") {
		t.Fatalf("report = %d %s", rec.Code, body)
	}
	rec = send(h, authed(req{method: "GET", path: dep + "/security/findings?severity=critical&category=secret&limit=10&offset=0"}, ck))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"total":1`) || stub.lastFilter.Severity != security.Critical ||
		stub.lastFilter.Category != security.Secret || stub.lastFilter.Limit != 10 {
		t.Fatalf("findings = %d %s %+v", rec.Code, rec.Body.String(), stub.lastFilter)
	}
	if rec := send(h, authed(req{method: "GET", path: dep + "/security/findings?limit=abc"}, ck)); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad limit = %d", rec.Code)
	}
	rec = send(h, authed(req{method: "GET", path: dep + "/sbom"}, ck))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/vnd.cyclonedx+json" ||
		!strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatalf("sbom = %d %v", rec.Code, rec.Header())
	}
	if rec := send(h, req{method: "GET", path: dep + "/sbom"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous sbom = %d", rec.Code)
	}
}
