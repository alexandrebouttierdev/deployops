package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/application"
	"deployops/internal/domain/authz"
	"deployops/internal/usecase/apps"
)

// ApplicationService is the application use case as seen by HTTP.
type ApplicationService interface {
	Create(ctx context.Context, p authz.Principal, in apps.CreateInput) (application.Application, error)
	Get(ctx context.Context, p authz.Principal, id uuid.UUID) (application.Application, error)
	List(ctx context.Context, p authz.Principal, f application.Filter) (application.List, error)
	Update(ctx context.Context, p authz.Principal, id uuid.UUID, in apps.UpdateInput) (application.Application, error)
	Delete(ctx context.Context, p authz.Principal, id uuid.UUID) error
	PutEnvironment(ctx context.Context, p authz.Principal, id uuid.UUID, env string, in apps.EnvironmentInput) (application.Application, error)
	DeleteEnvironment(ctx context.Context, p authz.Principal, id uuid.UUID, env string) error
}

type applicationHandlers struct {
	svc    ApplicationService
	logger *slog.Logger
}

type applicationRepositoryResponse struct {
	GitConnectionID string `json:"git_connection_id"`
	ExternalID      string `json:"external_id"`
	FullName        string `json:"full_name"`
	DefaultBranch   string `json:"default_branch"`
	WebURL          string `json:"web_url"`
}

type environmentResponse struct {
	Environment    application.Environment `json:"environment"`
	Branch         string                  `json:"branch"`
	AutoDeploy     bool                    `json:"auto_deploy"`
	ComposeProject string                  `json:"compose_project"`
	UpdatedAt      time.Time               `json:"updated_at"`
}

type applicationResponse struct {
	ID              string                        `json:"id"`
	Slug            string                        `json:"slug"`
	Name            string                        `json:"name"`
	Description     string                        `json:"description"`
	Repository      applicationRepositoryResponse `json:"repository"`
	BuildContext    string                        `json:"build_context"`
	DockerfilePath  string                        `json:"dockerfile_path"`
	ContainerPort   int                           `json:"container_port"`
	HealthCheckPath string                        `json:"health_check_path"`
	Environments    []environmentResponse         `json:"environments"`
	CreatedAt       time.Time                     `json:"created_at"`
	UpdatedAt       time.Time                     `json:"updated_at"`
}

func toApplicationResponse(a application.Application) applicationResponse {
	envs := make([]environmentResponse, 0, len(a.Environments))
	for _, e := range a.Environments {
		envs = append(envs, environmentResponse{
			Environment: e.Environment, Branch: e.Branch, AutoDeploy: e.AutoDeploy,
			ComposeProject: application.ComposeProject(a.Slug, e.Environment), UpdatedAt: e.UpdatedAt.UTC(),
		})
	}
	return applicationResponse{
		ID: a.ID.String(), Slug: a.Slug, Name: a.Name, Description: a.Description,
		Repository: applicationRepositoryResponse{
			GitConnectionID: a.Repository.GitConnectionID.String(), ExternalID: a.Repository.ExternalID,
			FullName: a.Repository.FullName, DefaultBranch: a.Repository.DefaultBranch, WebURL: a.Repository.WebURL,
		},
		BuildContext: a.BuildContext, DockerfilePath: a.DockerfilePath, ContainerPort: a.ContainerPort,
		HealthCheckPath: a.HealthCheckPath, Environments: envs,
		CreatedAt: a.CreatedAt.UTC(), UpdatedAt: a.UpdatedAt.UTC(),
	}
}

type applicationListResponse struct {
	Items   []applicationResponse `json:"items"`
	Page    int                   `json:"page"`
	PerPage int                   `json:"per_page"`
	Total   int                   `json:"total"`
}

func (h *applicationHandlers) list(c *gin.Context) {
	f := application.Filter{Search: c.Query("search")}
	var details []apperror.Detail
	for _, q := range []struct {
		name string
		dst  *int
		max  int
	}{{"page", &f.Page, 100000}, {"per_page", &f.PerPage, application.MaxPerPage}} {
		raw, ok := c.GetQuery(q.name)
		if !ok {
			continue
		}
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > q.max {
			details = append(details, apperror.Detail{Field: q.name, Message: "Entier attendu entre 1 et " + strconv.Itoa(q.max) + "."})
			continue
		}
		*q.dst = n
	}
	if len(details) > 0 {
		writeError(c, h.logger, apperror.New(apperror.KindValidation, "Les paramètres de pagination sont invalides.", details...))
		return
	}
	f = f.Normalize()
	res, err := h.svc.List(c.Request.Context(), principal(c), f)
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	out := applicationListResponse{Items: make([]applicationResponse, 0, len(res.Items)), Page: f.Page, PerPage: f.PerPage, Total: res.Total}
	for _, a := range res.Items {
		out.Items = append(out.Items, toApplicationResponse(a))
	}
	c.JSON(http.StatusOK, out)
}

