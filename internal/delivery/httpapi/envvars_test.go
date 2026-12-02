package httpapi

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"deployops/internal/domain/authz"
	"deployops/internal/domain/envvar"
	"deployops/internal/usecase/envvars"
)

type stubEnvVars struct {
	lastEnv, lastKey string
	lastIn           envvars.SetInput
}

func (s *stubEnvVars) List(context.Context, authz.Principal, uuid.UUID, string) ([]envvar.Variable, error) {
	return []envvar.Variable{{Key: "DB_PASSWORD", Value: "must-not-leak", IsSecret: true}, {Key: "PORT", Value: "8080"}}, nil
}
func (s *stubEnvVars) Set(_ context.Context, _ authz.Principal, _ uuid.UUID, env, key string, in envvars.SetInput) (envvar.Variable, error) {
	s.lastEnv, s.lastKey, s.lastIn = env, key, in
	return envvar.Variable{Key: key, Value: in.Value, IsSecret: in.IsSecret}, nil
}
func (s *stubEnvVars) Delete(_ context.Context, _ authz.Principal, _ uuid.UUID, env, key string) error {
	s.lastEnv, s.lastKey = env, key
	return nil
}

func TestEnvVarRoutesNeverReturnSecrets(t *testing.T) {
	stub := &stubEnvVars{}
	h, ck := newFeatureRouter(t, Dependencies{EnvVars: stub})
	base := "/api/v1/applications/" + appID.String() + "/environments/production/variables"

	rec := send(h, authed(req{method: "GET", path: base}, ck))
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "must-not-leak") {
		t.Fatalf("list = %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `{"key":"DB_PASSWORD","value":null,"is_secret":true`) ||
		!strings.Contains(rec.Body.String(), `"key":"PORT","value":"8080"`) {
		t.Fatalf("list body = %s", rec.Body.String())
	}

	rec = send(h, authed(req{method: "PUT", path: base + "/API_TOKEN", body: `{"value":"tok_123","is_secret":true}`}, ck))
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "tok_123") {
		t.Fatalf("put secret = %d %s", rec.Code, rec.Body.String())
	}
	if stub.lastEnv != "production" || stub.lastKey != "API_TOKEN" || stub.lastIn.Value != "tok_123" || !stub.lastIn.IsSecret {
		t.Fatalf("input = %s %s %+v", stub.lastEnv, stub.lastKey, stub.lastIn)
	}

	if rec := send(h, authed(req{method: "DELETE", path: base + "/API_TOKEN"}, ck)); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d", rec.Code)
	}
}
