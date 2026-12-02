package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/delivery/probe"
	"deployops/internal/domain/apperror"
	"deployops/internal/domain/authz"
	"deployops/internal/domain/git"
	"deployops/internal/logging"
	"deployops/internal/usecase/gitconn"
	"deployops/internal/usecase/health"
)

var connID = uuid.MustParse("6f1c2a52-0000-4000-8000-0000000000aa")

// stubGitConnections records calls and answers with fixed data.
type stubGitConnections struct {
	lastCreate gitconn.CreateInput
	lastPage   git.PageRequest
	lastRepo   string
	lastP      authz.Principal
	err        error
}

func (s *stubGitConnections) conn() git.Connection {
	exp := testNow.Add(5 * 24 * time.Hour)
	return git.Connection{
		ID: connID, Provider: git.GitHub, Name: "GitHub", APIURL: "https://api.github.com",
		ExternalAccountID: "100", AccountLogin: "octocat", Status: git.ConnectionActive,
		TokenExpiresAt: &exp, LastVerifiedAt: testNow, CreatedAt: testNow, UpdatedAt: testNow,
	}
}

func (s *stubGitConnections) Create(_ context.Context, p authz.Principal, in gitconn.CreateInput) (git.Connection, error) {
	s.lastP, s.lastCreate = p, in
	return s.conn(), s.err
}
func (s *stubGitConnections) List(_ context.Context, p authz.Principal) ([]git.Connection, error) {
	s.lastP = p
	return []git.Connection{s.conn()}, s.err
}
func (s *stubGitConnections) Get(_ context.Context, _ authz.Principal, id uuid.UUID) (git.Connection, error) {
	if id != connID {
		return git.Connection{}, apperror.New(apperror.KindNotFound, "Connexion Git introuvable.")
	}
	return s.conn(), s.err
}
func (s *stubGitConnections) Rename(_ context.Context, _ authz.Principal, _ uuid.UUID, name string) (git.Connection, error) {
	c := s.conn()
	c.Name = name
	return c, s.err
}
func (s *stubGitConnections) ReplaceToken(context.Context, authz.Principal, uuid.UUID, string) (git.Connection, error) {
	return s.conn(), s.err
}
func (s *stubGitConnections) Verify(context.Context, authz.Principal, uuid.UUID) (git.Connection, error) {
	return s.conn(), s.err
}
func (s *stubGitConnections) Delete(context.Context, authz.Principal, uuid.UUID) error { return s.err }
func (s *stubGitConnections) ListRepositories(_ context.Context, _ authz.Principal, _ uuid.UUID, p git.PageRequest) (git.Page[git.Repository], error) {
	s.lastPage = p
	return git.Page[git.Repository]{Items: []git.Repository{{ExternalID: "42", FullName: "acme/api", CloneURL: "https://x"}}, NextPage: 3}, s.err
}
func (s *stubGitConnections) ListBranches(_ context.Context, _ authz.Principal, _ uuid.UUID, repo string, p git.PageRequest) (git.Page[git.Branch], error) {
	s.lastRepo, s.lastPage = repo, p
	return git.Page[git.Branch]{Items: []git.Branch{{Name: "main", CommitSHA: "abc"}}}, s.err
}

// newFeatureRouter returns a router with every feature stub and a valid
// session cookie for the stub user.
func newFeatureRouter(t *testing.T, deps Dependencies) (http.Handler, *http.Cookie) {
	t.Helper()
	logger := logging.New(io.Discard, slog.LevelDebug, logging.FormatJSON)
	svc := newStubAuth()
	deps.Logger = logger
	deps.Probe = probe.NewHandler(health.NewService(time.Second), logger)
	deps.Auth = svc
	deps.Now = func() time.Time { return testNow }
	h, err := NewRouter(deps)
	if err != nil {
		t.Fatal(err)
	}
	login := send(h, req{method: "POST", path: "/api/v1/auth/login", body: goodLogin})
	return h, sessionCookie(t, login, deps.Cookie.Name())
}

func authed(r req, c *http.Cookie) req {
	r.cookies = append(r.cookies, c)
	return r
}

func TestGitConnectionsRequireSession(t *testing.T) {
	h, _ := newFeatureRouter(t, Dependencies{GitConnections: &stubGitConnections{}})
	for _, r := range []req{
		{method: "GET", path: "/api/v1/git-connections"},
		{method: "POST", path: "/api/v1/git-connections", body: `{}`},
		{method: "GET", path: "/api/v1/git-connections/" + connID.String() + "/repositories"},
	} {
		if rec := send(h, r); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s = %d, want 401", r.method, r.path, rec.Code)
		}
	}
}

