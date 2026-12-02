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
	"deployops/internal/domain/authz"
	"deployops/internal/domain/security"
	"deployops/internal/usecase/scans"
)

// SecurityService is the security report use case as seen by HTTP.
type SecurityService interface {
	GetPolicy(ctx context.Context, p authz.Principal, appID uuid.UUID) (scans.PolicyView, error)
	UpdatePolicy(ctx context.Context, p authz.Principal, appID uuid.UUID, pol security.Policy) (scans.PolicyView, error)
	Report(ctx context.Context, p authz.Principal, id uuid.UUID) (scans.Report, error)
	Findings(ctx context.Context, p authz.Principal, id uuid.UUID, f security.FindingFilter) ([]security.Finding, int, error)
	SBOM(ctx context.Context, p authz.Principal, id uuid.UUID) ([]byte, error)
}

type securityHandlers struct {
	svc    SecurityService
	logger *slog.Logger
}

// policyBody is the JSON shape of a policy (request and response).
type policyBody struct {
	Mode             security.Mode             `json:"mode"`
	Scanners         []security.Scanner        `json:"scanners"`
	RequiredScanners []security.Scanner        `json:"required_scanners"`
	MaxFindings      map[security.Severity]int `json:"max_findings"`
	BlockOnSecrets   bool                      `json:"block_on_secrets"`
}

func toPolicyBody(p security.Policy) policyBody {
	b := policyBody{Mode: p.Mode, Scanners: p.Scanners, RequiredScanners: p.RequiredScanners, MaxFindings: p.MaxFindings, BlockOnSecrets: p.BlockOnSecrets}
	if b.Scanners == nil {
		b.Scanners = []security.Scanner{}
	}
	if b.RequiredScanners == nil {
		b.RequiredScanners = []security.Scanner{}
	}
	if b.MaxFindings == nil {
		b.MaxFindings = map[security.Severity]int{}
	}
	return b
}

type policyResponse struct {
	Policy    policyBody `json:"policy"`
	IsDefault bool       `json:"is_default"`
	UpdatedAt *time.Time `json:"updated_at"`
}

func toPolicyResponse(v scans.PolicyView) policyResponse {
	return policyResponse{Policy: toPolicyBody(v.Policy), IsDefault: v.IsDefault, UpdatedAt: v.UpdatedAt}
}

func (h *securityHandlers) getPolicy(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	v, err := h.svc.GetPolicy(c.Request.Context(), principal(c), id)
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	c.JSON(http.StatusOK, toPolicyResponse(v))
}

func (h *securityHandlers) putPolicy(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	var req policyBody
	if !bindJSON(c, h.logger, &req) {
		return
	}
	v, err := h.svc.UpdatePolicy(c.Request.Context(), principal(c), id, security.Policy{
		Mode: req.Mode, Scanners: req.Scanners, RequiredScanners: req.RequiredScanners,
		MaxFindings: req.MaxFindings, BlockOnSecrets: req.BlockOnSecrets,
	})
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	c.JSON(http.StatusOK, toPolicyResponse(v))
}

type scanResponse struct {
	Scanner        security.Scanner    `json:"scanner"`
	Version        string              `json:"version"`
	Status         security.ScanStatus `json:"status"`
	StartedAt      time.Time           `json:"started_at"`
	FinishedAt     time.Time           `json:"finished_at"`
	Counts         map[string]int      `json:"counts"`
	FindingsStored int                 `json:"findings_stored"`
	Components     int                 `json:"components"`
	Error          string              `json:"error"`
}

type securityReportResponse struct {
	Gate struct {
		Status  security.GateStatus `json:"status"`
		Summary string              `json:"summary"`
		Policy  *policyBody         `json:"policy"`
	} `json:"gate"`
	HasSBOM bool           `json:"has_sbom"`
	Scans   []scanResponse `json:"scans"`
}

func (h *securityHandlers) report(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	r, err := h.svc.Report(c.Request.Context(), principal(c), id)
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	var out securityReportResponse
	out.Gate.Status, out.Gate.Summary = r.Gate.Status, r.Gate.Summary
	if r.Gate.Policy != nil {
		p := toPolicyBody(*r.Gate.Policy)
		out.Gate.Policy = &p
	}
	out.HasSBOM = r.Gate.SBOMPath != ""
	out.Scans = make([]scanResponse, 0, len(r.Scans))
	for _, s := range r.Scans {
		counts := map[string]int{}
		for _, sev := range security.Severities {
			counts[string(sev)] = s.Counts[sev]
		}
		out.Scans = append(out.Scans, scanResponse{
			Scanner: s.Scanner, Version: s.Version, Status: s.Status, StartedAt: s.StartedAt.UTC(), FinishedAt: s.FinishedAt.UTC(),
			Counts: counts, FindingsStored: s.FindingsStored, Components: s.Components, Error: s.Error,
		})
	}
	c.JSON(http.StatusOK, out)
}

type findingResponse struct {
	Scanner      security.Scanner  `json:"scanner"`
	Category     security.Category `json:"category"`
	Severity     security.Severity `json:"severity"`
	RuleID       string            `json:"rule_id"`
	Title        string            `json:"title"`
	Component    string            `json:"component"`
	Version      string            `json:"version"`
	FixedVersion string            `json:"fixed_version"`
	Location     string            `json:"location"`
	Reference    string            `json:"reference"`
}

func (h *securityHandlers) findings(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	f := security.FindingFilter{
		Severity: security.Severity(c.Query("severity")), Scanner: security.Scanner(c.Query("scanner")),
		Category: security.Category(c.Query("category")),
	}
	var details []apperror.Detail
	for name, dst := range map[string]*int{"limit": &f.Limit, "offset": &f.Offset} {
		if raw, set := c.GetQuery(name); set {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 0 {
				details = append(details, apperror.Detail{Field: name, Message: "Entier positif attendu."})
			}
			*dst = n
		}
	}
	if len(details) > 0 {
		writeError(c, h.logger, apperror.New(apperror.KindValidation, "Paramètres invalides.", details...))
		return
	}
	items, total, err := h.svc.Findings(c.Request.Context(), principal(c), id, f)
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	out := struct {
		Items []findingResponse `json:"items"`
		Total int               `json:"total"`
	}{Items: make([]findingResponse, 0, len(items)), Total: total}
	for _, i := range items {
		out.Items = append(out.Items, findingResponse{
			Scanner: i.Scanner, Category: i.Category, Severity: i.Severity, RuleID: i.RuleID, Title: i.Title,
			Component: i.Component, Version: i.Version, FixedVersion: i.FixedVersion, Location: i.Location, Reference: i.Reference,
		})
	}
	c.JSON(http.StatusOK, out)
}

func (h *securityHandlers) sbom(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	b, err := h.svc.SBOM(c.Request.Context(), principal(c), id)
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	c.Header("Content-Disposition", `attachment; filename="sbom-`+id.String()+`.cdx.json"`)
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, "application/vnd.cyclonedx+json", b)
}
