package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/delivery/probe"
	"deployops/internal/domain/apperror"
	"deployops/internal/domain/session"
	"deployops/internal/domain/user"
	"deployops/internal/logging"
	"deployops/internal/usecase/auth"
	"deployops/internal/usecase/health"
)

var testNow = time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

// stubAuth accepts one account and tracks the sessions it issued.
type stubAuth struct {
	user     user.User
	tokens   map[string]bool
	loginErr error
	lastIP   string
	logouts  []string
}

func newStubAuth() *stubAuth {
	return &stubAuth{
		user:   user.User{ID: uuid.MustParse("0b5c1d7e-0000-4000-8000-000000000001"), Email: "dev@example.com", Role: user.RoleDeveloper, CreatedAt: testNow.Add(-time.Hour)},
		tokens: map[string]bool{},
	}
}

func (s *stubAuth) Login(_ context.Context, in auth.LoginInput) (auth.LoginResult, error) {
	s.lastIP = in.ClientIP
	if s.loginErr != nil {
		return auth.LoginResult{}, s.loginErr
	}
	if in.Email != s.user.Email || in.Password != "correct horse battery" {
		return auth.LoginResult{}, apperror.New(apperror.KindUnauthorized, "Adresse e-mail ou mot de passe incorrect.")
	}
	tok, _ := session.NewToken(nil)
	s.tokens[tok.Reveal()] = true
	return auth.LoginResult{User: s.user, Token: tok, ExpiresAt: testNow.Add(24 * time.Hour)}, nil
}

func (s *stubAuth) Authenticate(_ context.Context, raw string) (auth.Identity, error) {
	if !s.tokens[raw] {
		return auth.Identity{}, auth.ErrUnauthenticated
	}
	return auth.Identity{User: s.user, Session: session.Session{ExpiresAt: testNow.Add(24 * time.Hour)}}, nil
}

func (s *stubAuth) Logout(_ context.Context, raw string) error {
	s.logouts = append(s.logouts, raw)
	delete(s.tokens, raw)
	return nil
}

func newAuthRouter(t *testing.T, svc *stubAuth, cookie CookieConfig, origins ...string) http.Handler {
	t.Helper()
	logger := logging.New(io.Discard, slog.LevelDebug, logging.FormatJSON)
	h, err := NewRouter(Dependencies{
		Logger:         logger,
		Probe:          probe.NewHandler(health.NewService(time.Second), logger),
		Auth:           svc,
		Cookie:         cookie,
		TrustedOrigins: origins,
		Now:            func() time.Time { return testNow },
	})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

type req struct {
	method, path, body string
	header             http.Header
	cookies            []*http.Cookie
}

func send(h http.Handler, r req) *httptest.ResponseRecorder {
	hr := httptest.NewRequest(r.method, r.path, strings.NewReader(r.body))
	if r.body != "" {
		hr.Header.Set("Content-Type", "application/json")
	}
	for k, vs := range r.header {
		hr.Header.Del(k)
		for _, v := range vs {
			hr.Header.Add(k, v)
		}
	}
	for _, c := range r.cookies {
		hr.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, hr)
	return rec
}

const goodLogin = `{"email":"dev@example.com","password":"correct horse battery"}`

func sessionCookie(t *testing.T, rec *httptest.ResponseRecorder, name string) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no %s cookie in %v", name, rec.Header().Values("Set-Cookie"))
	return nil
}

func TestLoginSetsHardenedCookie(t *testing.T) {
	svc := newStubAuth()
	h := newAuthRouter(t, svc, CookieConfig{Secure: true})

	rec := send(h, req{method: http.MethodPost, path: "/api/v1/auth/login", body: goodLogin})
	if rec.Code != http.StatusOK {
		t.Fatalf("login = %d %s", rec.Code, rec.Body.String())
	}
	c := sessionCookie(t, rec, "__Host-deployops_session")
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.Domain != "" {
		t.Fatalf("cookie attributes = %+v", c)
	}
	if c.MaxAge != 24*3600 {
		t.Fatalf("MaxAge = %d, want the session lifetime", c.MaxAge)
	}
	if !svc.tokens[c.Value] {
		t.Fatal("cookie must carry the issued token")
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("auth responses must not be cached")
	}

	var body currentUserResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.User.Email != "dev@example.com" || body.User.Role != user.RoleDeveloper || len(body.Permissions) == 0 {
		t.Fatalf("body = %+v", body)
	}
	if strings.Contains(rec.Body.String(), c.Value) || strings.Contains(rec.Body.String(), "password") {
		t.Fatalf("body must not contain the token or password: %s", rec.Body.String())
	}
	if svc.lastIP == "" {
		t.Fatal("client IP must be passed for rate limiting")
	}
}

