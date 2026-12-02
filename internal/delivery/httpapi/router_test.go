package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"deployops/internal/delivery/probe"
	"deployops/internal/domain/apperror"
	"deployops/internal/logging"
	"deployops/internal/usecase/health"
)

func newTestRouter(t *testing.T, logs io.Writer) http.Handler {
	t.Helper()
	logger := logging.New(logs, slog.LevelDebug, logging.FormatJSON)
	h, err := NewRouter(Dependencies{
		Logger: logger,
		Probe:  probe.NewHandler(health.NewService(time.Second), logger),
		Auth:   newStubAuth(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func do(h http.Handler, method, path string, header http.Header) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	for k, values := range header {
		for _, v := range values {
			req.Header.Add(k, v)
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decodeError(t *testing.T, rec *httptest.ResponseRecorder) errorPayload {
	t.Helper()
	var body errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not a normalized error: %v (%q)", err, rec.Body.String())
	}
	if body.Error.Details == nil {
		t.Fatalf("details must be an empty array, not null: %q", rec.Body.String())
	}
	return body.Error
}

func TestHealthAndReady(t *testing.T) {
	h := newTestRouter(t, io.Discard)
	for _, path := range []string{"/health", "/ready"} {
		if rec := do(h, http.MethodGet, path, nil); rec.Code != http.StatusOK {
			t.Errorf("GET %s = %d %s", path, rec.Code, rec.Body.String())
		}
	}
}

func TestRequestIDGeneratedAndLogged(t *testing.T) {
	var logs bytes.Buffer
	rec := do(newTestRouter(t, &logs), http.MethodGet, "/health", nil)

	id := rec.Header().Get(RequestIDHeader)
	if id == "" {
		t.Fatal("response must carry a generated request ID")
	}
	if !strings.Contains(logs.String(), `"request_id":"`+id+`"`) {
		t.Fatalf("access log must contain the request ID %q: %s", id, logs.String())
	}
}

func TestRequestIDPropagation(t *testing.T) {
	h := newTestRouter(t, io.Discard)

	valid := do(h, http.MethodGet, "/health", http.Header{RequestIDHeader: {"abc-123"}})
	if got := valid.Header().Get(RequestIDHeader); got != "abc-123" {
		t.Errorf("valid incoming ID must be reused, got %q", got)
	}

	invalid := do(h, http.MethodGet, "/health", http.Header{RequestIDHeader: {"bad id\nwith newline"}})
	if got := invalid.Header().Get(RequestIDHeader); got == "" || strings.ContainsAny(got, " \n") {
		t.Errorf("invalid incoming ID must be replaced, got %q", got)
	}
}

func TestNotFoundAndMethodNotAllowed(t *testing.T) {
	h := newTestRouter(t, io.Discard)

	rec := do(h, http.MethodGet, "/api/v1/unknown", nil)
	if rec.Code != http.StatusNotFound || decodeError(t, rec).Code != CodeNotFound {
		t.Errorf("unknown route = %d %s", rec.Code, rec.Body.String())
	}

	rec = do(h, http.MethodPost, "/health", nil)
	if rec.Code != http.StatusMethodNotAllowed || decodeError(t, rec).Code != CodeMethodNotAllowed {
		t.Errorf("POST /health = %d %s", rec.Code, rec.Body.String())
	}
}

func TestWriteErrorMapping(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
		wantMsg    string
	}{
		{"validation", apperror.New(apperror.KindValidation, "La requête est invalide.",
			apperror.Detail{Field: "name", Message: "obligatoire"}), 400, CodeValidation, "La requête est invalide."},
		{"not found", apperror.New(apperror.KindNotFound, "Introuvable."), 404, CodeNotFound, "Introuvable."},
		{"conflict", apperror.New(apperror.KindConflict, "Existe déjà."), 409, CodeConflict, "Existe déjà."},
		{"unauthorized", apperror.New(apperror.KindUnauthorized, "Non authentifié."), 401, CodeUnauthorized, "Non authentifié."},
		{"forbidden", apperror.New(apperror.KindForbidden, "Interdit."), 403, CodeForbidden, "Interdit."},
		{"unavailable", apperror.Wrap(apperror.KindUnavailable, "Indisponible.", errors.New("redis down")), 503, CodeUnavailable, "Indisponible."},
		{"plain error", errors.New("pgx: secret dsn leaked"), 500, CodeInternal, internalErrorMessage},
		{"unknown kind", apperror.New("weird", "Bizarre."), 500, CodeInternal, internalErrorMessage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			logger := logging.New(&logs, slog.LevelDebug, logging.FormatJSON)
			gin.SetMode(gin.ReleaseMode)
			r := gin.New()
			r.GET("/x", func(c *gin.Context) { writeError(c, logger, tt.err) })

			rec := do(r, http.MethodGet, "/x", nil)
			got := decodeError(t, rec)

			if rec.Code != tt.wantStatus || got.Code != tt.wantCode || got.Message != tt.wantMsg {
				t.Fatalf("got %d %s %q, want %d %s %q", rec.Code, got.Code, got.Message, tt.wantStatus, tt.wantCode, tt.wantMsg)
			}
			if strings.Contains(rec.Body.String(), "secret") || strings.Contains(rec.Body.String(), "redis down") {
				t.Fatalf("response leaks the internal cause: %s", rec.Body.String())
			}
			if tt.wantStatus == 500 && !strings.Contains(logs.String(), "level\":\"ERROR") {
				t.Fatalf("internal errors must be logged at error level: %s", logs.String())
			}
		})
	}
}

func TestValidationDetailsAreExposed(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.GET("/x", func(c *gin.Context) {
		writeError(c, slog.New(slog.NewTextHandler(io.Discard, nil)),
			apperror.New(apperror.KindValidation, "invalide", apperror.Detail{Field: "email", Message: "format invalide"}))
	})

	got := decodeError(t, do(r, http.MethodGet, "/x", nil))
	if len(got.Details) != 1 || got.Details[0].Field != "email" {
		t.Fatalf("details = %+v", got.Details)
	}
}

func TestPanicRecovery(t *testing.T) {
	var logs bytes.Buffer
	logger := logging.New(&logs, slog.LevelDebug, logging.FormatJSON)
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.Use(requestID(), accessLog(logger), recovery(logger))
	r.GET("/boom", func(*gin.Context) { panic("secret panic value") })

	rec := do(r, http.MethodGet, "/boom", nil)

	if rec.Code != http.StatusInternalServerError || decodeError(t, rec).Code != CodeInternal {
		t.Fatalf("panic = %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "secret panic value") {
		t.Fatal("panic value must not reach the client")
	}
	if !strings.Contains(logs.String(), "panic recovered") {
		t.Fatalf("panic must be logged: %s", logs.String())
	}
}
