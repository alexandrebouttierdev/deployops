// Package notifications manages notification channels and delivers
// events to them asynchronously (specification §16, ADR-013). A failure to
// notify never changes the outcome of what is notified.
package notifications

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/authz"
	"deployops/internal/domain/notification"
)

// Store persists channels and deliveries.
type Store interface {
	CreateChannel(ctx context.Context, c notification.Channel, encryptedSecret []byte) (notification.Channel, error)
	ListChannels(ctx context.Context) ([]notification.Channel, error)
	GetChannel(ctx context.Context, id uuid.UUID) (notification.Channel, []byte, error)
	UpdateChannel(ctx context.Context, c notification.Channel, replaceSecret bool, encryptedSecret []byte, at time.Time) (notification.Channel, error)
	RecordChannelResult(ctx context.Context, id uuid.UUID, status notification.Status, lastError string, at time.Time) error
	DeleteChannel(ctx context.Context, id uuid.UUID) error
	SubscribedChannels(ctx context.Context, t notification.EventType) ([]uuid.UUID, error)
	CreateDelivery(ctx context.Context, id, channelID uuid.UUID, e notification.Event, at time.Time) (bool, error)
	GetDelivery(ctx context.Context, id uuid.UUID) (notification.Delivery, error)
	ListDeliveries(ctx context.Context, channelID uuid.UUID, limit int) ([]notification.Delivery, error)
	RecordAttempt(ctx context.Context, id uuid.UUID, status notification.DeliveryStatus, lastError string, at time.Time) error
	SkipDelivery(ctx context.Context, id uuid.UUID, reason string, at time.Time) error
	StalePending(ctx context.Context, before time.Time, limit int) ([]uuid.UUID, error)
	PruneDeliveries(ctx context.Context, before time.Time) (int64, error)
}

// Queue enqueues deliveries (task notification:send).
type Queue interface {
	EnqueueNotification(ctx context.Context, deliveryID uuid.UUID) error
}

// Sender sends a message (Gotify, Telegram, SMTP, webhook).
type Sender interface {
	Send(ctx context.Context, m notification.Message) error
}

// Cipher encrypts channel secrets (ADR-005).
type Cipher interface {
	Encrypt(plaintext []byte, context string) ([]byte, error)
	Decrypt(ciphertext []byte, context string) ([]byte, error)
}

// Options configures the use case.
type Options struct {
	// PublicURL prefixes the relative links of events.
	PublicURL string
	// EmailEnabled is false without SMTP server.
	EmailEnabled bool
	// AllowInsecureHTTP accepts http:// URLs (tests).
	AllowInsecureHTTP bool
	// Retention bounds the age of deliveries (default 30 days).
	Retention time.Duration
}

// Service is the notification use case.
type Service struct {
	store  Store
	queue  Queue
	sender Sender
	cipher Cipher
	opts   Options
	logger *slog.Logger
	now    func() time.Time
}

// NewService assembles the use case. queue may be nil where nothing is
// published; sender where nothing is sent.
func NewService(store Store, queue Queue, sender Sender, cipher Cipher, opts Options, logger *slog.Logger, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	if opts.Retention <= 0 {
		opts.Retention = 30 * 24 * time.Hour
	}
	opts.PublicURL = strings.TrimSuffix(opts.PublicURL, "/")
	return &Service{store: store, queue: queue, sender: sender, cipher: cipher, opts: opts, logger: logger, now: now}
}

var errNotFound = apperror.New(apperror.KindNotFound, "Canal de notification introuvable.")

// errNameTaken is reported for a duplicate name.
var errNameTaken = apperror.New(apperror.KindConflict, "Un canal de notification porte déjà ce nom.")

// ErrPermanent marks a delivery a retry cannot fix.
var ErrPermanent = errors.New("permanent notification failure")

// Input is a channel definition from an administrator. Secret is empty to
// keep the stored one; Enabled nil keeps the current state (true on
// creation).
type Input struct {
	Kind     notification.Kind
	Name     string
	Settings notification.Settings
	Events   []notification.EventType
	Enabled  *bool
	Secret   string
}

// EmailEnabled reports whether email channels can be created.
func (s *Service) EmailEnabled() bool { return s.opts.EmailEnabled }

// List returns the channels.
func (s *Service) List(ctx context.Context, p authz.Principal) ([]notification.Channel, error) {
	if err := authz.Require(p, authz.SettingsManage); err != nil {
		return nil, err
	}
	return s.store.ListChannels(ctx)
}

// Get returns a channel.
func (s *Service) Get(ctx context.Context, p authz.Principal, id uuid.UUID) (notification.Channel, error) {
	if err := authz.Require(p, authz.SettingsManage); err != nil {
		return notification.Channel{}, err
	}
	c, _, err := s.store.GetChannel(ctx, id)
	if errors.Is(err, notification.ErrNotFound) {
		return c, errNotFound
	}
	return c, err
}

