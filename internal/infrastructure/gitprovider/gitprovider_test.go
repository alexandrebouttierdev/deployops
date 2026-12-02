package gitprovider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"deployops/internal/domain/git"
)

const testToken = git.Token("tok_SECRET_value")

// fakeAPI serves canned responses and records requests.
type fakeAPI struct {
	t        *testing.T
	mu       sync.Mutex
	requests []*http.Request
	routes   map[string]func(w http.ResponseWriter, r *http.Request)
}

func newFakeAPI(t *testing.T, prefix string, routes map[string]func(w http.ResponseWriter, r *http.Request)) (*httptest.Server, *fakeAPI) {
	t.Helper()
	f := &fakeAPI{t: t, routes: routes}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.requests = append(f.requests, r.Clone(context.Background()))
		f.mu.Unlock()
		path := strings.TrimPrefix(r.URL.EscapedPath(), prefix)
		h, ok := f.routes[path]
		if !ok {
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
			return
		}
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, f
}

func (f *fakeAPI) last() *http.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests[len(f.requests)-1]
}

func jsonBody(body string, headers ...string) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		for i := 0; i+1 < len(headers); i += 2 {
			w.Header().Set(headers[i], headers[i+1])
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, body)
	}
}

func status(code int, headers ...string) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		for i := 0; i+1 < len(headers); i += 2 {
			w.Header().Set(headers[i], headers[i+1])
		}
		w.WriteHeader(code)
		_, _ = fmt.Fprint(w, `{"message":"error"}`)
	}
}