func TestInsecureCookieForLocalDevelopment(t *testing.T) {
	h := newAuthRouter(t, newStubAuth(), CookieConfig{Secure: false})
	rec := send(h, req{method: http.MethodPost, path: "/api/v1/auth/login", body: goodLogin})
	if c := sessionCookie(t, rec, "deployops_session"); c.Secure {
		t.Fatal("Secure must follow the configuration")
	}
}

func TestLoginErrors(t *testing.T) {
	svc := newStubAuth()
	h := newAuthRouter(t, svc, CookieConfig{})
	cases := []struct {
		name       string
		r          req
		wantStatus int
		wantCode   string
	}{
		{"bad password", req{method: "POST", path: "/api/v1/auth/login", body: `{"email":"dev@example.com","password":"nope"}`}, 401, CodeUnauthorized},
		{"malformed json", req{method: "POST", path: "/api/v1/auth/login", body: `{"email":`}, 400, CodeValidation},
		{"unknown field", req{method: "POST", path: "/api/v1/auth/login", body: `{"email":"a@b.c","password":"x","role":"administrator"}`}, 400, CodeValidation},
		{"trailing data", req{method: "POST", path: "/api/v1/auth/login", body: goodLogin + `{}`}, 400, CodeValidation},
		{"form encoded", req{method: "POST", path: "/api/v1/auth/login", body: "email=a&password=b",
			header: http.Header{"Content-Type": {"application/x-www-form-urlencoded"}}}, 415, CodeUnsupportedMedia},
		{"too large", req{method: "POST", path: "/api/v1/auth/login", body: `{"email":"` + strings.Repeat("a", maxBodyBytes) + `"}`}, 413, CodePayloadTooLarge},
		{"GET login", req{method: "GET", path: "/api/v1/auth/login"}, 405, CodeMethodNotAllowed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := send(h, c.r)
			if rec.Code != c.wantStatus || decodeError(t, rec).Code != c.wantCode {
				t.Fatalf("= %d %s, want %d %s", rec.Code, rec.Body.String(), c.wantStatus, c.wantCode)
			}
			if len(rec.Result().Cookies()) != 0 {
				t.Fatal("no cookie may be set on failure")
			}
		})
	}
}

func TestLoginRateLimitedSetsRetryAfter(t *testing.T) {
	svc := newStubAuth()
	svc.loginErr = apperror.RateLimited("Trop de tentatives.", 1500*time.Millisecond)
	rec := send(newAuthRouter(t, svc, CookieConfig{}), req{method: "POST", path: "/api/v1/auth/login", body: goodLogin})
	if rec.Code != http.StatusTooManyRequests || decodeError(t, rec).Code != CodeRateLimited {
		t.Fatalf("= %d %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Retry-After"); got != "2" {
		t.Fatalf("Retry-After = %q, want 2 (rounded up)", got)
	}
}

func TestMeRequiresSession(t *testing.T) {
	svc := newStubAuth()
	cookie := CookieConfig{}
	h := newAuthRouter(t, svc, cookie)

	rec := send(h, req{method: "GET", path: "/api/v1/auth/me"})
	if rec.Code != http.StatusUnauthorized || decodeError(t, rec).Code != CodeUnauthorized {
		t.Fatalf("anonymous /me = %d %s", rec.Code, rec.Body.String())
	}
	if len(rec.Result().Cookies()) != 0 {
		t.Fatal("no cookie to clear when none was sent")
	}

	stale := &http.Cookie{Name: cookie.Name(), Value: "stale"}
	rec = send(h, req{method: "GET", path: "/api/v1/auth/me", cookies: []*http.Cookie{stale}})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("stale cookie /me = %d", rec.Code)
	}
	if c := sessionCookie(t, rec, cookie.Name()); c.MaxAge >= 0 {
		t.Fatal("a rejected cookie must be cleared")
	}

	login := send(h, req{method: "POST", path: "/api/v1/auth/login", body: goodLogin})
	rec = send(h, req{method: "GET", path: "/api/v1/auth/me", cookies: []*http.Cookie{sessionCookie(t, login, cookie.Name())}})
	if rec.Code != http.StatusOK {
		t.Fatalf("/me = %d %s", rec.Code, rec.Body.String())
	}
	var body currentUserResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body.User.ID != svc.user.ID.String() || !body.Session.ExpiresAt.Equal(testNow.Add(24*time.Hour)) {
		t.Fatalf("/me body = %+v", body)
	}
}

