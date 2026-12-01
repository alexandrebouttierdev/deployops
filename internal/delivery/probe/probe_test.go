package probe

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"deployops/internal/usecase/health"
)

type stubChecker struct {
	name string
	err  error
}

func (s stubChecker) Name() string                { return s.name }
func (s stubChecker) Check(context.Context) error { return s.err }

func newHandler(checkers ...health.Checker) *Handler {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return NewHandler(health.NewService(time.Second, checkers...), logger)
}

func get(t *testing.T, h http.Handler, path string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("%s: body is not JSON: %v (%q)", path, err, rec.Body.String())
	}
	return rec, body
}

func TestLivenessIgnoresDependencies(t *testing.T) {
	h := newHandler(stubChecker{name: "postgres", err: errors.New("down")}).Routes()

	rec, body := get(t, h, "/health")

	if rec.Code != http.StatusOK || body["status"] != "ok" {
		t.Fatalf("GET /health = %d %v", rec.Code, body)
	}
}

func TestReadinessReady(t *testing.T) {
	h := newHandler(stubChecker{name: "postgres"}).Routes()

	rec, body := get(t, h, "/ready")

	if rec.Code != http.StatusOK || body["status"] != "ready" {
		t.Fatalf("GET /ready = %d %v", rec.Code, body)
	}
}

func TestReadinessNotReadyHidesCause(t *testing.T) {
	secretCause := errors.New("dial tcp db.internal:5432: password authentication failed")
	h := newHandler(stubChecker{name: "postgres"}, stubChecker{name: "redis", err: secretCause}).Routes()

	rec, body := get(t, h, "/ready")

	if rec.Code != http.StatusServiceUnavailable || body["status"] != "not_ready" {
		t.Fatalf("GET /ready = %d %v", rec.Code, body)
	}
	if strings.Contains(rec.Body.String(), "db.internal") || strings.Contains(rec.Body.String(), "password") {
		t.Fatalf("response leaks the failure cause: %s", rec.Body.String())
	}
	checks := body["checks"].([]any)
	redis := checks[1].(map[string]any)
	if redis["name"] != "redis" || redis["status"] != "down" {
		t.Fatalf("redis check = %v", redis)
	}
}

func TestRoutesRejectOtherMethods(t *testing.T) {
	rec := httptest.NewRecorder()
	newHandler().Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/health", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /health = %d, want 405", rec.Code)
	}
}
