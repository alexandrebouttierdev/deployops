package httpapi

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/authz"
	"deployops/internal/usecase/webhooks"
)

// WebhookService is the webhook use case as seen by HTTP.
type WebhookService interface {
	Receive(ctx context.Context, in webhooks.ReceiveInput) (webhooks.Result, error)
	RotateSecret(ctx context.Context, p authz.Principal, appID uuid.UUID) (webhooks.Secret, error)
	GetInfo(ctx context.Context, p authz.Principal, appID uuid.UUID) (webhooks.Info, error)
}

// Limiter is a keyed rate limiter.
type Limiter interface {
	Allow(key string) (bool, time.Duration)
}

// maxWebhookBody bounds webhook payloads (large pushes carry many commits).
const maxWebhookBody = 5 << 20

type webhookHandlers struct {
	svc       WebhookService
	limiter   Limiter
	publicURL string
	logger    *slog.Logger
}

func webhookPath(provider string, appID uuid.UUID) string {
	return "/api/v1/webhooks/" + provider + "/" + appID.String()
}

// receive is called by GitHub or GitLab: no session, no CSRF check, the
// delivery is authenticated by its signature.
func (h *webhookHandlers) receive(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.limiter != nil {
		if ok, retry := h.limiter.Allow(c.ClientIP()); !ok {
			writeError(c, h.logger, apperror.RateLimited("Trop de livraisons de webhook.", retry))
			return
		}
	}
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	if mt, _, err := mime.ParseMediaType(c.GetHeader("Content-Type")); err != nil || mt != "application/json" {
		abortWithError(c, http.StatusUnsupportedMediaType, CodeUnsupportedMedia,
			"Configurez le webhook avec le type de contenu application/json.", nil)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxWebhookBody))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			abortWithError(c, http.StatusRequestEntityTooLarge, CodePayloadTooLarge, "Livraison trop volumineuse.", nil)
			return
		}
		writeError(c, h.logger, apperror.Wrap(apperror.KindValidation, "Lecture de la livraison impossible.", err))
		return
	}
	res, err := h.svc.Receive(c.Request.Context(), webhooks.ReceiveInput{
		Provider: c.Param("provider"), ApplicationID: id, Headers: c.Request.Header, Body: body,
	})
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"outcome": res.Outcome, "reason": res.Reason, "delivery_id": res.DeliveryID.String()})
}

type webhookDeliveryResponse struct {
	ID           string     `json:"id"`
	DeliveryID   string     `json:"delivery_id"`
	Event        string     `json:"event"`
	Branch       string     `json:"branch"`
	CommitSHA    string     `json:"commit_sha"`
	Status       string     `json:"status"`
	Reason       string     `json:"reason"`
	Environments []string   `json:"environments"`
	ReceivedAt   time.Time  `json:"received_at"`
	ProcessedAt  *time.Time `json:"processed_at"`
}

type webhookInfoResponse struct {
	Provider        string                    `json:"provider"`
	Configured      bool                      `json:"configured"`
	SecretUpdatedAt *time.Time                `json:"secret_updated_at"`
	Path            string                    `json:"path"`
	URL             *string                   `json:"url"`
	Deliveries      []webhookDeliveryResponse `json:"deliveries"`
}

func (h *webhookHandlers) url(path string) *string {
	if h.publicURL == "" {
		return nil
	}
	u := h.publicURL + path
	return &u
}

func (h *webhookHandlers) info(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	info, err := h.svc.GetInfo(c.Request.Context(), principal(c), id)
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	path := webhookPath(string(info.Provider), id)
	out := webhookInfoResponse{
		Provider: string(info.Provider), Configured: info.Configured, SecretUpdatedAt: info.SecretUpdatedAt,
		Path: path, URL: h.url(path), Deliveries: make([]webhookDeliveryResponse, 0, len(info.Deliveries)),
	}
	for _, d := range info.Deliveries {
		envs := d.Environments
		if envs == nil {
			envs = []string{}
		}
		out.Deliveries = append(out.Deliveries, webhookDeliveryResponse{
			ID: d.ID.String(), DeliveryID: d.DeliveryID, Event: d.Event, Branch: d.Ref, CommitSHA: d.CommitSHA,
			Status: string(d.Status), Reason: d.Reason, Environments: envs, ReceivedAt: d.ReceivedAt.UTC(), ProcessedAt: d.ProcessedAt,
		})
	}
	c.JSON(http.StatusOK, out)
}

// rotateSecret returns the new secret once; it is never readable again.
func (h *webhookHandlers) rotateSecret(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	s, err := h.svc.RotateSecret(c.Request.Context(), principal(c), id)
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	path := webhookPath(string(s.Provider), id)
	c.JSON(http.StatusOK, gin.H{"secret": s.Value, "provider": s.Provider, "path": path, "url": h.url(path)})
}
