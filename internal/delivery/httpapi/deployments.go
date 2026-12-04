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
	"deployops/internal/domain/deployment"
	"deployops/internal/usecase/pipeline"
)

// DeploymentService is the deployment use case as seen by HTTP.
type DeploymentService interface {
	Deploy(ctx context.Context, p authz.Principal, appID uuid.UUID, env string) (deployment.Deployment, error)
	Redeploy(ctx context.Context, p authz.Principal, sourceID uuid.UUID) (deployment.Deployment, error)
	Cancel(ctx context.Context, p authz.Principal, id uuid.UUID) (deployment.Deployment, error)
	Get(ctx context.Context, p authz.Principal, id uuid.UUID) (deployment.Deployment, error)
	List(ctx context.Context, p authz.Principal, f deployment.Filter) (deployment.List, error)
	Recent(ctx context.Context, p authz.Principal, f deployment.Filter) (deployment.RecentList, error)
	Logs(ctx context.Context, p authz.Principal, id uuid.UUID, after int64, limit int) ([]deployment.LogLine, error)
}

type deploymentHandlers struct {
	svc    DeploymentService
	logger *slog.Logger
}

type stepResponse struct {
	Name         deployment.StepName   `json:"name"`
	Status       deployment.StepStatus `json:"status"`
	StartedAt    *time.Time            `json:"started_at"`
	EndedAt      *time.Time            `json:"ended_at"`
	ErrorSummary string                `json:"error_summary"`
}

type deploymentResponse struct {
	ID                 string                  `json:"id"`
	ApplicationID      string                  `json:"application_id"`
	Environment        application.Environment `json:"environment"`
	Status             deployment.Status       `json:"status"`
	Trigger            deployment.Trigger      `json:"trigger"`
	TriggeredBy        *string                 `json:"triggered_by"`
	SourceDeploymentID *string                 `json:"source_deployment_id"`
	Branch             string                  `json:"branch"`
	CommitSHA          string                  `json:"commit_sha"`
	CommitMessage      string                  `json:"commit_message"`
	ImageRef           string                  `json:"image_ref"`
	ImageDigest        string                  `json:"image_digest"`
	ErrorSummary       string                  `json:"error_summary"`
	Steps              []stepResponse          `json:"steps"`
	QueuedAt           time.Time               `json:"queued_at"`
	StartedAt          *time.Time              `json:"started_at"`
	FinishedAt         *time.Time              `json:"finished_at"`
	CancelRequested    bool                    `json:"cancel_requested"`
	SecurityGate       *gateStatusResponse     `json:"security_gate"`
	HasSBOM            bool                    `json:"has_sbom"`
}

// gateStatusResponse is the Security Gate outcome, null until evaluated.
type gateStatusResponse struct {
	Status  string `json:"status"`
	Summary string `json:"summary"`
}

type deploymentDetailResponse struct {
	deploymentResponse
	Config      deployment.Config `json:"config"`
	ComposeFile string            `json:"compose_file"`
}

func optionalID(id uuid.UUID) *string {
	if id == uuid.Nil {
		return nil
	}
	s := id.String()
	return &s
}

func toDeploymentResponse(d deployment.Deployment) deploymentResponse {
	steps := make([]stepResponse, 0, len(d.Steps))
	for _, s := range d.Steps {
		steps = append(steps, stepResponse{Name: s.Name, Status: s.Status, StartedAt: s.StartedAt, EndedAt: s.EndedAt, ErrorSummary: s.ErrorSummary})
	}
	var gate *gateStatusResponse
	if d.GateStatus != "" {
		gate = &gateStatusResponse{Status: d.GateStatus, Summary: d.GateSummary}
	}
	return deploymentResponse{
		SecurityGate: gate, HasSBOM: d.HasSBOM,
		ID: d.ID.String(), ApplicationID: d.ApplicationID.String(), Environment: d.Environment, Status: d.Status,
		Trigger: d.Trigger, TriggeredBy: optionalID(d.TriggeredBy), SourceDeploymentID: optionalID(d.SourceDeploymentID),
		Branch: d.Branch, CommitSHA: d.CommitSHA, CommitMessage: d.CommitMessage, ImageRef: d.ImageRef,
		ImageDigest: d.ImageDigest, ErrorSummary: d.ErrorSummary, Steps: steps, QueuedAt: d.QueuedAt.UTC(),
		StartedAt: d.StartedAt, FinishedAt: d.FinishedAt, CancelRequested: d.CancelRequestedAt != nil,
	}
}