func newClient(t *testing.T, kind git.ProviderKind, url string) *Client {
	t.Helper()
	c, err := New(kind, url, testToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestGitHub(t *testing.T) {
	srv, api := newFakeAPI(t, "/api/v3", map[string]func(http.ResponseWriter, *http.Request){
		"/user": jsonBody(`{"id":583231,"login":"octocat"}`, "github-authentication-token-expiration", "2027-01-15 10:00:00 UTC"),
		"/user/repos": jsonBody(`[{"id":1296269,"full_name":"octocat/Hello-World","default_branch":"main","clone_url":"https://github.com/octocat/Hello-World.git","html_url":"https://github.com/octocat/Hello-World","private":false,"updated_at":"2026-11-30T10:00:00Z"}]`,
			"Link", `<https://api.github.com/user/repos?page=3&per_page=1>; rel="next", <https://api.github.com/user/repos?page=9&per_page=1>; rel="last"`),
		"/repositories/1296269":                         jsonBody(`{"id":1296269,"full_name":"octocat/Hello-World","default_branch":"main","private":true}`),
		"/repositories/1296269/branches":                jsonBody(`[{"name":"main","commit":{"sha":"7fd1a60b01f91b314f59955a4e4d4e80d8edf11d"},"protected":true}]`),
		"/repositories/1296269/commits/feature%2Flogin": jsonBody(`{"sha":"6dcb09b5b57875f334f61aebed695e2e4193db5e","html_url":"https://github.com/octocat/Hello-World/commit/6dcb09b","commit":{"message":"Fix all the bugs","author":{"name":"Monalisa Octocat"},"committer":{"date":"2026-11-30T09:00:00Z"}}}`),
	})
	c := newClient(t, git.GitHub, srv.URL+"/api/v3")
	ctx := context.Background()

	acc, err := c.Verify(ctx)
	if err != nil || acc.ExternalID != "583231" || acc.Login != "octocat" {
		t.Fatalf("Verify = %+v, %v", acc, err)
	}
	if acc.TokenExpiresAt == nil || !acc.TokenExpiresAt.Equal(time.Date(2027, 1, 15, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("TokenExpiresAt = %v", acc.TokenExpiresAt)
	}
	r := api.last()
	if r.Header.Get("Authorization") != "Bearer "+testToken.Reveal() || r.Header.Get("X-GitHub-Api-Version") == "" || r.Header.Get("User-Agent") != "DeployOps" {
		t.Fatalf("headers = %v", r.Header)
	}

	repos, err := c.ListRepositories(ctx, git.PageRequest{Page: 2, PerPage: 1})
	if err != nil || len(repos.Items) != 1 || repos.NextPage != 3 {
		t.Fatalf("ListRepositories = %+v, %v", repos, err)
	}
	if got := repos.Items[0]; got.ExternalID != "1296269" || got.FullName != "octocat/Hello-World" || got.CloneURL == "" || got.Private {
		t.Fatalf("repo = %+v", got)
	}
	if q := api.last().URL.Query(); q.Get("page") != "2" || q.Get("per_page") != "1" {
		t.Fatalf("query = %v", q)
	}

	repo, err := c.GetRepository(ctx, "1296269")
	if err != nil || !repo.Private || repo.DefaultBranch != "main" {
		t.Fatalf("GetRepository = %+v, %v", repo, err)
	}

	branches, err := c.ListBranches(ctx, "1296269", git.PageRequest{})
	if err != nil || len(branches.Items) != 1 || branches.NextPage != 0 || !branches.Items[0].Protected {
		t.Fatalf("ListBranches = %+v, %v", branches, err)
	}
	if api.last().URL.Query().Get("per_page") != "30" {
		t.Fatal("default page size must be applied")
	}

	commit, err := c.GetCommit(ctx, "1296269", "feature/login")
	if err != nil || commit.SHA != "6dcb09b5b57875f334f61aebed695e2e4193db5e" || commit.AuthorName != "Monalisa Octocat" || commit.CommittedAt.IsZero() {
		t.Fatalf("GetCommit = %+v, %v", commit, err)
	}

	user, pass := c.CloneCredentials()
	if user != "x-access-token" || pass != testToken {
		t.Fatalf("clone credentials = %s", user)
	}
}

func TestGitLab(t *testing.T) {
	srv, api := newFakeAPI(t, "/api/v4", map[string]func(http.ResponseWriter, *http.Request){
		"/user":                                jsonBody(`{"id":42,"username":"jdoe"}`),
		"/personal_access_tokens/self":         jsonBody(`{"id":7,"expires_at":"2026-12-10","scopes":["read_api"]}`),
		"/projects":                            jsonBody(`[{"id":278964,"path_with_namespace":"group/app","default_branch":"main","http_url_to_repo":"https://gitlab.example.com/group/app.git","web_url":"https://gitlab.example.com/group/app","visibility":"public","last_activity_at":"2026-11-29T08:00:00Z"}]`, "X-Next-Page", "2"),
		"/projects/278964":                     jsonBody(`{"id":278964,"path_with_namespace":"group/app","default_branch":"develop","visibility":"private"}`),
		"/projects/278964/repository/branches": jsonBody(`[{"name":"develop","commit":{"id":"abc123"},"protected":false}]`, "X-Next-Page", ""),
		"/projects/278964/repository/commits/release%2F1.0": jsonBody(`{"id":"abc123","message":"Release","author_name":"Jane","committed_date":"2026-11-29T08:00:00+01:00","web_url":"https://gitlab.example.com/group/app/-/commit/abc123"}`),
	})
	c := newClient(t, git.GitLab, srv.URL+"/api/v4")
	ctx := context.Background()

	acc, err := c.Verify(ctx)
	if err != nil || acc.ExternalID != "42" || acc.Login != "jdoe" || acc.TokenExpiresAt == nil || acc.TokenExpiresAt.Format(time.DateOnly) != "2026-12-10" {
		t.Fatalf("Verify = %+v, %v", acc, err)
	}
	if api.last().Header.Get("Authorization") != "Bearer "+testToken.Reveal() {
		t.Fatal("GitLab requests must carry the bearer token")
	}

	repos, err := c.ListRepositories(ctx, git.PageRequest{Page: 1, PerPage: 20})
	if err != nil || repos.NextPage != 2 || repos.Items[0].FullName != "group/app" || repos.Items[0].Private {
		t.Fatalf("ListRepositories = %+v, %v", repos, err)
	}
	if q := api.last().URL.Query(); q.Get("membership") != "true" || q.Get("per_page") != "20" {
		t.Fatalf("query = %v", q)
	}

	repo, _ := c.GetRepository(ctx, "278964")
	if !repo.Private || repo.DefaultBranch != "develop" {
		t.Fatalf("GetRepository = %+v", repo)
	}
	branches, err := c.ListBranches(ctx, "278964", git.PageRequest{})
	if err != nil || branches.NextPage != 0 || branches.Items[0].CommitSHA != "abc123" {
		t.Fatalf("ListBranches = %+v, %v", branches, err)
	}
	commit, err := c.GetCommit(ctx, "278964", "release/1.0")
	if err != nil || commit.SHA != "abc123" || commit.CommittedAt.Location() != time.UTC {
		t.Fatalf("GetCommit = %+v, %v", commit, err)
	}
	if user, _ := c.CloneCredentials(); user != "oauth2" {
		t.Fatalf("clone user = %s", user)
	}
}

func TestGitLabWithoutTokenIntrospection(t *testing.T) {
	srv, _ := newFakeAPI(t, "", map[string]func(http.ResponseWriter, *http.Request){
		"/user":                        jsonBody(`{"id":42,"username":"jdoe"}`),
		"/personal_access_tokens/self": status(http.StatusForbidden),
	})
	acc, err := newClient(t, git.GitLab, srv.URL).Verify(context.Background())
	if err != nil || acc.TokenExpiresAt != nil {
		t.Fatalf("Verify = %+v, %v; expiry is optional", acc, err)
	}
}

func TestErrorMapping(t *testing.T) {
	cases := []struct {
		name    string
		handler func(http.ResponseWriter, *http.Request)
		want    error
	}{
		{"401", status(http.StatusUnauthorized), git.ErrInvalidCredentials},
		{"403 permissions", status(http.StatusForbidden), git.ErrAccessDenied},
		{"403 rate limit", status(http.StatusForbidden, "X-RateLimit-Remaining", "0"), git.ErrRateLimited},
		{"429", status(http.StatusTooManyRequests), git.ErrRateLimited},
		{"404", status(http.StatusNotFound), git.ErrNotFound},
		{"502", status(http.StatusBadGateway), git.ErrUnavailable},
		{"not json", jsonBody(`<html>`), git.ErrUnavailable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv, _ := newFakeAPI(t, "", map[string]func(http.ResponseWriter, *http.Request){"/user": c.handler})
			_, err := newClient(t, git.GitHub, srv.URL).Verify(context.Background())
			if !errors.Is(err, c.want) {
				t.Fatalf("error = %v, want %v", err, c.want)
			}
			if err != nil && strings.Contains(err.Error(), testToken.Reveal()) {
				t.Fatal("errors must not contain the token")
			}
		})
	}
}

func TestUnreachableProvider(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	_, err := newClient(t, git.GitLab, url).Verify(context.Background())
	if !errors.Is(err, git.ErrUnavailable) {
		t.Fatalf("error = %v, want ErrUnavailable", err)
	}
}

func TestOversizedResponse(t *testing.T) {
	big := `[` + strings.Repeat(`{"id":1,"full_name":"x"},`, maxResponseSize/20) + `{"id":1}]`
	srv, _ := newFakeAPI(t, "", map[string]func(http.ResponseWriter, *http.Request){"/user/repos": jsonBody(big)})
	_, err := newClient(t, git.GitHub, srv.URL).ListRepositories(context.Background(), git.PageRequest{})
	if !errors.Is(err, git.ErrUnavailable) {
		t.Fatalf("error = %v, want ErrUnavailable for oversized responses", err)
	}
}

func TestCrossOriginRedirectIsRefused(t *testing.T) {
	var leaked string
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		leaked = r.Header.Get("Authorization")
	}))
	defer other.Close()
	srv, _ := newFakeAPI(t, "", map[string]func(http.ResponseWriter, *http.Request){
		"/user": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, other.URL+"/steal", http.StatusFound)
		},
	})
	if _, err := newClient(t, git.GitHub, srv.URL).Verify(context.Background()); err == nil {
		t.Fatal("a redirect to another origin must fail")
	}
	if leaked != "" {
		t.Fatal("the token must not be sent to another origin")
	}
}

