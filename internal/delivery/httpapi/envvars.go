package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"deployops/internal/domain/authz"
	"deployops/internal/domain/envvar"
	"deployops/internal/usecase/envvars"
)

// EnvVarService is the environment variable use case as seen by HTTP.
type EnvVarService interface {
	List(ctx context.Context, p authz.Principal, appID uuid.UUID, env string) ([]envvar.Variable, error)
	Set(ctx context.Context, p authz.Principal, appID uuid.UUID, env, key string, in envvars.SetInput) (envvar.Variable, error)
	Delete(ctx context.Context, p authz.Principal, appID uuid.UUID, env, key string) error
}

type envVarHandlers struct {
	svc    EnvVarService
	logger *slog.Logger
}

// envVarResponse never carries a secret value: value is null for secrets.
type envVarResponse struct {
	Key       string    `json:"key"`
	Value     *string   `json:"value"`
	IsSecret  bool      `json:"is_secret"`
	UpdatedAt time.Time `json:"updated_at"`
}

func toEnvVarResponse(v envvar.Variable) envVarResponse {
	out := envVarResponse{Key: v.Key, IsSecret: v.IsSecret, UpdatedAt: v.UpdatedAt.UTC()}
	if !v.IsSecret {
		value := v.Value
		out.Value = &value
	}
	return out
}

func (h *envVarHandlers) list(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	vars, err := h.svc.List(c.Request.Context(), principal(c), id, c.Param("environment"))
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	out := listResponse[envVarResponse]{Items: make([]envVarResponse, 0, len(vars))}
	for _, v := range vars {
		out.Items = append(out.Items, toEnvVarResponse(v))
	}
	c.JSON(http.StatusOK, out)
}

func (h *envVarHandlers) put(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	var req struct {
		Value    string `json:"value"`
		IsSecret bool   `json:"is_secret"`
	}
	if !bindJSON(c, h.logger, &req) {
		return
	}
	v, err := h.svc.Set(c.Request.Context(), principal(c), id, c.Param("environment"), c.Param("key"),
		envvars.SetInput{Value: req.Value, IsSecret: req.IsSecret})
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	c.JSON(http.StatusOK, toEnvVarResponse(v))
}

func (h *envVarHandlers) remove(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	if err := h.svc.Delete(c.Request.Context(), principal(c), id, c.Param("environment"), c.Param("key")); err != nil {
		writeError(c, h.logger, err)
		return
	}
	c.Status(http.StatusNoContent)
}
