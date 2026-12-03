package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"deployops/internal/domain/notification"
	"deployops/internal/repository/postgres/sqlcgen"
)

// Notifications persists notification channels and deliveries (ADR-013).
type Notifications struct {
	q *sqlcgen.Queries
}

// NewNotifications returns the notification repository.
func NewNotifications(pool *pgxpool.Pool) *Notifications {
	return &Notifications{q: sqlcgen.New(pool)}
}

type channelSettings struct {
	URL        string   `json:"url,omitempty"`
	ChatID     string   `json:"chat_id,omitempty"`
	Recipients []string `json:"recipients,omitempty"`
}

type eventPayload struct {
	Title      string    `json:"title"`
	Text       string    `json:"text"`
	Link       string    `json:"link,omitempty"`
	OccurredAt time.Time `json:"occurred_at"`
}

func eventTypes(events []notification.EventType) []string {
	out := make([]string, len(events))
	for i, e := range events {
		out[i] = string(e)
	}
	return out
}

// CreateChannel inserts c with its encrypted secret (nil: none).
func (r *Notifications) CreateChannel(ctx context.Context, c notification.Channel, encryptedSecret []byte) (notification.Channel, error) {
	settings, err := json.Marshal(channelSettings(c.Settings))
	if err != nil {
		return notification.Channel{}, err
	}
	row, err := r.q.CreateNotificationChannel(ctx, sqlcgen.CreateNotificationChannelParams{
		ID: c.ID, Kind: string(c.Kind), Name: c.Name, Settings: settings, EncryptedSecret: encryptedSecret,
		Events: eventTypes(c.Events), Enabled: c.Enabled, CreatedBy: nullUUID(c.CreatedBy), CreatedAt: c.CreatedAt,
	})
	if pgErrCode(err) == pgUniqueViolation {
		return notification.Channel{}, notification.ErrNameTaken
	}
	if err != nil {
		return notification.Channel{}, fmt.Errorf("insert notification channel: %w", err)
	}
	return toChannel(row)
}

