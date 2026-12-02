// Package webhooks receives Git provider webhooks: it authenticates them,
// deduplicates them, records them, then queues their processing. Nothing
// long runs in the HTTP handler (ADR-003, ADR-006).
package webhooks

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/application"
	"deployops/internal/domain/authz"
	"deployops/internal/domain/git"
	"deployops/internal/domain/webhook"
)

// Target is what is needed to receive a webhook for an application.
type Target = webhook.Target

// Store persists webhook secrets and deliveries.
type Store interface {
	GetTarget(ctx context.Context, appID uuid.UUID) (Target, error)
	SetSecret(ctx context.Context, appID uuid.UUID, encrypted []byte, at time.Time) error
	// RecordDelivery inserts d, or returns the existing delivery with the
	// same provider identifier and created=false.
	RecordDelivery(ctx context.Context, d webhook.Delivery) (stored webhook.Delivery, created bool, err error)
	GetDelivery(ctx context.Context, id uuid.UUID) (webhook.Delivery, error)
	MarkProcessed(ctx context.Context, id uuid.UUID, at time.Time) (bool, error)
	ListDeliveries(ctx context.Context, appID uuid.UUID, limit int) ([]webhook.Delivery, error)
}

// Enqueuer queues the processing of a delivery. Queuing the same delivery
// twice must be harmless.
type Enqueuer interface {
	EnqueueDelivery(ctx context.Context, id uuid.UUID) error
}

// Cipher encrypts secrets at rest, bound to a context.
type Cipher interface {
	Encrypt(plaintext []byte, context string) ([]byte, error)
	Decrypt(ciphertext []byte, context string) ([]byte, error)
}

// Deployer creates the deployments of an accepted delivery; doing it twice
// for the same delivery creates nothing more.
type Deployer interface {
	FromDelivery(ctx context.Context, d webhook.Delivery) error
}

// Service is the webhook use case.
type Service struct {
	store  Store
	queue  Enqueuer
	cipher Cipher
	logger *slog.Logger
	now    func() time.Time
	deploy Deployer
}

// WithDeployer sets the use case that turns deliveries into deployments
// (Worker side).
func (s *Service) WithDeployer(d Deployer) *Service {
	s.deploy = d
	return s
}

// NewService assembles the use case. now may be nil.
func NewService(store Store, queue Enqueuer, cipher Cipher, logger *slog.Logger, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{store: store, queue: queue, cipher: cipher, logger: logger, now: now}
}

// Outcome of a received delivery.
type Outcome string

const (
	OutcomeAccepted  Outcome = "accepted"
	OutcomeIgnored   Outcome = "ignored"
	OutcomeDuplicate Outcome = "duplicate"
)

// Result is returned to the provider.
type Result struct {
	Outcome    Outcome
	Reason     string
	DeliveryID uuid.UUID
}

// ReceiveInput is a raw delivery.
type ReceiveInput struct {
	Provider      string
	ApplicationID uuid.UUID
	Headers       webhook.Headers
	Body          []byte
}

// errUnknownWebhook hides whether the application exists, uses another
// provider or has no secret.
var errUnknownWebhook = apperror.New(apperror.KindNotFound, "Webhook inconnu.")

// Receive authenticates, records and queues a delivery.
func (s *Service) Receive(ctx context.Context, in ReceiveInput) (Result, error) {
	provider, err := git.ParseProviderKind(in.Provider)
	if err != nil {
		return Result{}, errUnknownWebhook
	}
	target, err := s.store.GetTarget(ctx, in.ApplicationID)
	if errors.Is(err, application.ErrNotFound) {
		return Result{}, errUnknownWebhook
	}
	if err != nil {
		return Result{}, err
	}
	if target.Provider != provider || len(target.EncryptedSecret) == 0 {
		return Result{}, errUnknownWebhook
	}
	secretBytes, err := s.cipher.Decrypt(target.EncryptedSecret, webhook.SecretContext(target.ApplicationID))
	if err != nil {
		return Result{}, fmt.Errorf("decrypt webhook secret: %w", err)
	}
	if err := webhook.Authenticate(provider, in.Headers, in.Body, string(secretBytes)); err != nil {
		s.logger.WarnContext(ctx, "webhook rejected", "application_id", in.ApplicationID, "provider", provider)
		return Result{}, apperror.Wrap(apperror.KindUnauthorized, "Signature du webhook invalide.", err)
	}

	ev, err := webhook.Parse(provider, in.Headers, in.Body)
	if err != nil {
		return Result{}, apperror.Wrap(apperror.KindValidation, "Livraison de webhook illisible.", err)
	}

	d := webhook.Delivery{
		ApplicationID: target.ApplicationID, Provider: provider, DeliveryID: ev.DeliveryID,
		Event: ev.Kind, Ref: ev.Branch, CommitSHA: ev.CommitSHA, ReceivedAt: s.now().UTC(),
		Environments: []string{},
	}
	d.Status, d.Reason, d.Environments = decide(target, ev)

	stored, created, err := s.store.RecordDelivery(ctx, d)
	if err != nil {
		return Result{}, err
	}
	if !created {
		// A provider retry after a failed enqueue: queue it again.
		if stored.Status == webhook.StatusAccepted && stored.ProcessedAt == nil {
			if err := s.queue.EnqueueDelivery(ctx, stored.ID); err != nil {
				return Result{}, apperror.Wrap(apperror.KindUnavailable, "File de tâches indisponible, réessayez.", err)
			}
		}
		return Result{Outcome: OutcomeDuplicate, Reason: "Livraison déjà reçue.", DeliveryID: stored.ID}, nil
	}

	s.logger.InfoContext(ctx, "webhook received", "application_id", d.ApplicationID, "delivery_id", stored.ID,
		"provider_delivery", ev.DeliveryID, "event", ev.Kind, "branch", ev.Branch, "status", d.Status, "environments", d.Environments)
	if d.Status != webhook.StatusAccepted {
		return Result{Outcome: OutcomeIgnored, Reason: d.Reason, DeliveryID: stored.ID}, nil
	}
	if err := s.queue.EnqueueDelivery(ctx, stored.ID); err != nil {
		// The delivery is recorded; the provider's retry re-queues it.
		return Result{}, apperror.Wrap(apperror.KindUnavailable, "File de tâches indisponible, réessayez.", err)
	}
	return Result{Outcome: OutcomeAccepted, DeliveryID: stored.ID}, nil
}