func (s *Service) validate(c notification.Channel, secret string, hasSecret bool) (notification.Channel, error) {
	if c.Kind == notification.Email && !s.opts.EmailEnabled {
		return c, apperror.New(apperror.KindValidation, "Canal de notification invalide.", apperror.Detail{
			Field: "kind", Message: "Aucun serveur SMTP n'est configuré (DEPLOYOPS_SMTP_HOST).",
		})
	}
	return notification.Validate(c, secret, hasSecret, s.opts.AllowInsecureHTTP)
}

func (s *Service) encrypt(id uuid.UUID, secret string) ([]byte, error) {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return nil, nil
	}
	return s.cipher.Encrypt([]byte(secret), notification.SecretContext(id))
}

// Create adds a channel.
func (s *Service) Create(ctx context.Context, p authz.Principal, in Input) (notification.Channel, error) {
	if err := authz.Require(p, authz.SettingsManage); err != nil {
		return notification.Channel{}, err
	}
	now := s.now()
	c := notification.Channel{
		ID: uuid.New(), Kind: in.Kind, Name: in.Name, Settings: in.Settings, Events: in.Events, Enabled: true,
		CreatedBy: p.UserID, CreatedAt: now,
	}
	if in.Enabled != nil {
		c.Enabled = *in.Enabled
	}
	c, err := s.validate(c, in.Secret, false)
	if err != nil {
		return c, err
	}
	enc, err := s.encrypt(c.ID, in.Secret)
	if err != nil {
		return c, err
	}
	created, err := s.store.CreateChannel(ctx, c, enc)
	if errors.Is(err, notification.ErrNameTaken) {
		return created, errNameTaken
	}
	return created, err
}

// Update changes a channel; its type cannot change.
func (s *Service) Update(ctx context.Context, p authz.Principal, id uuid.UUID, in Input) (notification.Channel, error) {
	if err := authz.Require(p, authz.SettingsManage); err != nil {
		return notification.Channel{}, err
	}
	cur, _, err := s.store.GetChannel(ctx, id)
	if errors.Is(err, notification.ErrNotFound) {
		return cur, errNotFound
	}
	if err != nil {
		return cur, err
	}
	if in.Kind != "" && in.Kind != cur.Kind {
		return cur, apperror.New(apperror.KindValidation, "Canal de notification invalide.", apperror.Detail{
			Field: "kind", Message: "Le type d'un canal ne change pas : créez-en un autre.",
		})
	}
	next := cur
	next.Name, next.Settings, next.Events = in.Name, in.Settings, in.Events
	if in.Enabled != nil {
		next.Enabled = *in.Enabled
	}
	next, err = s.validate(next, in.Secret, cur.HasSecret)
	if err != nil {
		return cur, err
	}
	enc, err := s.encrypt(id, in.Secret)
	if err != nil {
		return cur, err
	}
	updated, err := s.store.UpdateChannel(ctx, next, enc != nil, enc, s.now())
	switch {
	case errors.Is(err, notification.ErrNameTaken):
		return cur, errNameTaken
	case errors.Is(err, notification.ErrNotFound):
		return cur, errNotFound
	}
	return updated, err
}

// Delete removes a channel and its deliveries.
func (s *Service) Delete(ctx context.Context, p authz.Principal, id uuid.UUID) error {
	if err := authz.Require(p, authz.SettingsManage); err != nil {
		return err
	}
	if err := s.store.DeleteChannel(ctx, id); errors.Is(err, notification.ErrNotFound) {
		return errNotFound
	} else if err != nil {
		return err
	}
	return nil
}

// Deliveries returns the latest deliveries of a channel.
func (s *Service) Deliveries(ctx context.Context, p authz.Principal, id uuid.UUID, limit int) ([]notification.Delivery, error) {
	if _, err := s.Get(ctx, p, id); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	return s.store.ListDeliveries(ctx, id, limit)
}

// Test sends a test message now and records the outcome on the channel,
// which is returned (its LastStatus tells the result).
func (s *Service) Test(ctx context.Context, p authz.Principal, id uuid.UUID) (notification.Channel, error) {
	if err := authz.Require(p, authz.SettingsManage); err != nil {
		return notification.Channel{}, err
	}
	c, secret, err := s.channel(ctx, id)
	if errors.Is(err, notification.ErrNotFound) {
		return c, errNotFound
	}
	if err != nil {
		return c, err
	}
	e := notification.Event{
		Type: notification.Test, Title: "Notification de test",
		Text: fmt.Sprintf("Le canal « %s » de DeployOps fonctionne.", c.Name), Link: s.link("/settings"), OccurredAt: s.now(),
	}
	sendCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	status, msg := notification.StatusOK, ""
	if err := s.sender.Send(sendCtx, notification.Message{DeliveryID: uuid.New(), Channel: c, Secret: secret, Event: e}); err != nil {
		status, msg = notification.StatusFailed, errorText(err)
	}
	now := s.now()
	if err := s.store.RecordChannelResult(ctx, id, status, msg, now); err != nil {
		return c, err
	}
	c.LastStatus, c.LastError, c.LastSentAt = status, msg, &now
	return c, nil
}