func toDeploymentDetail(d deployment.Deployment) deploymentDetailResponse {
	return deploymentDetailResponse{deploymentResponse: toDeploymentResponse(d), Config: d.Config, ComposeFile: d.ComposeFile}
}

func (h *deploymentHandlers) list(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	page, ok := pageParams(c, h.logger)
	if !ok {
		return
	}
	f := deployment.Filter{ApplicationID: id, Environment: application.Environment(c.Query("environment")), Page: page.Page, PerPage: page.PerPage}
	if _, set := c.GetQuery("per_page"); !set {
		f.PerPage = deployment.DefaultPerPage
	}
	res, err := h.svc.List(c.Request.Context(), principal(c), f)
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	items := make([]deploymentResponse, 0, len(res.Items))
	for _, d := range res.Items {
		items = append(items, toDeploymentResponse(d))
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "page": f.Page, "per_page": f.PerPage, "total": res.Total})
}

// recentResponse is a deployment of the instance history, with its
// application.
type recentResponse struct {
	deploymentResponse
	ApplicationName string `json:"application_name"`
	ApplicationSlug string `json:"application_slug"`
}

// recent lists the deployments of every application, most recent first.
func (h *deploymentHandlers) recent(c *gin.Context) {
	page, ok := pageParams(c, h.logger)
	if !ok {
		return
	}
	f := deployment.Filter{Environment: application.Environment(c.Query("environment")), Page: page.Page, PerPage: page.PerPage}.Normalize()
	res, err := h.svc.Recent(c.Request.Context(), principal(c), f)
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	items := make([]recentResponse, 0, len(res.Items))
	for _, d := range res.Items {
		items = append(items, recentResponse{deploymentResponse: toDeploymentResponse(d.Deployment), ApplicationName: d.ApplicationName, ApplicationSlug: d.ApplicationSlug})
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "page": f.Page, "per_page": f.PerPage, "total": res.Total})
}

func (h *deploymentHandlers) deploy(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	d, err := h.svc.Deploy(c.Request.Context(), principal(c), id, c.Param("environment"))
	h.accepted(c, d, err)
}

func (h *deploymentHandlers) redeploy(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	d, err := h.svc.Redeploy(c.Request.Context(), principal(c), id)
	h.accepted(c, d, err)
}

// accepted answers 202: the deployment runs asynchronously in the Worker.
func (h *deploymentHandlers) accepted(c *gin.Context, d deployment.Deployment, err error) {
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	c.Header("Location", "/api/v1/deployments/"+d.ID.String())
	c.JSON(http.StatusAccepted, toDeploymentDetail(d))
}

func (h *deploymentHandlers) get(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	d, err := h.svc.Get(c.Request.Context(), principal(c), id)
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	c.JSON(http.StatusOK, toDeploymentDetail(d))
}

func (h *deploymentHandlers) cancel(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	d, err := h.svc.Cancel(c.Request.Context(), principal(c), id)
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	c.JSON(http.StatusOK, toDeploymentDetail(d))
}

type logLineResponse struct {
	Seq       int64               `json:"seq"`
	Step      deployment.StepName `json:"step"`
	Stream    string              `json:"stream"`
	Line      string              `json:"line"`
	CreatedAt time.Time           `json:"created_at"`
}

// logs returns lines after ?after= (polling for live logs).
func (h *deploymentHandlers) logs(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	after, limit := int64(0), pipeline.MaxLogPage
	var details []apperror.Detail
	if raw, set := c.GetQuery("after"); set {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 0 {
			details = append(details, apperror.Detail{Field: "after", Message: "Entier positif attendu."})
		}
		after = n
	}
	if raw, set := c.GetQuery("limit"); set {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > pipeline.MaxLogPage {
			details = append(details, apperror.Detail{Field: "limit", Message: "Entier entre 1 et 2000 attendu."})
		}
		limit = n
	}
	if len(details) > 0 {
		writeError(c, h.logger, apperror.New(apperror.KindValidation, "Paramètres invalides.", details...))
		return
	}
	lines, err := h.svc.Logs(c.Request.Context(), principal(c), id, after, limit)
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	items := make([]logLineResponse, 0, len(lines))
	for _, l := range lines {
		items = append(items, logLineResponse{Seq: l.Seq, Step: l.Step, Stream: l.Stream, Line: l.Line, CreatedAt: l.CreatedAt.UTC()})
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}
