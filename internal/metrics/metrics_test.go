package metrics

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestExposition(t *testing.T) {
	r := NewRegistry()
	c := r.Counter("deployops_http_requests_total", "HTTP requests.")
	c.Inc(Labels("method", "GET", "route", "/api/v1/applications", "status", "200"))
	c.Inc(Labels("method", "GET", "route", "/api/v1/applications", "status", "200"))
	c.Inc(Labels("route", `we"ird`))
	h := r.Histogram("deployops_task_duration_seconds", "Task durations.", []float64{0.1, 1})
	h.Observe(Labels("type", "deployment:run"), 0.05)
	h.Observe(Labels("type", "deployment:run"), 3)
	r.Gauge("deployops_tasks_pending", "Pending tasks.", func() map[string]float64 {
		return map[string]float64{Labels("queue", "default"): 4}
	})
	var b strings.Builder
	if err := r.Write(&b); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{
		"# TYPE deployops_http_requests_total counter",
		`deployops_http_requests_total{method="GET",route="/api/v1/applications",status="200"} 2`,
		`deployops_http_requests_total{route="we\"ird"} 1`,
		"# TYPE deployops_task_duration_seconds histogram",
		`deployops_task_duration_seconds_bucket{type="deployment:run",le="0.1"} 1`,
		`deployops_task_duration_seconds_bucket{type="deployment:run",le="1"} 1`,
		`deployops_task_duration_seconds_bucket{type="deployment:run",le="+Inf"} 2`,
		`deployops_task_duration_seconds_sum{type="deployment:run"} 3.05`,
		`deployops_task_duration_seconds_count{type="deployment:run"} 2`,
		`deployops_tasks_pending{queue="default"} 4`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if r.Counter("deployops_http_requests_total", "") != c {
		t.Fatal("counter not reused")
	}
}

func TestHandlerRequiresToken(t *testing.T) {
	r := NewRegistry()
	r.Counter("x_total", "x").Inc("")
	get := func(h http.Handler, auth string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	if w := get(Handler(r, ""), "Bearer anything"); w.Code != http.StatusNotFound {
		t.Fatalf("disabled = %d", w.Code)
	}
	h := Handler(r, "s3cret-metrics-token")
	if w := get(h, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("no token = %d", w.Code)
	}
	if w := get(h, "Bearer wrong"); w.Code != http.StatusUnauthorized {
		t.Fatalf("bad token = %d", w.Code)
	}
	if w := get(h, "Bearer s3cret-metrics-token"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "x_total 1") ||
		!strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain; version=0.0.4") {
		t.Fatalf("scrape = %d %s", w.Code, w.Body.String())
	}
}