func (s *Service) channel(ctx context.Context, id uuid.UUID) (notification.Channel, string, error) {
	c, enc, err := s.store.GetChannel(ctx, id)
	if err != nil {
		return c, "", err
	}
	if len(enc) == 0 {
		return c, "", nil
	}
	plain, err := s.cipher.Decrypt(enc, notification.SecretContext(id))
	if err != nil {
		return c, "", fmt.Errorf("decrypt notification channel secret: %w", err)
	}
	return c, string(plain), nil
}

func (s *Service) link(path string) string {
	if s.opts.PublicURL == "" || path == "" {
		return ""
	}
	if strings.HasPrefix(path, "/") {
		return s.opts.PublicURL + path
	}
	return path
}

// Publish records one delivery per subscribed channel and queues them.
// Errors are logged and never returned: notifying must not change the
// outcome of the caller (§16).
func (s *Service) Publish(ctx context.Context, e notification.Event) {
	if s == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if e.OccurredAt.IsZero() {
		e.OccurredAt = s.now()
	}
	if e.DedupKey == "" {
		e.DedupKey = string(e.Type) + ":" + uuid.NewString()
	}
	e.Link = s.link(e.Link)
	channels, err := s.store.SubscribedChannels(ctx, e.Type)
	if err != nil {
		s.logger.ErrorContext(ctx, "notification not published", "event", e.Type, "error", err)
		return
	}
	for _, ch := range channels {
		id := uuid.New()
		created, err := s.store.CreateDelivery(ctx, id, ch, e, s.now())
		if err != nil {
			s.logger.ErrorContext(ctx, "notification delivery not recorded", "event", e.Type, "channel_id", ch, "error", err)
			continue
		}
		if !created {
			continue
		}
		// A queuing failure is caught up by Reconcile.
		if s.queue == nil {
			continue
		}
		if err := s.queue.EnqueueNotification(ctx, id); err != nil {
			s.logger.WarnContext(ctx, "notification delivery not queued", "delivery_id", id, "error", err)
		}
	}
}

// Deliver sends a pending delivery. final tells that no retry follows a
// failure. Definitive failures wrap ErrPermanent.
func (s *Service) Deliver(ctx context.Context, id uuid.UUID, final bool) error {
	d, err := s.store.GetDelivery(ctx, id)
	if errors.Is(err, notification.ErrNotFound) {
		return nil // channel deleted
	}
	if err != nil {
		return err
	}
	if d.Status != notification.DeliveryPending {
		return nil
	}
	c, secret, err := s.channel(ctx, d.ChannelID)
	if errors.Is(err, notification.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !c.Enabled {
		return s.store.SkipDelivery(ctx, id, "Canal désactivé.", s.now())
	}
	sendErr := s.sender.Send(ctx, notification.Message{DeliveryID: id, Channel: c, Secret: secret, Event: d.Event})
	now := s.now()
	if sendErr == nil {
		return errors.Join(
			s.store.RecordAttempt(ctx, id, notification.DeliverySent, "", now),
			s.store.RecordChannelResult(ctx, c.ID, notification.StatusOK, "", now),
		)
	}
	msg := errorText(sendErr)
	rejected := errors.Is(sendErr, notification.ErrRejected)
	status := notification.DeliveryPending
	if rejected || final {
		status = notification.DeliveryFailed
	}
	if err := errors.Join(
		s.store.RecordAttempt(ctx, id, status, msg, now),
		s.store.RecordChannelResult(ctx, c.ID, notification.StatusFailed, msg, now),
	); err != nil {
		return err
	}
	s.logger.WarnContext(ctx, "notification not sent", "delivery_id", id, "channel_id", c.ID, "kind", c.Kind,
		"event", d.Event.Type, "final", rejected || final, "error", msg)
	if rejected {
		return fmt.Errorf("%w: %s", ErrPermanent, msg)
	}
	return errors.New(msg)
}

// staleAfter is the age of a pending delivery considered lost.
const staleAfter = 15 * time.Minute

// Reconcile queues again the pending deliveries whose task was lost.
// Queuing a delivery whose task still exists is a no-op.
func (s *Service) Reconcile(ctx context.Context) (int, error) {
	ids, err := s.store.StalePending(ctx, s.now().Add(-staleAfter), 500)
	if err != nil {
		return 0, err
	}
	var errs []error
	for _, id := range ids {
		errs = append(errs, s.queue.EnqueueNotification(ctx, id))
	}
	return len(ids), errors.Join(errs...)
}

// Prune deletes the deliveries older than the retention.
func (s *Service) Prune(ctx context.Context) (int64, error) {
	return s.store.PruneDeliveries(ctx, s.now().Add(-s.opts.Retention))
}

// errorText bounds a sending error recorded and shown to administrators;
// senders never put secrets in errors.
func errorText(err error) string {
	msg := err.Error()
	if r := []rune(msg); len(r) > 500 {
		msg = string(r[:500])
	}
	return msg
}
