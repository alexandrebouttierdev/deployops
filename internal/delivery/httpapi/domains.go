package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/authz"
	"deployops/internal/domain/dnsprovider"
	"deployops/internal/domain/route"
	"deployops/internal/usecase/certificates"
	"deployops/internal/usecase/domains"
)

// DomainService is the domain use case as seen by HTTP.
type DomainService interface {
	List(ctx context.Context, p authz.Principal, appID uuid.UUID) ([]domains.View, error)
	Create(ctx context.Context, p authz.Principal, appID uuid.UUID, env string, in domains.Input) (domains.View, error)
	Update(ctx context.Context, p authz.Principal, id uuid.UUID, in domains.Input) (domains.View, error)
	SetPrimary(ctx context.Context, p authz.Principal, id uuid.UUID) (domains.View, error)
	Delete(ctx context.Context, p authz.Principal, id uuid.UUID) error
	CheckDNS(ctx context.Context, p authz.Principal, id uuid.UUID) (domains.View, error)
	RequestCertificate(ctx context.Context, p authz.Principal, id uuid.UUID) (domains.View, error)
}

// DNSProviderService is the DNS provider use case as seen by HTTP.
type DNSProviderService interface {
	List(ctx context.Context, p authz.Principal) ([]dnsprovider.Provider, error)
	Create(ctx context.Context, p authz.Principal, name, token string) (dnsprovider.Provider, error)
	Update(ctx context.Context, p authz.Principal, id uuid.UUID, name, token string) (dnsprovider.Provider, error)
	Verify(ctx context.Context, p authz.Principal, id uuid.UUID) (dnsprovider.Provider, error)
	Delete(ctx context.Context, p authz.Principal, id uuid.UUID) error
}

// ChallengeService answers ACME HTTP-01 challenges.
type ChallengeService interface {
	HTTPChallengeAnswer(ctx context.Context, token string) (string, error)
}

type domainHandlers struct {
	svc    DomainService
	logger *slog.Logger
}

type dnsStateResponse struct {
	Status    route.DNSStatus `json:"status"`
	Detail    string          `json:"detail"`
	CheckedAt *time.Time      `json:"checked_at"`
}

type certificateResponse struct {
	Status        route.CertStatus `json:"status"`
	NotBefore     *time.Time       `json:"not_before"`
	NotAfter      *time.Time       `json:"not_after"`
	Issuer        string           `json:"issuer"`
	LastError     string           `json:"last_error"`
	NextAttemptAt *time.Time       `json:"next_attempt_at"`
}

type domainResponse struct {
	ID                uuid.UUID            `json:"id"`
	ApplicationID     uuid.UUID            `json:"application_id"`
	Environment       string               `json:"environment"`
	Hostname          string               `json:"hostname"`
	TargetPort        int                  `json:"target_port"`
	TLS               route.TLSMode        `json:"tls"`
	RedirectHTTPS     bool                 `json:"redirect_https"`
	IsPrimary         bool                 `json:"is_primary"`
	RedirectToPrimary bool                 `json:"redirect_to_primary"`
	DNSProviderID     *uuid.UUID           `json:"dns_provider_id"`
	ManageDNS         bool                 `json:"manage_dns"`
	DNS               dnsStateResponse     `json:"dns"`
	Certificate       *certificateResponse `json:"certificate"`
	CreatedAt         time.Time            `json:"created_at"`
	UpdatedAt         time.Time            `json:"updated_at"`
}

func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	u := t.UTC()
	return &u
}

func toDomainResponse(v domains.View) domainResponse {
	d := v.Domain
	out := domainResponse{
		ID: d.ID, ApplicationID: d.ApplicationID, Environment: string(d.Environment), Hostname: d.Hostname,
		TargetPort: d.TargetPort, TLS: d.TLS, RedirectHTTPS: d.RedirectHTTPS, IsPrimary: d.IsPrimary,
		RedirectToPrimary: d.RedirectToPrimary, ManageDNS: d.ManageDNS,
		DNS:       dnsStateResponse{Status: d.DNSStatus, Detail: d.DNSDetail, CheckedAt: d.DNSCheckedAt},
		CreatedAt: d.CreatedAt.UTC(), UpdatedAt: d.UpdatedAt.UTC(),
	}
	if out.DNS.CheckedAt != nil {
		t := out.DNS.CheckedAt.UTC()
		out.DNS.CheckedAt = &t
	}
	if d.DNSProviderID != uuid.Nil {
		id := d.DNSProviderID
		out.DNSProviderID = &id
	}
	if c := v.Certificate; c != nil {
		out.Certificate = &certificateResponse{
			Status: c.Status, NotBefore: timePtr(c.NotBefore), NotAfter: timePtr(c.NotAfter), Issuer: c.Issuer,
			LastError: c.LastError, NextAttemptAt: timePtr(c.NextAttemptAt),
		}
	}
	return out
}

// domainRequest is the body of creations and updates. On update every
// field is sent (the hostname is ignored).
type domainRequest struct {
	Hostname          string  `json:"hostname"`
	TargetPort        *int    `json:"target_port"`
	TLS               string  `json:"tls"`
	RedirectHTTPS     *bool   `json:"redirect_https"`
	RedirectToPrimary bool    `json:"redirect_to_primary"`
	DNSProviderID     *string `json:"dns_provider_id"`
	ManageDNS         bool    `json:"manage_dns"`
}

