package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"deployops/internal/domain/authz"
	"deployops/internal/domain/notification"
	"deployops/internal/usecase/notifications"
)

// NotificationService manages notification channels (ADR-013).
type NotificationService interface {
	List(ctx context.Context, p authz.Principal) ([]notification.Channel, error)
	Create(ctx context.Context, p authz.Principal, in notifications.Input) (notification.Channel, error)
	Update(ctx context.Context, p authz.Principal, id uuid.UUID, in notifications.Input) (notification.Channel, error)
	Delete(ctx context.Context, p authz.Principal, id uuid.UUID) error
	Test(ctx context.Context, p authz.Principal, id uuid.UUID) (notification.Channel, error)
	Deliveries(ctx context.Context, p authz.Principal, id uuid.UUID, limit int) ([]notification.Delivery, error)
	EmailEnabled() bool
}

type notificationHandlers struct {
	svc    NotificationService
	logger *slog.Logger
}

type channelSettingsJSON struct {
	URL        string   `json:"url,omitempty"`
	ChatID     string   `json:"chat_id,omitempty"`
	Recipients []string `json:"recipients,omitempty"`
}

// channelResponse never carries the secret: only whether one is stored.
type channelResponse struct {
	ID         uuid.UUID                `json:"id"`
	Kind       notification.Kind        `json:"kind"`
	Name       string                   `json:"name"`
	Settings   channelSettingsJSON      `json:"settings"`
	Events     []notification.EventType `json:"events"`
	Enabled    bool                     `json:"enabled"`
	HasSecret  bool                     `json:"has_secret"`
	LastStatus notification.Status      `json:"last_status"`
	LastError  string                   `json:"last_error"`
	LastSentAt *time.Time               `json:"last_sent_at"`
	CreatedAt  time.Time                `json:"created_at"`
	UpdatedAt  time.Time                `json:"updated_at"`
}

func toChannelResponse(c notification.Channel) channelResponse {
	out := channelResponse{
		ID: c.ID, Kind: c.Kind, Name: c.Name, Settings: channelSettingsJSON(c.Settings), Events: c.Events, Enabled: c.Enabled,
		HasSecret: c.HasSecret, LastStatus: c.LastStatus, LastError: c.LastError,
		CreatedAt: c.CreatedAt.UTC(), UpdatedAt: c.UpdatedAt.UTC(),
	}
	if out.Events == nil {
		out.Events = []notification.EventType{}
	}
	if c.LastSentAt != nil {
		t := c.LastSentAt.UTC()
		out.LastSentAt = &t
	}
	return out
}

type channelRequest struct {
	Kind     notification.Kind        `json:"kind"`
	Name     string                   `json:"name"`
	Settings channelSettingsJSON      `json:"settings"`
	Events   []notification.EventType `json:"events"`
	Enabled  *bool                    `json:"enabled"`
	// Secret is write-only; empty keeps the stored one on update.
	Secret string `json:"secret"`
}

func (r channelRequest) input() notifications.Input {
	return notifications.Input{
		Kind: r.Kind, Name: r.Name, Settings: notification.Settings(r.Settings), Events: r.Events, Enabled: r.Enabled, Secret: r.Secret,
	}
}

func (h *notificationHandlers) list(c *gin.Context) {
	cs, err := h.svc.List(c.Request.Context(), principal(c))
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	items := make([]channelResponse, 0, len(cs))
	for _, ch := range cs {
		items = append(items, toChannelResponse(ch))
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "email_enabled": h.svc.EmailEnabled(), "events": notification.EventTypes})
}

func (h *notificationHandlers) create(c *gin.Context) {
	var req channelRequest
	if !bindJSON(c, h.logger, &req) {
		return
	}
	ch, err := h.svc.Create(c.Request.Context(), principal(c), req.input())
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	c.JSON(http.StatusCreated, toChannelResponse(ch))
}

func (h *notificationHandlers) update(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	var req channelRequest
	if !bindJSON(c, h.logger, &req) {
		return
	}
	ch, err := h.svc.Update(c.Request.Context(), principal(c), id, req.input())
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	c.JSON(http.StatusOK, toChannelResponse(ch))
}

func (h *notificationHandlers) remove(c *gin.Context) {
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

func (h *notificationHandlers) test(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	ch, err := h.svc.Test(c.Request.Context(), principal(c), id)
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	c.JSON(http.StatusOK, toChannelResponse(ch))
}

type deliveryResponse struct {
	ID         uuid.UUID                   `json:"id"`
	Event      notification.EventType      `json:"event"`
	Title      string                      `json:"title"`
	Status     notification.DeliveryStatus `json:"status"`
	Attempts   int                         `json:"attempts"`
	LastError  string                      `json:"last_error"`
	OccurredAt time.Time                   `json:"occurred_at"`
	CreatedAt  time.Time                   `json:"created_at"`
	SentAt     *time.Time                  `json:"sent_at"`
}

func (h *notificationHandlers) deliveries(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	limit := 20
	if raw := c.Query("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 100 {
			writeError(c, h.logger, invalidQuery("limit", "Entier entre 1 et 100 attendu."))
			return
		}
		limit = n
	}
	ds, err := h.svc.Deliveries(c.Request.Context(), principal(c), id, limit)
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	items := make([]deliveryResponse, 0, len(ds))
	for _, d := range ds {
		r := deliveryResponse{
			ID: d.ID, Event: d.Event.Type, Title: d.Event.Title, Status: d.Status, Attempts: d.Attempts, LastError: d.LastError,
			OccurredAt: d.Event.OccurredAt.UTC(), CreatedAt: d.CreatedAt.UTC(),
		}
		if d.SentAt != nil {
			t := d.SentAt.UTC()
			r.SentAt = &t
		}
		items = append(items, r)
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}
