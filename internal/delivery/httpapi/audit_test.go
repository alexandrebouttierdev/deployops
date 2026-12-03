package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"deployops/internal/domain/audit"
	"deployops/internal/domain/authz"
)

type memAudit struct {
	mu      sync.Mutex
	entries []audit.Entry
}

func (m *memAudit) Record(_ context.Context, e audit.Entry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.entries = append(m.entries, e)
	return nil
}

func (m *memAudit) last() audit.Entry {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.entries[len(m.entries)-1]
}

type stubAuditLog struct{ f audit.Filter }

func (s *stubAuditLog) List(_ context.Context, _ authz.Principal, f audit.Filter) (audit.List, error) {
	s.f = f
	return audit.List{Items: []audit.Entry{{ID: 7, Action: "variable.set", Outcome: audit.Success, StatusCode: 200, Details: map[string]string{"key": "DB_PASSWORD"}}}, Page: f.Page, PerPage: f.PerPage, Total: 1}, nil
}

func TestAuditTrail(t *testing.T) {
	rec := &memAudit{}
	h, ck := newFeatureRouter(t, Dependencies{Audit: rec, EnvVars: &stubEnvVars{}})

	// The login of the helper is recorded with its actor.
	if e := rec.last(); e.Action != "auth.login" || e.Outcome != audit.Success || e.ActorEmail != "dev@example.com" || e.ActorID == uuid.Nil || e.ResourceID == "" {
		t.Fatalf("login %+v", e)
	}
	// A failed login keeps the attempted email, never the password.
	send(h, req{method: "POST", path: "/api/v1/auth/login", body: `{"email":"Mallory@Example.com","password":"hunter2-guess"}`})
	e := rec.last()
	if e.Action != "auth.login" || e.Outcome != audit.Denied || e.StatusCode != 401 || e.ActorEmail != "mallory@example.com" || e.ActorID != uuid.Nil {
		t.Fatalf("failed login %+v", e)
	}
	if b, _ := json.Marshal(rec.entries); strings.Contains(string(b), "hunter2") || strings.Contains(string(b), "correct horse") {
		t.Fatal("password recorded")
	}

	n := len(rec.entries)
	base := "/api/v1/applications/" + appID.String() + "/environments/production/variables"
	send(h, authed(req{method: "GET", path: base}, ck))
	if len(rec.entries) != n {
		t.Fatal("reads must not be audited")
	}
	send(h, authed(req{method: "PUT", path: base + "/DB_PASSWORD", body: `{"value":"s3cr3t-value","is_secret":true}`}, ck))
	e = rec.last()
	if e.Action != "variable.set" || e.ResourceType != "application" || e.ResourceID != appID.String() || e.Outcome != audit.Success ||
		e.Details["environment"] != "production" || e.Details["key"] != "DB_PASSWORD" || e.ActorEmail != "dev@example.com" || e.RequestID == "" {
		t.Fatalf("variable.set %+v", e)
	}
	if b, _ := json.Marshal(e); strings.Contains(string(b), "s3cr3t-value") {
		t.Fatal("variable value recorded")
	}
	// Anonymous attempts on protected routes are recorded as denied.
	send(h, req{method: "DELETE", path: base + "/DB_PASSWORD"})
	if e := rec.last(); e.Action != "variable.delete" || e.Outcome != audit.Denied || e.ActorID != uuid.Nil {
		t.Fatalf("anonymous delete %+v", e)
	}
	send(h, authed(req{method: "POST", path: "/api/v1/auth/logout"}, ck))
	if e := rec.last(); e.Action != "auth.logout" || e.ActorEmail != "dev@example.com" {
		t.Fatalf("logout %+v", e)
	}
}

func TestAuditLogRoute(t *testing.T) {
	stub := &stubAuditLog{}
	h, ck := newFeatureRouter(t, Dependencies{AuditLog: stub})
	actor := uuid.NewString()
	rec := send(h, authed(req{method: "GET", path: "/api/v1/audit-logs?action=variable&actor_id=" + actor + "&page=2&per_page=20"}, ck))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"action":"variable.set"`) || !strings.Contains(rec.Body.String(), `"actor_id":null`) {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	if stub.f.Action != "variable" || stub.f.ActorID.String() != actor || stub.f.Page != 2 || stub.f.PerPage != 20 {
		t.Fatalf("filter %+v", stub.f)
	}
	if rec := send(h, authed(req{method: "GET", path: "/api/v1/audit-logs?per_page=1000"}, ck)); rec.Code != http.StatusBadRequest {
		t.Fatalf("per_page = %d", rec.Code)
	}
	if rec := send(h, authed(req{method: "GET", path: "/api/v1/audit-logs?actor_id=nope"}, ck)); rec.Code != http.StatusBadRequest {
		t.Fatalf("actor_id = %d", rec.Code)
	}
}
