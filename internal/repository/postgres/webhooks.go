package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"deployops/internal/domain/application"
	"deployops/internal/domain/git"
	"deployops/internal/domain/webhook"
	"deployops/internal/repository/postgres/sqlcgen"
)

// Webhooks persists webhook secrets and deliveries.
type Webhooks struct {
	q *sqlcgen.Queries
}

// NewWebhooks returns the webhook repository.
func NewWebhooks(pool *pgxpool.Pool) *Webhooks {
	return &Webhooks{q: sqlcgen.New(pool)}
}

// GetTarget returns the webhook target of an application.
func (r *Webhooks) GetTarget(ctx context.Context, appID uuid.UUID) (webhook.Target, error) {
	row, err := r.q.GetWebhookTarget(ctx, appID)
	if errors.Is(err, pgx.ErrNoRows) {
		return webhook.Target{}, application.ErrNotFound
	}
	if err != nil {
		return webhook.Target{}, fmt.Errorf("get webhook target: %w", err)
	}
	envRows, err := r.q.ListApplicationEnvironments(ctx, []uuid.UUID{appID})
	if err != nil {
		return webhook.Target{}, fmt.Errorf("list environments: %w", err)
	}
	t := webhook.Target{
		ApplicationID: row.ID, Provider: git.ProviderKind(row.Provider), RepositoryExternalID: row.RepositoryExternalID,
		EncryptedSecret: row.EncryptedWebhookSecret, SecretUpdatedAt: row.WebhookSecretUpdatedAt,
	}
	for _, e := range envRows {
		t.Environments = append(t.Environments, application.EnvironmentConfig{
			Environment: application.Environment(e.Environment), Branch: e.Branch, AutoDeploy: e.AutoDeploy, UpdatedAt: e.UpdatedAt,
		})
	}
	return t, nil
}

// SetSecret stores a new encrypted secret.
func (r *Webhooks) SetSecret(ctx context.Context, appID uuid.UUID, encrypted []byte, at time.Time) error {
	n, err := r.q.SetWebhookSecret(ctx, sqlcgen.SetWebhookSecretParams{ID: appID, EncryptedSecret: encrypted, At: at})
	if err != nil {
		return fmt.Errorf("set webhook secret: %w", err)
	}
	if n == 0 {
		return application.ErrNotFound
	}
	return nil
}

// RecordDelivery inserts a delivery or returns the existing one.
func (r *Webhooks) RecordDelivery(ctx context.Context, d webhook.Delivery) (webhook.Delivery, bool, error) {
	row, err := r.q.InsertWebhookDelivery(ctx, sqlcgen.InsertWebhookDeliveryParams{
		ApplicationID: d.ApplicationID, Provider: string(d.Provider), DeliveryID: d.DeliveryID, Event: d.Event,
		Ref: d.Ref, CommitSha: d.CommitSHA, Status: string(d.Status), Reason: d.Reason,
		Environments: d.Environments, ReceivedAt: d.ReceivedAt,
	})
	if err == nil {
		return toDelivery(row), true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return webhook.Delivery{}, false, fmt.Errorf("insert delivery: %w", err)
	}
	existing, err := r.q.GetWebhookDeliveryByProviderID(ctx, sqlcgen.GetWebhookDeliveryByProviderIDParams{Provider: string(d.Provider), DeliveryID: d.DeliveryID})
	if err != nil {
		return webhook.Delivery{}, false, fmt.Errorf("get existing delivery: %w", err)
	}
	return toDelivery(existing), false, nil
}

// GetDelivery returns a delivery by its DeployOps identifier.
func (r *Webhooks) GetDelivery(ctx context.Context, id uuid.UUID) (webhook.Delivery, error) {
	row, err := r.q.GetWebhookDelivery(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return webhook.Delivery{}, webhook.ErrNotFound
	}
	if err != nil {
		return webhook.Delivery{}, fmt.Errorf("get delivery: %w", err)
	}
	return toDelivery(row), nil
}

// MarkProcessed records the processing once; it reports whether it changed.
func (r *Webhooks) MarkProcessed(ctx context.Context, id uuid.UUID, at time.Time) (bool, error) {
	n, err := r.q.MarkWebhookDeliveryProcessed(ctx, sqlcgen.MarkWebhookDeliveryProcessedParams{ID: id, At: at})
	if err != nil {
		return false, fmt.Errorf("mark delivery processed: %w", err)
	}
	return n == 1, nil
}

// ListDeliveries returns the latest deliveries of an application.
func (r *Webhooks) ListDeliveries(ctx context.Context, appID uuid.UUID, limit int) ([]webhook.Delivery, error) {
	rows, err := r.q.ListWebhookDeliveries(ctx, sqlcgen.ListWebhookDeliveriesParams{ApplicationID: appID, Limit: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("list deliveries: %w", err)
	}
	out := make([]webhook.Delivery, 0, len(rows))
	for _, row := range rows {
		out = append(out, toDelivery(row))
	}
	return out, nil
}

func toDelivery(row sqlcgen.WebhookDelivery) webhook.Delivery {
	return webhook.Delivery{
		ID: row.ID, ApplicationID: row.ApplicationID, Provider: git.ProviderKind(row.Provider), DeliveryID: row.DeliveryID,
		Event: row.Event, Ref: row.Ref, CommitSHA: row.CommitSha, Status: webhook.Status(row.Status), Reason: row.Reason,
		Environments: row.Environments, ReceivedAt: row.ReceivedAt, ProcessedAt: row.ProcessedAt,
	}
}
