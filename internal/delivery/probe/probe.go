// Package probe serves the liveness and readiness endpoints over net/http.
// It is shared by the API (mounted on Gin) and the Worker (standalone server)
// so that both processes expose the same contract.
package probe

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"deployops/internal/usecase/health"
)

// Handler exposes /health and /ready.
type Handler struct {
	health *health.Service
	logger *slog.Logger
}

func NewHandler(svc *health.Service, logger *slog.Logger) *Handler {
	return &Handler{health: svc, logger: logger}
}

type livenessResponse struct {
	Status string `json:"status"`
}

type readinessResponse struct {
	Status string        `json:"status"`
	Checks []checkResult `json:"checks"`
}

type checkResult struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}

// Liveness reports that the process is running. It never checks dependencies,
// so an orchestrator does not restart a healthy process during an outage.
func (h *Handler) Liveness(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, livenessResponse{Status: "ok"})
}

// Readiness reports whether every dependency is reachable. Failure causes are
// logged but never returned, as they may reveal internal details.
func (h *Handler) Readiness(w http.ResponseWriter, r *http.Request) {
	report := h.health.Readiness(r.Context())

	resp := readinessResponse{Status: "ready", Checks: make([]checkResult, 0, len(report.Checks))}
	for _, c := range report.Checks {
		resp.Checks = append(resp.Checks, checkResult{Name: c.Name, Status: string(c.Status)})
		if c.Err != nil {
			h.logger.WarnContext(r.Context(), "readiness check failed", "check", c.Name, "error", c.Err)
		}
	}

	status := http.StatusOK
	if !report.Ready {
		resp.Status = "not_ready"
		status = http.StatusServiceUnavailable
	}
	writeJSON(w, status, resp)
}

// Routes returns a standalone handler serving GET /health and GET /ready,
// and GET /metrics when metrics is not nil.
func (h *Handler) Routes(metrics ...http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", h.Liveness)
	mux.HandleFunc("GET /ready", h.Readiness)
	for _, m := range metrics {
		mux.Handle("GET /metrics", m)
	}
	return mux
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