type environmentRequest struct {
	Environment string `json:"environment"`
	Branch      string `json:"branch"`
	AutoDeploy  bool   `json:"auto_deploy"`
}

type createApplicationRequest struct {
	Name                 string               `json:"name"`
	Slug                 string               `json:"slug"`
	Description          string               `json:"description"`
	GitConnectionID      string               `json:"git_connection_id"`
	RepositoryExternalID string               `json:"repository_external_id"`
	BuildContext         string               `json:"build_context"`
	DockerfilePath       string               `json:"dockerfile_path"`
	ContainerPort        int                  `json:"container_port"`
	HealthCheckPath      string               `json:"health_check_path"`
	Environments         []environmentRequest `json:"environments"`
}

func (h *applicationHandlers) create(c *gin.Context) {
	var req createApplicationRequest
	if !bindJSON(c, h.logger, &req) {
		return
	}
	connID, err := uuid.Parse(req.GitConnectionID)
	if err != nil {
		writeError(c, h.logger, apperror.New(apperror.KindValidation, "La requête est invalide.",
			apperror.Detail{Field: "git_connection_id", Message: "Choisissez une connexion Git."}))
		return
	}
	in := apps.CreateInput{
		Name: req.Name, Slug: req.Slug, Description: req.Description, GitConnectionID: connID,
		RepositoryExternalID: req.RepositoryExternalID, BuildContext: req.BuildContext,
		DockerfilePath: req.DockerfilePath, ContainerPort: req.ContainerPort, HealthCheckPath: req.HealthCheckPath,
	}
	for _, e := range req.Environments {
		in.Environments = append(in.Environments, apps.EnvironmentInput(e))
	}
	app, err := h.svc.Create(c.Request.Context(), principal(c), in)
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	c.Header("Location", "/api/v1/applications/"+app.ID.String())
	c.JSON(http.StatusCreated, toApplicationResponse(app))
}

func (h *applicationHandlers) get(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	h.respond(c)(h.svc.Get(c.Request.Context(), principal(c), id))
}

type updateApplicationRequest struct {
	Name            *string `json:"name"`
	Description     *string `json:"description"`
	BuildContext    *string `json:"build_context"`
	DockerfilePath  *string `json:"dockerfile_path"`
	ContainerPort   *int    `json:"container_port"`
	HealthCheckPath *string `json:"health_check_path"`
}

func (h *applicationHandlers) update(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	var req updateApplicationRequest
	if !bindJSON(c, h.logger, &req) {
		return
	}
	h.respond(c)(h.svc.Update(c.Request.Context(), principal(c), id, apps.UpdateInput(req)))
}

func (h *applicationHandlers) remove(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	if err := h.svc.Delete(c.Request.Context(), principal(c), id); err != nil {
		writeError(c, h.logger, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *applicationHandlers) putEnvironment(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	var req struct {
		Branch     string `json:"branch"`
		AutoDeploy bool   `json:"auto_deploy"`
	}
	if !bindJSON(c, h.logger, &req) {
		return
	}
	h.respond(c)(h.svc.PutEnvironment(c.Request.Context(), principal(c), id, c.Param("environment"),
		apps.EnvironmentInput{Branch: req.Branch, AutoDeploy: req.AutoDeploy}))
}

func (h *applicationHandlers) deleteEnvironment(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	if err := h.svc.DeleteEnvironment(c.Request.Context(), principal(c), id, c.Param("environment")); err != nil {
		writeError(c, h.logger, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *applicationHandlers) respond(c *gin.Context) func(application.Application, error) {
	return func(a application.Application, err error) {
		if err != nil {
			writeError(c, h.logger, err)
			return
		}
		c.JSON(http.StatusOK, toApplicationResponse(a))
	}
}
