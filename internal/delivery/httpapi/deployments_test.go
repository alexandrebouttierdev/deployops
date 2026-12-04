package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/authz"
	"deployops/internal/domain/deployment"
)

var depID = uuid.MustParse("7a6b3c2d-0000-4000-8000-0000000000cc")

type stubDeployments struct {
	lastEnv    string
	lastFilter deployment.Filter
	lastAfter  int64
	lastLimit  int
}

func (s *stubDeployments) dep(status deployment.Status) deployment.Deployment {
	return deployment.Deployment{
		ID: depID, ApplicationID: appID, Environment: "production", Status: status, Trigger: deployment.TriggerManual,
		CommitSHA: "6dcb09b5", ComposeFile: "name: x\n", QueuedAt: testNow,
		Steps: deployment.PlannedSteps(deployment.TriggerManual),
	}
}

func (s *stubDeployments) Deploy(_ context.Context, _ authz.Principal, _ uuid.UUID, env string) (deployment.Deployment, error) {
	s.lastEnv = env
	if env == "development" {
		return deployment.Deployment{}, apperror.New(apperror.KindNotFound, "Environnement non configuré pour cette application.")
	}
	return s.dep(deployment.Queued), nil
}
func (s *stubDeployments) Redeploy(context.Context, authz.Principal, uuid.UUID) (deployment.Deployment, error) {
	d := s.dep(deployment.Queued)
	d.Trigger, d.SourceDeploymentID = deployment.TriggerRedeploy, uuid.New()
	return d, nil
}
func (s *stubDeployments) Cancel(context.Context, authz.Principal, uuid.UUID) (deployment.Deployment, error) {
	return s.dep(deployment.Cancelled), nil
}
func (s *stubDeployments) Get(_ context.Context, _ authz.Principal, id uuid.UUID) (deployment.Deployment, error) {
	if id != depID {
		return deployment.Deployment{}, apperror.New(apperror.KindNotFound, "Déploiement introuvable.")
	}
	return s.dep(deployment.Building), nil
}
func (s *stubDeployments) List(_ context.Context, _ authz.Principal, f deployment.Filter) (deployment.List, error) {
	s.lastFilter = f
	return deployment.List{Items: []deployment.Deployment{s.dep(deployment.Succeeded)}, Total: 1}, nil
}
func (s *stubDeployments) Recent(_ context.Context, _ authz.Principal, f deployment.Filter) (deployment.RecentList, error) {
	s.lastFilter = f
	return deployment.RecentList{Items: []deployment.Recent{{Deployment: s.dep(deployment.Failed), ApplicationName: "Boutique", ApplicationSlug: "boutique"}}, Total: 1}, nil
}
func (s *stubDeployments) Logs(_ context.Context, _ authz.Principal, _ uuid.UUID, after int64, limit int) ([]deployment.LogLine, error) {
	s.lastAfter, s.lastLimit = after, limit
	return []deployment.LogLine{{Seq: after + 1, Step: deployment.StepBuild, Stream: "stdout", Line: "#1 DONE", CreatedAt: testNow}}, nil
}

func TestDeploymentRoutes(t *testing.T) {
	stub := &stubDeployments{}
	h, ck := newFeatureRouter(t, Dependencies{Deployments: stub})

	rec := send(h, authed(req{method: "POST", path: "/api/v1/applications/" + appID.String() + "/environments/production/deployments"}, ck))
	if rec.Code != http.StatusAccepted || rec.Header().Get("Location") != "/api/v1/deployments/"+depID.String() || stub.lastEnv != "production" {
		t.Fatalf("deploy = %d %s", rec.Code, rec.Body.String())
	}
	var body deploymentDetailResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body.Status != deployment.Queued || len(body.Steps) != 6 || body.TriggeredBy != nil {
		t.Fatalf("body = %+v", body)
	}

	if rec := send(h, authed(req{method: "POST", path: "/api/v1/applications/" + appID.String() + "/environments/development/deployments"}, ck)); rec.Code != http.StatusNotFound {
		t.Fatalf("unconfigured environment = %d", rec.Code)
	}

	rec = send(h, authed(req{method: "GET", path: "/api/v1/applications/" + appID.String() + "/deployments?environment=staging&page=2"}, ck))
	if rec.Code != http.StatusOK || stub.lastFilter.Environment != "staging" || stub.lastFilter.Page != 2 || stub.lastFilter.PerPage != deployment.DefaultPerPage ||
		!strings.Contains(rec.Body.String(), `"total":1`) {
		t.Fatalf("list = %d %s, filter %+v", rec.Code, rec.Body.String(), stub.lastFilter)
	}

	rec = send(h, authed(req{method: "GET", path: "/api/v1/deployments?environment=production&per_page=8"}, ck))
	if rec.Code != http.StatusOK || stub.lastFilter.Environment != "production" || stub.lastFilter.Page != 1 || stub.lastFilter.PerPage != 8 ||
		!strings.Contains(rec.Body.String(), `"application_name":"Boutique","application_slug":"boutique"`) ||
		!strings.Contains(rec.Body.String(), `"status":"failed"`) || strings.Contains(rec.Body.String(), "compose_file") {
		t.Fatalf("recent = %d %s, filter %+v", rec.Code, rec.Body.String(), stub.lastFilter)
	}
	if rec := send(h, authed(req{method: "GET", path: "/api/v1/deployments?per_page=500"}, ck)); rec.Code != http.StatusBadRequest {
		t.Fatalf("recent per_page=500 = %d", rec.Code)
	}
	if rec := send(h, req{method: "GET", path: "/api/v1/deployments"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous recent = %d", rec.Code)
	}

	rec = send(h, authed(req{method: "GET", path: "/api/v1/deployments/" + depID.String()}, ck))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"compose_file":"name: x\n"`) {
		t.Fatalf("get = %d %s", rec.Code, rec.Body.String())
	}

	rec = send(h, authed(req{method: "GET", path: "/api/v1/deployments/" + depID.String() + "/logs?after=41&limit=10"}, ck))
	if rec.Code != http.StatusOK || stub.lastAfter != 41 || stub.lastLimit != 10 || !strings.Contains(rec.Body.String(), `"seq":42`) {
		t.Fatalf("logs = %d %s", rec.Code, rec.Body.String())
	}
	for _, q := range []string{"after=-1", "limit=0", "limit=5000", "after=x"} {
		if rec := send(h, authed(req{method: "GET", path: "/api/v1/deployments/" + depID.String() + "/logs?" + q}, ck)); rec.Code != http.StatusBadRequest {
			t.Errorf("logs?%s = %d", q, rec.Code)
		}
	}

	rec = send(h, authed(req{method: "POST", path: "/api/v1/deployments/" + depID.String() + "/cancel"}, ck))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"cancelled"`) {
		t.Fatalf("cancel = %d %s", rec.Code, rec.Body.String())
	}
	rec = send(h, authed(req{method: "POST", path: "/api/v1/deployments/" + depID.String() + "/redeploy"}, ck))
	if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), `"trigger":"redeploy"`) {
		t.Fatalf("redeploy = %d %s", rec.Code, rec.Body.String())
	}

	if rec := send(h, req{method: "POST", path: "/api/v1/deployments/" + depID.String() + "/cancel"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous cancel = %d", rec.Code)
	}
	if rec := send(h, authed(req{method: "POST", path: "/api/v1/deployments/" + depID.String() + "/cancel", header: http.Header{"Sec-Fetch-Site": {"cross-site"}}}, ck)); rec.Code != http.StatusForbidden {
		t.Fatalf("cross-site cancel = %d", rec.Code)
	}
}
