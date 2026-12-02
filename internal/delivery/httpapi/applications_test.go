package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/application"
	"deployops/internal/domain/authz"
	"deployops/internal/usecase/apps"
)

var appID = uuid.MustParse("1d3c8a9e-0000-4000-8000-0000000000bb")

type stubApps struct {
	lastCreate apps.CreateInput
	lastUpdate apps.UpdateInput
	lastFilter application.Filter
	lastEnv    string
	lastEnvIn  apps.EnvironmentInput
}

func (s *stubApps) app() application.Application {
	return application.Application{
		ID: appID, Slug: "mon-api", Name: "Mon API", ContainerPort: 8080, BuildContext: ".", DockerfilePath: "Dockerfile",
		Repository:   application.Repository{GitConnectionID: connID, ExternalID: "42", FullName: "acme/api", DefaultBranch: "main"},
		Environments: []application.EnvironmentConfig{{Environment: application.Production, Branch: "main"}},
		CreatedAt:    testNow, UpdatedAt: testNow,
	}
}

func (s *stubApps) Create(_ context.Context, _ authz.Principal, in apps.CreateInput) (application.Application, error) {
	s.lastCreate = in
	return s.app(), nil
}
func (s *stubApps) Get(_ context.Context, _ authz.Principal, id uuid.UUID) (application.Application, error) {
	if id != appID {
		return application.Application{}, apperror.New(apperror.KindNotFound, "Application introuvable.")
	}
	return s.app(), nil
}
func (s *stubApps) List(_ context.Context, _ authz.Principal, f application.Filter) (application.List, error) {
	s.lastFilter = f
	return application.List{Items: []application.Application{s.app()}, Total: 41}, nil
}
func (s *stubApps) Update(_ context.Context, _ authz.Principal, _ uuid.UUID, in apps.UpdateInput) (application.Application, error) {
	s.lastUpdate = in
	return s.app(), nil
}
func (s *stubApps) Delete(context.Context, authz.Principal, uuid.UUID) error { return nil }
func (s *stubApps) PutEnvironment(_ context.Context, _ authz.Principal, _ uuid.UUID, env string, in apps.EnvironmentInput) (application.Application, error) {
	s.lastEnv, s.lastEnvIn = env, in
	return s.app(), nil
}
func (s *stubApps) DeleteEnvironment(_ context.Context, _ authz.Principal, _ uuid.UUID, env string) error {
	s.lastEnv = env
	return nil
}

func TestApplicationRoutes(t *testing.T) {
	stub := &stubApps{}
	h, ck := newFeatureRouter(t, Dependencies{Applications: stub})
	base := "/api/v1/applications"

	rec := send(h, authed(req{method: "POST", path: base, body: `{"name":"Mon API","git_connection_id":"` + connID.String() +
		`","repository_external_id":"42","container_port":8080,"environments":[{"environment":"staging","branch":"develop","auto_deploy":true}]}`}, ck))
	if rec.Code != http.StatusCreated || rec.Header().Get("Location") != base+"/"+appID.String() {
		t.Fatalf("create = %d %s", rec.Code, rec.Body.String())
	}
	if in := stub.lastCreate; in.GitConnectionID != connID || len(in.Environments) != 1 || !in.Environments[0].AutoDeploy {
		t.Fatalf("create input = %+v", in)
	}
	var body applicationResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body.Environments[0].ComposeProject != "dop-mon-api-production" || body.Repository.FullName != "acme/api" {
		t.Fatalf("body = %+v", body)
	}

	rec = send(h, authed(req{method: "POST", path: base, body: `{"name":"x","git_connection_id":"nope"}`}, ck))
	if rec.Code != http.StatusBadRequest || decodeError(t, rec).Details[0].Field != "git_connection_id" {
		t.Fatalf("bad connection id = %d %s", rec.Code, rec.Body.String())
	}

	rec = send(h, authed(req{method: "GET", path: base + "?page=3&per_page=10&search=api"}, ck))
	var list applicationListResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if rec.Code != http.StatusOK || list.Total != 41 || list.Page != 3 || list.PerPage != 10 || stub.lastFilter.Search != "api" {
		t.Fatalf("list = %d %+v, filter %+v", rec.Code, list, stub.lastFilter)
	}
	if rec := send(h, authed(req{method: "GET", path: base + "?per_page=500"}, ck)); rec.Code != http.StatusBadRequest {
		t.Fatalf("per_page=500 = %d", rec.Code)
	}

	rec = send(h, authed(req{method: "PATCH", path: base + "/" + appID.String(), body: `{"container_port":3000}`}, ck))
	if rec.Code != http.StatusOK || stub.lastUpdate.ContainerPort == nil || *stub.lastUpdate.ContainerPort != 3000 || stub.lastUpdate.Name != nil {
		t.Fatalf("patch = %d, input %+v", rec.Code, stub.lastUpdate)
	}
	if rec := send(h, authed(req{method: "PATCH", path: base + "/" + appID.String(), body: `{"slug":"other"}`}, ck)); rec.Code != http.StatusBadRequest {
		t.Fatalf("the slug is immutable: unknown field must be rejected, got %d", rec.Code)
	}

	rec = send(h, authed(req{method: "PUT", path: base + "/" + appID.String() + "/environments/staging", body: `{"branch":"develop","auto_deploy":true}`}, ck))
	if rec.Code != http.StatusOK || stub.lastEnv != "staging" || stub.lastEnvIn.Branch != "develop" {
		t.Fatalf("put env = %d %s", rec.Code, rec.Body.String())
	}
	if rec := send(h, authed(req{method: "DELETE", path: base + "/" + appID.String() + "/environments/staging"}, ck)); rec.Code != http.StatusNoContent {
		t.Fatalf("delete env = %d", rec.Code)
	}
	if rec := send(h, authed(req{method: "DELETE", path: base + "/" + appID.String()}, ck)); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d", rec.Code)
	}
	if rec := send(h, authed(req{method: "GET", path: base + "/" + uuid.NewString()}, ck)); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown = %d", rec.Code)
	}
	if rec := send(h, req{method: "GET", path: base}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous = %d", rec.Code)
	}
}
