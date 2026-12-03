package httpapi

import (
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"deployops/internal/delivery/probe"
	"deployops/internal/logging"
	"deployops/internal/usecase/health"
)

func TestWebAppServesTheInterface(t *testing.T) {
	logger := logging.New(io.Discard, slog.LevelDebug, logging.FormatJSON)
	h, err := NewRouter(Dependencies{
		Logger: logger, Probe: probe.NewHandler(health.NewService(time.Second), logger), Auth: newStubAuth(),
		Web: fstest.MapFS{
			"index.html":         {Data: []byte("<!doctype html><div id=root></div>")},
			"assets/app-1a2b.js": {Data: []byte("console.log(1)")},
			"favicon.svg":        {Data: []byte("<svg/>")},
			"assets/dir/x.js":    {Data: []byte("x")},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		method, path string
		status       int
		body, cache  string
	}{
		{http.MethodGet, "/", 200, "<!doctype html>", "no-cache"},
		{http.MethodGet, "/index.html", 200, "<!doctype html>", "no-cache"},
		{http.MethodGet, "/applications/123/deployments", 200, "<!doctype html>", "no-cache"},
		{http.MethodGet, "/assets/app-1a2b.js", 200, "console.log", "public, max-age=31536000, immutable"},
		{http.MethodHead, "/favicon.svg", 200, "", "no-cache"},
		{http.MethodGet, "/assets/missing.js", 404, `"NOT_FOUND"`, ""},
		{http.MethodGet, "/assets/dir", 404, `"NOT_FOUND"`, ""},
		{http.MethodGet, "/../../etc/passwd", 200, "<!doctype html>", "no-cache"},
		{http.MethodGet, "/api/v1/unknown", 404, `"NOT_FOUND"`, ""},
		{http.MethodPost, "/settings", 404, `"NOT_FOUND"`, ""},
	}
	for _, tc := range cases {
		rec := do(h, tc.method, tc.path, nil)
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.body) || rec.Header().Get("Cache-Control") != tc.cache {
			t.Errorf("%s %s: %d %q cache %q", tc.method, tc.path, rec.Code, rec.Body.String(), rec.Header().Get("Cache-Control"))
		}
	}
	rec := do(h, http.MethodGet, "/settings", nil)
	if csp := rec.Header().Get("Content-Security-Policy"); csp != appCSP || rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatalf("headers %v", rec.Header())
	}
}
