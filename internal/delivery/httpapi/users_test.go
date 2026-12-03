package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/authz"
	"deployops/internal/domain/user"
	"deployops/internal/usecase/users"
)

// linkSecret stands for the random token of a link (test value).
const linkSecret = "link-token-for-handler-tests"

type stubUsers struct {
	invite   users.InviteInput
	access   users.AccessInput
	setPass  users.SetPasswordInput
	change   users.ChangePasswordInput
	changeBy authz.Principal
	ip       string
}

var invitedID = uuid.MustParse("0b5c1d7e-0000-4000-8000-0000000000aa")

func (s *stubUsers) link(email string, role user.Role, purpose user.TokenPurpose) users.Link {
	return users.Link{
		User:    user.User{ID: invitedID, Email: email, Role: role, CreatedAt: testNow, UpdatedAt: testNow},
		Purpose: purpose, URL: "https://deploy.example.com/set-password#" + linkSecret, ExpiresAt: testNow.Add(72 * time.Hour),
	}
}
func (s *stubUsers) List(context.Context, authz.Principal) ([]user.Account, error) {
	exp, past := testNow.Add(time.Hour), testNow.Add(-time.Minute)
	return []user.Account{
		{User: user.User{ID: uuid.New(), Email: "a@example.com", Role: user.RoleAdministrator, Activated: true}},
		{User: user.User{ID: invitedID, Email: "v@example.com", Role: user.RoleViewer}, LinkExpiresAt: &exp},
		{User: user.User{ID: uuid.New(), Email: "late@example.com", Role: user.RoleViewer}, LinkExpiresAt: &past},
	}, nil
}
func (s *stubUsers) Invite(_ context.Context, _ authz.Principal, in users.InviteInput) (users.Link, error) {
	s.invite = in
	if in.Role == "root" {
		return users.Link{}, apperror.New(apperror.KindValidation, "Le rôle est invalide.")
	}
	return s.link(in.Email, user.Role(in.Role), user.PurposeActivation), nil
}
func (s *stubUsers) IssueLink(_ context.Context, _ authz.Principal, id uuid.UUID) (users.Link, error) {
	return s.link("v@example.com", user.RoleViewer, user.PurposeReset), nil
}
func (s *stubUsers) UpdateAccess(_ context.Context, _ authz.Principal, id uuid.UUID, in users.AccessInput) (user.User, error) {
	s.access = in
	now := testNow
	return user.User{ID: id, Email: "v@example.com", Role: user.RoleDeveloper, Activated: true, DisabledAt: &now}, nil
}
func (s *stubUsers) Delete(_ context.Context, p authz.Principal, id uuid.UUID) error {
	if id == p.UserID {
		return apperror.New(apperror.KindConflict, "self")
	}
	return nil
}
func (s *stubUsers) InspectLink(_ context.Context, raw, ip string) (users.LinkInfo, error) {
	s.ip = ip
	if raw != linkSecret {
		return users.LinkInfo{}, apperror.New(apperror.KindNotFound, "Ce lien est invalide.")
	}
	return users.LinkInfo{Email: "v@example.com", Purpose: user.PurposeActivation, ExpiresAt: testNow.Add(time.Hour)}, nil
}
func (s *stubUsers) SetPassword(_ context.Context, in users.SetPasswordInput) (user.User, error) {
	s.setPass = in
	return user.User{ID: invitedID, Email: "v@example.com", Role: user.RoleViewer, Activated: true}, nil
}
func (s *stubUsers) ChangePassword(_ context.Context, p authz.Principal, in users.ChangePasswordInput) error {
	s.change, s.changeBy = in, p
	return nil
}