// ListChannels returns every channel, by name.
func (r *Notifications) ListChannels(ctx context.Context) ([]notification.Channel, error) {
	rows, err := r.q.ListNotificationChannels(ctx)
	if err != nil {
		return nil, fmt.Errorf("list notification channels: %w", err)
	}
	out := make([]notification.Channel, 0, len(rows))
	for _, row := range rows {
		c, err := toChannel(row)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

// GetChannel returns a channel and its encrypted secret.
func (r *Notifications) GetChannel(ctx context.Context, id uuid.UUID) (notification.Channel, []byte, error) {
	row, err := r.q.GetNotificationChannel(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return notification.Channel{}, nil, notification.ErrNotFound
	}
	if err != nil {
		return notification.Channel{}, nil, fmt.Errorf("get notification channel: %w", err)
	}
	c, err := toChannel(row)
	return c, row.EncryptedSecret, err
}

// UpdateChannel stores the new definition of c. replaceSecret replaces
// the encrypted secret by encryptedSecret (nil clears it).
func (r *Notifications) UpdateChannel(ctx context.Context, c notification.Channel, replaceSecret bool, encryptedSecret []byte, at time.Time) (notification.Channel, error) {
	settings, err := json.Marshal(channelSettings(c.Settings))
	if err != nil {
		return notification.Channel{}, err
	}
	row, err := r.q.UpdateNotificationChannel(ctx, sqlcgen.UpdateNotificationChannelParams{
		ID: c.ID, Name: c.Name, Settings: settings, Events: eventTypes(c.Events), Enabled: c.Enabled,
		ReplaceSecret: replaceSecret, EncryptedSecret: encryptedSecret, UpdatedAt: at,
	})
	switch {
	case pgErrCode(err) == pgUniqueViolation:
		return notification.Channel{}, notification.ErrNameTaken
	case errors.Is(err, pgx.ErrNoRows):
		return notification.Channel{}, notification.ErrNotFound
	case err != nil:
		return notification.Channel{}, fmt.Errorf("update notification channel: %w", err)
	}
	return toChannel(row)
}

// RecordChannelResult stores the outcome of the last sending.
func (r *Notifications) RecordChannelResult(ctx context.Context, id uuid.UUID, status notification.Status, lastError string, at time.Time) error {
	if err := r.q.RecordNotificationChannelResult(ctx, sqlcgen.RecordNotificationChannelResultParams{
		ID: id, LastStatus: string(status), LastError: lastError, SentAt: at,
	}); err != nil {
		return fmt.Errorf("record notification channel result: %w", err)
	}
	return nil
}

// DeleteChannel removes a channel and its deliveries.
func (r *Notifications) DeleteChannel(ctx context.Context, id uuid.UUID) error {
	n, err := r.q.DeleteNotificationChannel(ctx, id)
	if err != nil {
		return fmt.Errorf("delete notification channel: %w", err)
	}
	if n == 0 {
		return notification.ErrNotFound
	}
	return nil
}

// SubscribedChannels returns the enabled channels subscribed to t.
func (r *Notifications) SubscribedChannels(ctx context.Context, t notification.EventType) ([]uuid.UUID, error) {
	ids, err := r.q.ListSubscribedNotificationChannels(ctx, string(t))
	if err != nil {
		return nil, fmt.Errorf("list subscribed channels: %w", err)
	}
	return ids, nil
}

// CreateDelivery records a pending delivery of e to a channel. created is
// false when a delivery of the same deduplication key exists.
func (r *Notifications) CreateDelivery(ctx context.Context, id, channelID uuid.UUID, e notification.Event, at time.Time) (bool, error) {
	payload, err := json.Marshal(eventPayload{Title: e.Title, Text: e.Text, Link: e.Link, OccurredAt: e.OccurredAt.UTC()})
	if err != nil {
		return false, err
	}
	_, err = r.q.CreateNotificationDelivery(ctx, sqlcgen.CreateNotificationDeliveryParams{
		ID: id, ChannelID: channelID, EventType: string(e.Type), Payload: payload, DedupKey: e.DedupKey, CreatedAt: at,
	})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return false, nil
	case isStillReferenced(err):
		// The channel was deleted meanwhile.
		return false, nil
	case err != nil:
		return false, fmt.Errorf("insert notification delivery: %w", err)
	}
	return true, nil
}

// GetDelivery returns a delivery.
func (r *Notifications) GetDelivery(ctx context.Context, id uuid.UUID) (notification.Delivery, error) {
	row, err := r.q.GetNotificationDelivery(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return notification.Delivery{}, notification.ErrNotFound
	}
	if err != nil {
		return notification.Delivery{}, fmt.Errorf("get notification delivery: %w", err)
	}
	return toNotificationDelivery(row)
}

// ListDeliveries returns the latest deliveries of a channel.
func (r *Notifications) ListDeliveries(ctx context.Context, channelID uuid.UUID, limit int) ([]notification.Delivery, error) {
	rows, err := r.q.ListNotificationDeliveries(ctx, sqlcgen.ListNotificationDeliveriesParams{ChannelID: channelID, Limit: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("list notification deliveries: %w", err)
	}
	out := make([]notification.Delivery, 0, len(rows))
	for _, row := range rows {
		d, err := toNotificationDelivery(row)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, nil
}

// RecordAttempt counts an attempt and stores its outcome.
func (r *Notifications) RecordAttempt(ctx context.Context, id uuid.UUID, status notification.DeliveryStatus, lastError string, at time.Time) error {
	if err := r.q.RecordNotificationDelivery(ctx, sqlcgen.RecordNotificationDeliveryParams{
		ID: id, Status: string(status), LastError: lastError, At: at,
	}); err != nil {
		return fmt.Errorf("record notification delivery: %w", err)
	}
	return nil
}

// SkipDelivery marks a pending delivery as skipped (channel disabled).
func (r *Notifications) SkipDelivery(ctx context.Context, id uuid.UUID, reason string, at time.Time) error {
	if err := r.q.SkipNotificationDelivery(ctx, sqlcgen.SkipNotificationDeliveryParams{ID: id, Reason: reason, At: at}); err != nil {
		return fmt.Errorf("skip notification delivery: %w", err)
	}
	return nil
}

// StalePending returns pending deliveries not updated since before.
func (r *Notifications) StalePending(ctx context.Context, before time.Time, limit int) ([]uuid.UUID, error) {
	ids, err := r.q.ListStalePendingNotificationDeliveries(ctx, sqlcgen.ListStalePendingNotificationDeliveriesParams{
		Before: before, MaxRows: int32(limit),
	})
	if err != nil {
		return nil, fmt.Errorf("list pending notification deliveries: %w", err)
	}
	return ids, nil
}

// PruneDeliveries deletes deliveries created before before.
func (r *Notifications) PruneDeliveries(ctx context.Context, before time.Time) (int64, error) {
	n, err := r.q.DeleteNotificationDeliveriesBefore(ctx, before)
	if err != nil {
		return 0, fmt.Errorf("prune notification deliveries: %w", err)
	}
	return n, nil
}

func toChannel(row sqlcgen.NotificationChannel) (notification.Channel, error) {
	var s channelSettings
	if err := json.Unmarshal(row.Settings, &s); err != nil {
		return notification.Channel{}, fmt.Errorf("notification channel %s settings: %w", row.ID, err)
	}
	events := make([]notification.EventType, len(row.Events))
	for i, e := range row.Events {
		events[i] = notification.EventType(e)
	}
	return notification.Channel{
		ID: row.ID, Kind: notification.Kind(row.Kind), Name: row.Name, Settings: notification.Settings(s), Events: events,
		Enabled: row.Enabled, HasSecret: len(row.EncryptedSecret) > 0, LastStatus: notification.Status(row.LastStatus),
		LastError: row.LastError, LastSentAt: row.LastSentAt, CreatedBy: row.CreatedBy.UUID,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}, nil
}

func toNotificationDelivery(row sqlcgen.NotificationDelivery) (notification.Delivery, error) {
	var p eventPayload
	if err := json.Unmarshal(row.Payload, &p); err != nil {
		return notification.Delivery{}, fmt.Errorf("notification delivery %s payload: %w", row.ID, err)
	}
	return notification.Delivery{
		ID: row.ID, ChannelID: row.ChannelID,
		Event: notification.Event{
			Type: notification.EventType(row.EventType), Title: p.Title, Text: p.Text, Link: p.Link,
			DedupKey: row.DedupKey, OccurredAt: p.OccurredAt,
		},
		Status: notification.DeliveryStatus(row.Status), Attempts: int(row.Attempts), LastError: row.LastError,
		CreatedAt: row.CreatedAt, SentAt: row.SentAt,
	}, nil
}