func TestCreateGitConnection(t *testing.T) {
	stub := &stubGitConnections{}
	h, ck := newFeatureRouter(t, Dependencies{GitConnections: stub})

	rec := send(h, authed(req{method: "POST", path: "/api/v1/git-connections",
		body: `{"provider":"github","name":"GitHub","token":"ghp_SECRET"}`}, ck))
	if rec.Code != http.StatusCreated || rec.Header().Get("Location") != "/api/v1/git-connections/"+connID.String() {
		t.Fatalf("create = %d %s", rec.Code, rec.Body.String())
	}
	if stub.lastCreate.Token != "ghp_SECRET" || stub.lastCreate.Provider != "github" || stub.lastP.UserID == uuid.Nil {
		t.Fatalf("input = %+v, principal %+v", stub.lastCreate, stub.lastP)
	}
	if strings.Contains(rec.Body.String(), "ghp_SECRET") || strings.Contains(rec.Body.String(), "token\":\"") {
		t.Fatalf("the token must never be returned: %s", rec.Body.String())
	}
	var body gitConnectionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !body.TokenExpiring || body.AccountLogin != "octocat" || body.TokenExpiresAt == nil {
		t.Fatalf("body = %+v", body)
	}
}

func TestGitConnectionErrorsAndIDs(t *testing.T) {
	stub := &stubGitConnections{}
	h, ck := newFeatureRouter(t, Dependencies{GitConnections: stub})

	if rec := send(h, authed(req{method: "GET", path: "/api/v1/git-connections/not-a-uuid"}, ck)); rec.Code != http.StatusNotFound {
		t.Fatalf("malformed id = %d", rec.Code)
	}
	if rec := send(h, authed(req{method: "GET", path: "/api/v1/git-connections/" + uuid.NewString()}, ck)); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown id = %d", rec.Code)
	}

	stub.err = apperror.New(apperror.KindForbidden, "Interdit.")
	if rec := send(h, authed(req{method: "DELETE", path: "/api/v1/git-connections/" + connID.String()}, ck)); rec.Code != http.StatusForbidden {
		t.Fatalf("forbidden delete = %d", rec.Code)
	}
	stub.err = nil
	if rec := send(h, authed(req{method: "DELETE", path: "/api/v1/git-connections/" + connID.String()}, ck)); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d", rec.Code)
	}

	rec := send(h, authed(req{method: "PATCH", path: "/api/v1/git-connections/" + connID.String(), body: `{"name":"Nouveau"}`}, ck))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name":"Nouveau"`) {
		t.Fatalf("rename = %d %s", rec.Code, rec.Body.String())
	}
	for _, path := range []string{"/token", "/verify"} {
		method := map[string]string{"/token": "PUT", "/verify": "POST"}[path]
		body := map[string]string{"/token": `{"token":"x"}`, "/verify": ""}[path]
		if rec := send(h, authed(req{method: method, path: "/api/v1/git-connections/" + connID.String() + path, body: body}, ck)); rec.Code != http.StatusOK {
			t.Errorf("%s %s = %d %s", method, path, rec.Code, rec.Body.String())
		}
	}
}

func TestListRepositoriesAndBranches(t *testing.T) {
	stub := &stubGitConnections{}
	h, ck := newFeatureRouter(t, Dependencies{GitConnections: stub})
	base := "/api/v1/git-connections/" + connID.String()

	rec := send(h, authed(req{method: "GET", path: base + "/repositories?page=2&per_page=50"}, ck))
	if rec.Code != http.StatusOK || stub.lastPage != (git.PageRequest{Page: 2, PerPage: 50}) {
		t.Fatalf("repositories = %d %s, page %+v", rec.Code, rec.Body.String(), stub.lastPage)
	}
	var page struct {
		Items    []map[string]any `json:"items"`
		NextPage *int             `json:"next_page"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &page)
	if len(page.Items) != 1 || page.NextPage == nil || *page.NextPage != 3 || page.Items[0]["clone_url"] != nil {
		t.Fatalf("page = %+v", page)
	}

	rec = send(h, authed(req{method: "GET", path: base + "/repositories/42/branches"}, ck))
	if rec.Code != http.StatusOK || stub.lastRepo != "42" || !strings.Contains(rec.Body.String(), `"next_page":null`) {
		t.Fatalf("branches = %d %s", rec.Code, rec.Body.String())
	}

	for _, q := range []string{"page=0", "per_page=101", "page=abc"} {
		rec := send(h, authed(req{method: "GET", path: base + "/repositories?" + q}, ck))
		if rec.Code != http.StatusBadRequest || decodeError(t, rec).Code != CodeValidation {
			t.Errorf("?%s = %d %s", q, rec.Code, rec.Body.String())
		}
	}
}

func TestGitConnectionRoutesAbsentWithoutService(t *testing.T) {
	h, ck := newFeatureRouter(t, Dependencies{})
	if rec := send(h, authed(req{method: "GET", path: "/api/v1/git-connections"}, ck)); rec.Code != http.StatusNotFound {
		t.Fatalf("routes of a nil service must not exist, got %d", rec.Code)
	}
}
