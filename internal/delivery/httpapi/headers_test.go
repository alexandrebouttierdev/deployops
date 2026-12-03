package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSecurityHeaders(t *testing.T) {
	h, _ := newFeatureRouter(t, Dependencies{})
	rec := send(h, req{method: "GET", path: "/health"})
	for name, want := range map[string]string{
		"X-Content-Type-Options":       "nosniff",
		"X-Frame-Options":              "DENY",
		"Referrer-Policy":              "same-origin",
		"Content-Security-Policy":      apiCSP,
		"Cross-Origin-Resource-Policy": "same-origin",
	} {
		if got := rec.Header().Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if rec.Header().Get("Strict-Transport-Security") != "" {
		t.Error("HSTS sent for an HTTP deployment")
	}
	// Error responses carry them too.
	if rec := send(h, req{method: "GET", path: "/api/v1/nope"}); rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Error("headers missing on 404")
	}

	https, _ := newFeatureRouter(t, Dependencies{PublicURL: "https://deploy.example.com"})
	if got := send(https, req{method: "GET", path: "/health"}).Header().Get("Strict-Transport-Security"); got == "" {
		t.Error("HSTS missing for an HTTPS deployment")
	}
}

func TestCORSIsRestrictive(t *testing.T) {
	h, _ := newFeatureRouter(t, Dependencies{TrustedOrigins: []string{"https://admin.example.com"}})
	preflight := func(origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodOptions, "/api/v1/auth/login", nil)
		r.Header.Set("Origin", origin)
		r.Header.Set("Access-Control-Request-Method", "POST")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if rec := preflight("https://evil.example.net"); rec.Code != http.StatusForbidden || rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("untrusted preflight = %d %v", rec.Code, rec.Header())
	}
	rec := preflight("https://admin.example.com")
	if rec.Code != http.StatusNoContent || rec.Header().Get("Access-Control-Allow-Origin") != "https://admin.example.com" ||
		rec.Header().Get("Access-Control-Allow-Credentials") != "true" {
		t.Fatalf("trusted preflight = %d %v", rec.Code, rec.Header())
	}

	get := func(origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/health", nil)
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if rec := get("https://evil.example.net"); rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("untrusted origin allowed to read")
	}
	if rec := get("https://admin.example.com"); rec.Header().Get("Access-Control-Allow-Origin") != "https://admin.example.com" || rec.Header().Get("Vary") != "Origin" {
		t.Fatalf("trusted read %v", rec.Header())
	}
}