func TestLogout(t *testing.T) {
	svc := newStubAuth()
	cookie := CookieConfig{Secure: true}
	h := newAuthRouter(t, svc, cookie)
	sc := sessionCookie(t, send(h, req{method: "POST", path: "/api/v1/auth/login", body: goodLogin}), cookie.Name())

	rec := send(h, req{method: "POST", path: "/api/v1/auth/logout", cookies: []*http.Cookie{sc}})
	if rec.Code != http.StatusNoContent {
		t.Fatalf("logout = %d %s", rec.Code, rec.Body.String())
	}
	if c := sessionCookie(t, rec, cookie.Name()); c.MaxAge >= 0 || c.Value != "" {
		t.Fatalf("logout must clear the cookie: %+v", c)
	}
	if len(svc.logouts) != 1 || svc.logouts[0] != sc.Value {
		t.Fatalf("logouts = %v", svc.logouts)
	}
	if rec := send(h, req{method: "GET", path: "/api/v1/auth/me", cookies: []*http.Cookie{sc}}); rec.Code != http.StatusUnauthorized {
		t.Fatal("the session must be unusable after logout")
	}
	if rec := send(h, req{method: "POST", path: "/api/v1/auth/logout"}); rec.Code != http.StatusNoContent {
		t.Fatalf("logout without session must be idempotent, got %d", rec.Code)
	}
}

func TestCrossOriginRequestsAreRejected(t *testing.T) {
	svc := newStubAuth()
	h := newAuthRouter(t, svc, CookieConfig{}, "https://console.example.com")

	cases := []struct {
		name   string
		header http.Header
		want   int
	}{
		{"cross-site fetch", http.Header{"Sec-Fetch-Site": {"cross-site"}}, http.StatusForbidden},
		{"foreign origin", http.Header{"Origin": {"https://evil.example"}}, http.StatusForbidden},
		{"same origin fetch", http.Header{"Sec-Fetch-Site": {"same-origin"}}, http.StatusOK},
		{"matching origin", http.Header{"Origin": {"http://example.com"}}, http.StatusOK},
		{"trusted origin", http.Header{"Origin": {"https://console.example.com"}, "Sec-Fetch-Site": {"cross-site"}}, http.StatusOK},
		{"non-browser client", nil, http.StatusOK},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := send(h, req{method: "POST", path: "/api/v1/auth/login", body: goodLogin, header: c.header})
			if rec.Code != c.want {
				t.Fatalf("= %d %s, want %d", rec.Code, rec.Body.String(), c.want)
			}
			if c.want == http.StatusForbidden && decodeError(t, rec).Code != CodeForbidden {
				t.Fatal("CSRF rejection must use the normalized error format")
			}
		})
	}

	// Safe methods stay allowed cross-origin (they must not change state).
	if rec := send(h, req{method: "GET", path: "/api/v1/auth/me", header: http.Header{"Sec-Fetch-Site": {"cross-site"}}}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("cross-site GET = %d, want 401 (not 403)", rec.Code)
	}
}

func TestInvalidTrustedOrigin(t *testing.T) {
	logger := logging.New(io.Discard, slog.LevelDebug, logging.FormatJSON)
	_, err := NewRouter(Dependencies{Logger: logger, Probe: probe.NewHandler(health.NewService(time.Second), logger),
		Auth: newStubAuth(), TrustedOrigins: []string{"not an origin"}})
	if err == nil {
		t.Fatal("an invalid trusted origin must be rejected")
	}
	if _, err := NewRouter(Dependencies{Logger: logger, Probe: probe.NewHandler(health.NewService(time.Second), logger)}); err == nil {
		t.Fatal("the auth service is required")
	}
}