// decide tells whether a delivery triggers deployments, and which.
func decide(t Target, ev webhook.Event) (webhook.Status, string, []string) {
	switch {
	case ev.Kind != webhook.KindPush:
		return webhook.StatusIgnored, fmt.Sprintf("Événement %q non pris en charge.", ev.Kind), []string{}
	case ev.Tag:
		return webhook.StatusIgnored, "Les tags ne déclenchent pas de déploiement.", []string{}
	case ev.Deleted:
		return webhook.StatusIgnored, "Suppression de branche.", []string{}
	case ev.RepositoryID != t.RepositoryExternalID:
		return webhook.StatusIgnored, "Le dépôt de l'événement n'est pas celui de l'application.", []string{}
	}
	envs := []string{}
	for _, e := range t.Environments {
		if e.AutoDeploy && e.Branch == ev.Branch {
			envs = append(envs, string(e.Environment))
		}
	}
	if len(envs) == 0 {
		return webhook.StatusIgnored, fmt.Sprintf("Aucun environnement en déploiement automatique ne suit la branche %q.", ev.Branch), envs
	}
	return webhook.StatusAccepted, "", envs
}

// Process handles a queued delivery (Worker): it creates the deployments
// of the listed environments, then marks the delivery processed. It is
// idempotent: deployments are unique per (delivery, environment).
func (s *Service) Process(ctx context.Context, id uuid.UUID) error {
	d, err := s.store.GetDelivery(ctx, id)
	if errors.Is(err, webhook.ErrNotFound) {
		s.logger.WarnContext(ctx, "webhook delivery vanished", "delivery_id", id)
		return nil
	}
	if err != nil {
		return err
	}
	if d.ProcessedAt != nil || d.Status != webhook.StatusAccepted {
		return nil
	}
	if s.deploy != nil {
		if err := s.deploy.FromDelivery(ctx, d); err != nil {
			return fmt.Errorf("create deployments of delivery %s: %w", id, err)
		}
	}
	changed, err := s.store.MarkProcessed(ctx, id, s.now().UTC())
	if err != nil {
		return err
	}
	if changed {
		s.logger.InfoContext(ctx, "webhook delivery processed", "delivery_id", id, "application_id", d.ApplicationID,
			"commit", d.CommitSHA, "environments", d.Environments)
	}
	return nil
}

// Secret is a freshly generated webhook secret, shown once.
type Secret struct {
	Provider git.ProviderKind
	Value    string
}

// RotateSecret generates a new secret for an application; the previous one
// stops working immediately.
func (s *Service) RotateSecret(ctx context.Context, p authz.Principal, appID uuid.UUID) (Secret, error) {
	if err := authz.Require(p, authz.ApplicationsWrite); err != nil {
		return Secret{}, err
	}
	target, err := s.store.GetTarget(ctx, appID)
	if errors.Is(err, application.ErrNotFound) {
		return Secret{}, apperror.New(apperror.KindNotFound, "Application introuvable.")
	}
	if err != nil {
		return Secret{}, err
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return Secret{}, fmt.Errorf("generate webhook secret: %w", err)
	}
	value := hex.EncodeToString(raw)
	enc, err := s.cipher.Encrypt([]byte(value), webhook.SecretContext(appID))
	if err != nil {
		return Secret{}, fmt.Errorf("encrypt webhook secret: %w", err)
	}
	if err := s.store.SetSecret(ctx, appID, enc, s.now().UTC()); err != nil {
		return Secret{}, err
	}
	s.logger.InfoContext(ctx, "webhook secret rotated", "application_id", appID, "user_id", p.UserID)
	return Secret{Provider: target.Provider, Value: value}, nil
}

// Info describes the webhook of an application, without its secret.
type Info struct {
	Provider        git.ProviderKind
	Configured      bool
	SecretUpdatedAt *time.Time
	Deliveries      []webhook.Delivery
}

// RecentDeliveries is how many deliveries Info returns.
const RecentDeliveries = 20

// GetInfo returns the webhook state of an application.
func (s *Service) GetInfo(ctx context.Context, p authz.Principal, appID uuid.UUID) (Info, error) {
	if err := authz.Require(p, authz.ApplicationsRead); err != nil {
		return Info{}, err
	}
	target, err := s.store.GetTarget(ctx, appID)
	if errors.Is(err, application.ErrNotFound) {
		return Info{}, apperror.New(apperror.KindNotFound, "Application introuvable.")
	}
	if err != nil {
		return Info{}, err
	}
	deliveries, err := s.store.ListDeliveries(ctx, appID, RecentDeliveries)
	if err != nil {
		return Info{}, err
	}
	return Info{Provider: target.Provider, Configured: len(target.EncryptedSecret) > 0, SecretUpdatedAt: target.SecretUpdatedAt, Deliveries: deliveries}, nil
}