func TestInputsAreValidatedBeforeRequests(t *testing.T) {
	srv, api := newFakeAPI(t, "", nil)
	c := newClient(t, git.GitHub, srv.URL)
	ctx := context.Background()
	for _, id := range []string{"", "abc", "1/../../user", "0", "-1"} {
		if _, err := c.GetRepository(ctx, id); !errors.Is(err, git.ErrNotFound) {
			t.Errorf("GetRepository(%q) = %v", id, err)
		}
	}
	for _, ref := range []string{"", "../x", "a b", "x..y", "/abs", "a?b", "refs~1"} {
		if _, err := c.GetCommit(ctx, "1", ref); !errors.Is(err, git.ErrNotFound) {
			t.Errorf("GetCommit(%q) = %v", ref, err)
		}
	}
	if len(api.requests) != 0 {
		t.Fatalf("invalid inputs must not reach the provider: %d requests", len(api.requests))
	}
}

func TestNew(t *testing.T) {
	if _, err := New("bitbucket", "https://x.example.com", testToken, nil); err == nil {
		t.Fatal("unknown provider must be rejected")
	}
	if _, err := New(git.GitHub, "::", testToken, nil); err == nil {
		t.Fatal("invalid URL must be rejected")
	}
}

func TestNextFromLink(t *testing.T) {
	cases := map[string]int{
		"": 0,
		`<https://api.github.com/user/repos?page=2>; rel="next", <https://api.github.com/user/repos?page=5>; rel="last"`:  2,
		`<https://api.github.com/user/repos?page=1>; rel="prev", <https://api.github.com/user/repos?page=1>; rel="first"`: 0,
	}
	for link, want := range cases {
		if got := nextFromLink(link); got != want {
			t.Errorf("nextFromLink(%q) = %d, want %d", link, got, want)
		}
	}
}