func TestUserRoutes(t *testing.T) {
	stub := &stubUsers{}
	rec := &memAudit{}
	h, ck := newFeatureRouter(t, Dependencies{Users: stub, Audit: rec})

	for _, r := range []req{
		{method: "GET", path: "/api/v1/users"},
		{method: "POST", path: "/api/v1/users", body: `{}`},
		{method: "PUT", path: "/api/v1/auth/password", body: `{}`},
	} {
		if got := send(h, r); got.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without session = %d", r.method, r.path, got.Code)
		}
	}

	got := send(h, authed(req{method: "POST", path: "/api/v1/users", body: `{"email":"V@example.com","role":"viewer"}`}, ck))
	if got.Code != http.StatusCreated || stub.invite.Email != "V@example.com" || stub.invite.Role != "viewer" ||
		!strings.Contains(got.Body.String(), `"url":"https://deploy.example.com/set-password#`+linkSecret) ||
		!strings.Contains(got.Body.String(), `"purpose":"activation"`) || !strings.Contains(got.Body.String(), `"activated":false`) {
		t.Fatalf("invite = %d %s", got.Code, got.Body.String())
	}
	e := rec.last()
	if e.Action != "user.create" || e.ResourceID != invitedID.String() || e.Details["email"] != "V@example.com" || e.Details["role"] != "viewer" {
		t.Fatalf("audit create %+v", e)
	}
	if b, _ := json.Marshal(rec.entries); strings.Contains(string(b), linkSecret) {
		t.Fatal("the link must never be audited")
	}
	if got := send(h, authed(req{method: "POST", path: "/api/v1/users", body: `{"email":"x@example.com","role":"root"}`}, ck)); got.Code != http.StatusUnprocessableEntity && got.Code != http.StatusBadRequest {
		t.Fatalf("invalid role = %d", got.Code)
	}

	got = send(h, authed(req{method: "GET", path: "/api/v1/users"}, ck))
	if got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"link_expires_at":"2026-12-02T11:00:00Z","link_expired":false`) ||
		!strings.Contains(got.Body.String(), `"link_expires_at":"2026-12-02T09:59:00Z","link_expired":true`) || strings.Contains(got.Body.String(), "hash") {
		t.Fatalf("list = %d %s", got.Code, got.Body.String())
	}

	id := invitedID.String()
	got = send(h, authed(req{method: "PATCH", path: "/api/v1/users/" + id, body: `{"disabled":true}`}, ck))
	if got.Code != http.StatusOK || stub.access.Disabled == nil || !*stub.access.Disabled || stub.access.Role != nil ||
		!strings.Contains(got.Body.String(), `"disabled":true`) {
		t.Fatalf("update = %d %s %+v", got.Code, got.Body.String(), stub.access)
	}
	if e := rec.last(); e.Action != "user.update" || e.ResourceID != id || e.Details["disabled"] != "true" || e.Details["role"] != "developer" {
		t.Fatalf("audit update %+v", e)
	}
	got = send(h, authed(req{method: "POST", path: "/api/v1/users/" + id + "/password-link"}, ck))
	if got.Code != http.StatusCreated || !strings.Contains(got.Body.String(), `"purpose":"reset"`) {
		t.Fatalf("link = %d %s", got.Code, got.Body.String())
	}
	if e := rec.last(); e.Action != "user.password_link" || e.ResourceID != id || e.Details["purpose"] != "reset" {
		t.Fatalf("audit link %+v", e)
	}
	if got := send(h, authed(req{method: "DELETE", path: "/api/v1/users/" + id}, ck)); got.Code != http.StatusNoContent {
		t.Fatalf("delete = %d", got.Code)
	}
	if got := send(h, authed(req{method: "DELETE", path: "/api/v1/users/0b5c1d7e-0000-4000-8000-000000000001"}, ck)); got.Code != http.StatusConflict {
		t.Fatalf("delete self = %d", got.Code)
	}
	if got := send(h, authed(req{method: "PATCH", path: "/api/v1/users/not-a-uuid", body: `{}`}, ck)); got.Code == http.StatusOK {
		t.Fatal("path id not validated")
	}

	got = send(h, authed(req{method: "PUT", path: "/api/v1/auth/password", body: `{"current_password":"old one","new_password":"brand new password"}`}, ck))
	if got.Code != http.StatusNoContent || stub.change.Current != "old one" || stub.change.New != "brand new password" ||
		stub.changeBy.UserID.String() != "0b5c1d7e-0000-4000-8000-000000000001" {
		t.Fatalf("change password = %d %+v", got.Code, stub.change)
	}
	if e := rec.last(); e.Action != "auth.password_change" || e.ActorEmail != "dev@example.com" {
		t.Fatalf("audit change %+v", e)
	}
	if b, _ := json.Marshal(rec.entries); strings.Contains(string(b), "brand new password") || strings.Contains(string(b), "old one") {
		t.Fatal("passwords must never be audited")
	}
}

func TestPasswordLinkRoutesArePublic(t *testing.T) {
	stub := &stubUsers{}
	rec := &memAudit{}
	h, _ := newFeatureRouter(t, Dependencies{Users: stub, Audit: rec})

	got := send(h, req{method: "POST", path: "/api/v1/auth/password-link/inspect", body: `{"token":"` + linkSecret + `"}`})
	if got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"email":"v@example.com"`) || stub.ip == "" {
		t.Fatalf("inspect = %d %s", got.Code, got.Body.String())
	}
	if got := send(h, req{method: "POST", path: "/api/v1/auth/password-link/inspect", body: `{"token":"nope"}`}); got.Code != http.StatusNotFound {
		t.Fatalf("inspect unknown = %d", got.Code)
	}
	n := len(rec.entries)
	got = send(h, req{method: "POST", path: "/api/v1/auth/password-link", body: `{"token":"` + linkSecret + `","password":"un mot de passe solide"}`})
	if got.Code != http.StatusNoContent || stub.setPass.Token != linkSecret || stub.setPass.Password != "un mot de passe solide" || stub.setPass.ClientIP == "" {
		t.Fatalf("set password = %d %+v", got.Code, stub.setPass)
	}
	if len(rec.entries) != n+1 {
		t.Fatal("using a link must be audited, inspecting it must not")
	}
	e := rec.last()
	if e.Action != "auth.password_set" || e.ActorEmail != "v@example.com" || e.ResourceID != invitedID.String() {
		t.Fatalf("audit set %+v", e)
	}
	if b, _ := json.Marshal(rec.entries); strings.Contains(string(b), linkSecret) || strings.Contains(string(b), "un mot de passe") {
		t.Fatal("token or password audited")
	}
	// The CSRF guard still applies to these public routes.
	cross := req{method: "POST", path: "/api/v1/auth/password-link", body: `{}`, header: http.Header{"Sec-Fetch-Site": {"cross-site"}}}
	if got := send(h, cross); got.Code != http.StatusForbidden {
		t.Fatalf("cross-site = %d", got.Code)
	}
}
