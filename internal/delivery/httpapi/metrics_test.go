package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"deployops/internal/metrics"
)

func TestMetricsEndpoint(t *testing.T) {
	reg := metrics.NewRegistry()
	h, ck := newFeatureRouter(t, Dependencies{Metrics: reg, MetricsToken: "metrics-token-0123456789", EnvVars: &stubEnvVars{}})
	send(h, authed(req{method: "GET", path: "/api/v1/applications/" + appID.String() + "/environments/production/variables"}, ck))
	send(h, req{method: "GET", path: "/does/not/exist/" + appID.String()})

	if rec := send(h, req{method: "GET", path: "/metrics"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous scrape = %d", rec.Code)
	}
	r := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	r.Header.Set("Authorization", "Bearer metrics-token-0123456789")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	body := w.Body.String()
	for _, want := range []string{
		`deployops_http_requests_total{method="GET",route="/api/v1/applications/:id/environments/:environment/variables",status="200"} 1`,
		`deployops_http_requests_total{method="POST",route="/api/v1/auth/login",status="200"} 1`,
		`route="unmatched",status="404"`,
		`deployops_http_request_duration_seconds_count{method="GET",route="/api/v1/applications/:id/environments/:environment/variables"} 1`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in:\n%s", want, body)
		}
	}
	if strings.Contains(body, appID.String()) {
		t.Fatal("identifiers must not become labels")
	}
}