func (r domainRequest) input() (domains.Input, error) {
	in := domains.Input{
		Hostname: r.Hostname, TargetPort: r.TargetPort, TLS: route.TLSMode(r.TLS), RedirectHTTPS: r.RedirectHTTPS,
		RedirectToPrimary: r.RedirectToPrimary, ManageDNS: r.ManageDNS,
	}
	if r.DNSProviderID != nil && *r.DNSProviderID != "" {
		id, err := uuid.Parse(*r.DNSProviderID)
		if err != nil {
			return in, apperror.New(apperror.KindValidation, "Domaine invalide.",
				apperror.Detail{Field: "dns_provider_id", Message: "Identifiant de fournisseur invalide."})
		}
		in.DNSProviderID = id
	}
	return in, nil
}

func (h *domainHandlers) list(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	views, err := h.svc.List(c.Request.Context(), principal(c), id)
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	out := listResponse[domainResponse]{Items: make([]domainResponse, 0, len(views))}
	for _, v := range views {
		out.Items = append(out.Items, toDomainResponse(v))
	}
	c.JSON(http.StatusOK, out)
}

func (h *domainHandlers) create(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	var req domainRequest
	if !bindJSON(c, h.logger, &req) {
		return
	}
	in, err := req.input()
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	v, err := h.svc.Create(c.Request.Context(), principal(c), id, c.Param("environment"), in)
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	c.JSON(http.StatusCreated, toDomainResponse(v))
}

func (h *domainHandlers) update(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	var req domainRequest
	if !bindJSON(c, h.logger, &req) {
		return
	}
	in, err := req.input()
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	v, err := h.svc.Update(c.Request.Context(), principal(c), id, in)
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	c.JSON(http.StatusOK, toDomainResponse(v))
}

// action runs a body-less operation returning the domain.
func (h *domainHandlers) action(op func(context.Context, authz.Principal, uuid.UUID) (domains.View, error)) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := pathID(c, h.logger)
		if !ok {
			return
		}
		v, err := op(c.Request.Context(), principal(c), id)
		if err != nil {
			writeError(c, h.logger, err)
			return
		}
		c.JSON(http.StatusOK, toDomainResponse(v))
	}
}

func (h *domainHandlers) remove(c *gin.Context) {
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

type dnsProviderHandlers struct {
	svc    DNSProviderService
	logger *slog.Logger
}

// dnsProviderResponse never carries the token.
type dnsProviderResponse struct {
	ID             uuid.UUID          `json:"id"`
	Kind           dnsprovider.Kind   `json:"kind"`
	Name           string             `json:"name"`
	Status         dnsprovider.Status `json:"status"`
	LastError      string             `json:"last_error"`
	LastVerifiedAt *time.Time         `json:"last_verified_at"`
	CreatedAt      time.Time          `json:"created_at"`
}

func toDNSProviderResponse(p dnsprovider.Provider) dnsProviderResponse {
	out := dnsProviderResponse{ID: p.ID, Kind: p.Kind, Name: p.Name, Status: p.Status, LastError: p.LastError, CreatedAt: p.CreatedAt.UTC()}
	if p.LastVerifiedAt != nil {
		t := p.LastVerifiedAt.UTC()
		out.LastVerifiedAt = &t
	}
	return out
}

func (h *dnsProviderHandlers) list(c *gin.Context) {
	ps, err := h.svc.List(c.Request.Context(), principal(c))
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	out := listResponse[dnsProviderResponse]{Items: make([]dnsProviderResponse, 0, len(ps))}
	for _, p := range ps {
		out.Items = append(out.Items, toDNSProviderResponse(p))
	}
	c.JSON(http.StatusOK, out)
}

type dnsProviderRequest struct {
	Name  string `json:"name"`
	Token string `json:"token"`
}

func (h *dnsProviderHandlers) create(c *gin.Context) {
	var req dnsProviderRequest
	if !bindJSON(c, h.logger, &req) {
		return
	}
	p, err := h.svc.Create(c.Request.Context(), principal(c), req.Name, req.Token)
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	c.JSON(http.StatusCreated, toDNSProviderResponse(p))
}

func (h *dnsProviderHandlers) update(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	var req dnsProviderRequest
	if !bindJSON(c, h.logger, &req) {
		return
	}
	p, err := h.svc.Update(c.Request.Context(), principal(c), id, req.Name, req.Token)
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	c.JSON(http.StatusOK, toDNSProviderResponse(p))
}

func (h *dnsProviderHandlers) verify(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	p, err := h.svc.Verify(c.Request.Context(), principal(c), id)
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	c.JSON(http.StatusOK, toDNSProviderResponse(p))
}

func (h *dnsProviderHandlers) remove(c *gin.Context) {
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

// acmeChallenge serves HTTP-01 answers (ADR-011). It is public: Traefik
// routes /.well-known/acme-challenge/ of every host here.
func acmeChallenge(svc ChallengeService, logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		ka, err := svc.HTTPChallengeAnswer(c.Request.Context(), c.Param("token"))
		switch {
		case errors.Is(err, certificates.ErrUnknownChallenge):
			c.String(http.StatusNotFound, "not found")
			return
		case err != nil:
			logger.ErrorContext(c.Request.Context(), "acme challenge", "error", err)
			c.String(http.StatusServiceUnavailable, "unavailable")
			return
		}
		c.Header("Cache-Control", "no-store")
		c.Data(http.StatusOK, "text/plain; charset=utf-8", []byte(ka))
	}
}
