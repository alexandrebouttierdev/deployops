package notifications

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/authz"
	"deployops/internal/domain/notification"
	"deployops/internal/domain/user"
)

var (
	admin = authz.Principal{UserID: uuid.New(), Role: user.RoleAdministrator}
	dev   = authz.Principal{UserID: uuid.New(), Role: user.RoleDeveloper}
	t0    = time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
)

const webhookSecret = "efefefefefefefefefef"

type fakeStore struct {
	channels   map[uuid.UUID]notification.Channel
	secrets    map[uuid.UUID][]byte
	deliveries map[uuid.UUID]notification.Delivery
	dedup      map[string]bool
	attempts   map[uuid.UUID]int
}

func newStore() *fakeStore {
	return &fakeStore{
		channels: map[uuid.UUID]notification.Channel{}, secrets: map[uuid.UUID][]byte{},
		deliveries: map[uuid.UUID]notification.Delivery{}, dedup: map[string]bool{}, attempts: map[uuid.UUID]int{},
	}
}

func (f *fakeStore) CreateChannel(_ context.Context, c notification.Channel, enc []byte) (notification.Channel, error) {
	for _, e := range f.channels {
		if strings.EqualFold(e.Name, c.Name) {
			return c, notification.ErrNameTaken
		}
	}
	c.HasSecret = len(enc) > 0
	f.channels[c.ID], f.secrets[c.ID] = c, enc
	return c, nil
}
func (f *fakeStore) ListChannels(context.Context) ([]notification.Channel, error) {
	var out []notification.Channel
	for _, c := range f.channels {
		out = append(out, c)
	}
	return out, nil
}
func (f *fakeStore) GetChannel(_ context.Context, id uuid.UUID) (notification.Channel, []byte, error) {
	c, ok := f.channels[id]
	if !ok {
		return c, nil, notification.ErrNotFound
	}
	return c, f.secrets[id], nil
}
func (f *fakeStore) UpdateChannel(_ context.Context, c notification.Channel, replace bool, enc []byte, _ time.Time) (notification.Channel, error) {
	if replace {
		f.secrets[c.ID] = enc
	}
	c.HasSecret = len(f.secrets[c.ID]) > 0
	f.channels[c.ID] = c
	return c, nil
}
func (f *fakeStore) RecordChannelResult(_ context.Context, id uuid.UUID, st notification.Status, msg string, at time.Time) error {
	c := f.channels[id]
	c.LastStatus, c.LastError, c.LastSentAt = st, msg, &at
	f.channels[id] = c
	return nil
}
func (f *fakeStore) DeleteChannel(_ context.Context, id uuid.UUID) error {
	if _, ok := f.channels[id]; !ok {
		return notification.ErrNotFound
	}
	delete(f.channels, id)
	return nil
}
func (f *fakeStore) SubscribedChannels(_ context.Context, t notification.EventType) ([]uuid.UUID, error) {
	var out []uuid.UUID
	for _, c := range f.channels {
		if c.Subscribed(t) {
			out = append(out, c.ID)
		}
	}
	return out, nil
}
func (f *fakeStore) CreateDelivery(_ context.Context, id, ch uuid.UUID, e notification.Event, at time.Time) (bool, error) {
	k := ch.String() + e.DedupKey
	if f.dedup[k] {
		return false, nil
	}
	f.dedup[k] = true
	f.deliveries[id] = notification.Delivery{ID: id, ChannelID: ch, Event: e, Status: notification.DeliveryPending, CreatedAt: at}
	return true, nil
}
func (f *fakeStore) GetDelivery(_ context.Context, id uuid.UUID) (notification.Delivery, error) {
	d, ok := f.deliveries[id]
	if !ok {
		return d, notification.ErrNotFound
	}
	return d, nil
}
func (f *fakeStore) ListDeliveries(_ context.Context, ch uuid.UUID, _ int) ([]notification.Delivery, error) {
	var out []notification.Delivery
	for _, d := range f.deliveries {
		if d.ChannelID == ch {
			out = append(out, d)
		}
	}
	return out, nil
}
func (f *fakeStore) RecordAttempt(_ context.Context, id uuid.UUID, st notification.DeliveryStatus, msg string, _ time.Time) error {
	d := f.deliveries[id]
	d.Status, d.LastError = st, msg
	d.Attempts++
	f.deliveries[id] = d
	return nil
}
func (f *fakeStore) SkipDelivery(_ context.Context, id uuid.UUID, reason string, _ time.Time) error {
	d := f.deliveries[id]
	d.Status, d.LastError = notification.DeliverySkipped, reason
	f.deliveries[id] = d
	return nil
}
func (f *fakeStore) StalePending(_ context.Context, _ time.Time, _ int) ([]uuid.UUID, error) {
	var out []uuid.UUID
	for _, d := range f.deliveries {
		if d.Status == notification.DeliveryPending {
			out = append(out, d.ID)
		}
	}
	return out, nil
}
func (f *fakeStore) PruneDeliveries(_ context.Context, before time.Time) (int64, error) {
	var n int64
	for id, d := range f.deliveries {
		if d.CreatedAt.Before(before) {
			delete(f.deliveries, id)
			n++
		}
	}
	return n, nil
}

type fakeQueue struct{ ids []uuid.UUID }

func (q *fakeQueue) EnqueueNotification(_ context.Context, id uuid.UUID) error {
	q.ids = append(q.ids, id)
	return nil
}

type fakeSender struct {
	sent []notification.Message
	err  error
}

func (s *fakeSender) Send(_ context.Context, m notification.Message) error {
	s.sent = append(s.sent, m)
	return s.err
}

// xorCipher is reversible and context-bound: enough to check that secrets
// are stored encrypted with their context.
type xorCipher struct{}

func (xorCipher) Encrypt(p []byte, ctx string) ([]byte, error) {
	return append([]byte(ctx+"|"), bytes.ToUpper(p)...), nil
}
func (xorCipher) Decrypt(c []byte, ctx string) ([]byte, error) {
	if !bytes.HasPrefix(c, []byte(ctx+"|")) {
		return nil, errors.New("wrong context")
	}
	return bytes.ToLower(c[len(ctx)+1:]), nil
}

func setup(opts Options) (*Service, *fakeStore, *fakeQueue, *fakeSender) {
	st, q, snd := newStore(), &fakeQueue{}, &fakeSender{}
	if opts.PublicURL == "" {
		opts.PublicURL = "https://deploy.example.com/"
	}
	return NewService(st, q, snd, xorCipher{}, opts, nil, func() time.Time { return t0 }), st, q, snd
}

func webhookInput() Input {
	return Input{
		Kind: notification.Webhook, Name: "CI", Settings: notification.Settings{URL: "https://hooks.example.com/x"},
		Events: []notification.EventType{notification.DeploymentFailed, notification.DeploymentBlocked}, Secret: webhookSecret,
	}
}

func kindOf(err error) apperror.Kind {
	var ae *apperror.Error
	if errors.As(err, &ae) {
		return ae.Kind
	}
	return ""
}

func TestChannelLifecycle(t *testing.T) {
	s, st, _, _ := setup(Options{})
	ctx := context.Background()
	if _, err := s.Create(ctx, dev, webhookInput()); kindOf(err) != apperror.KindForbidden {
		t.Fatalf("developer: %v", err)
	}
	c, err := s.Create(ctx, admin, webhookInput())
	if err != nil {
		t.Fatal(err)
	}
	if !c.Enabled || !c.HasSecret || bytes.Contains(st.secrets[c.ID], []byte(webhookSecret)) ||
		!bytes.HasPrefix(st.secrets[c.ID], []byte(notification.SecretContext(c.ID))) {
		t.Fatalf("created %+v secret %q", c, st.secrets[c.ID])
	}
	if _, err := s.Create(ctx, admin, webhookInput()); kindOf(err) != apperror.KindConflict {
		t.Fatalf("duplicate: %v", err)
	}
	// Email without SMTP server.
	if _, err := s.Create(ctx, admin, Input{Kind: notification.Email, Name: "Ops", Settings: notification.Settings{Recipients: []string{"a@example.com"}}, Events: notification.EventTypes}); kindOf(err) != apperror.KindValidation {
		t.Fatalf("email without smtp: %v", err)
	}

	// Update keeping the secret; disabling.
	off := false
	in := webhookInput()
	in.Secret, in.Name, in.Enabled = "", "CI bis", &off
	u, err := s.Update(ctx, admin, c.ID, in)
	if err != nil || u.Name != "CI bis" || u.Enabled || !u.HasSecret || !bytes.Equal(st.secrets[c.ID], []byte(notification.SecretContext(c.ID)+"|"+strings.ToUpper(webhookSecret))) {
		t.Fatalf("update %+v %v", u, err)
	}
	in.Kind = notification.Gotify
	if _, err := s.Update(ctx, admin, c.ID, in); kindOf(err) != apperror.KindValidation {
		t.Fatalf("kind change: %v", err)
	}
	if _, err := s.Update(ctx, admin, uuid.New(), webhookInput()); kindOf(err) != apperror.KindNotFound {
		t.Fatalf("missing: %v", err)
	}
	if err := s.Delete(ctx, admin, c.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, admin, c.ID); kindOf(err) != apperror.KindNotFound {
		t.Fatalf("deleted twice: %v", err)
	}
}

func TestPublishAndDeliver(t *testing.T) {
	s, st, q, snd := setup(Options{})
	ctx := context.Background()
	c, err := s.Create(ctx, admin, webhookInput())
	if err != nil {
		t.Fatal(err)
	}
	off := false
	other := webhookInput()
	other.Name, other.Enabled = "Off", &off
	if _, err := s.Create(ctx, admin, other); err != nil {
		t.Fatal(err)
	}

	// Not subscribed: nothing.
	s.Publish(ctx, notification.Event{Type: notification.DeploymentSucceeded, Title: "ok"})
	if len(q.ids) != 0 {
		t.Fatal("unsubscribed channel notified")
	}
	e := notification.Event{Type: notification.DeploymentFailed, Title: "api a échoué", Text: "health check", Link: "/deployments/1", DedupKey: "deployment.failed:1"}
	s.Publish(ctx, e)
	s.Publish(ctx, e) // deduplicated
	if len(q.ids) != 1 {
		t.Fatalf("queued %v", q.ids)
	}
	id := q.ids[0]
	if d := st.deliveries[id]; d.Event.Link != "https://deploy.example.com/deployments/1" || !d.Event.OccurredAt.Equal(t0) {
		t.Fatalf("delivery %+v", d)
	}

	// Transient failure: still pending, retried.
	snd.err = errors.New("webhook: HTTP 503")
	if err := s.Deliver(ctx, id, false); err == nil || errors.Is(err, ErrPermanent) {
		t.Fatalf("transient: %v", err)
	}
	if d := st.deliveries[id]; d.Status != notification.DeliveryPending || d.Attempts != 1 || st.channels[c.ID].LastStatus != notification.StatusFailed {
		t.Fatalf("after transient %+v", d)
	}
	if snd.sent[0].Secret != webhookSecret || snd.sent[0].DeliveryID != id {
		t.Fatal("message")
	}
	// Success.
	snd.err = nil
	if err := s.Deliver(ctx, id, false); err != nil {
		t.Fatal(err)
	}
	if d := st.deliveries[id]; d.Status != notification.DeliverySent || st.channels[c.ID].LastStatus != notification.StatusOK {
		t.Fatalf("after success %+v", d)
	}
	// Already sent: not again.
	if err := s.Deliver(ctx, id, false); err != nil || len(snd.sent) != 2 {
		t.Fatalf("resent: %v %d", err, len(snd.sent))
	}

	// Rejected: permanent.
	s.Publish(ctx, notification.Event{Type: notification.DeploymentBlocked, Title: "bloqué"})
	id2 := q.ids[len(q.ids)-1]
	snd.err = fmt.Errorf("%w: webhook: HTTP 404", notification.ErrRejected)
	if err := s.Deliver(ctx, id2, false); !errors.Is(err, ErrPermanent) || st.deliveries[id2].Status != notification.DeliveryFailed {
		t.Fatalf("rejected: %v %+v", err, st.deliveries[id2])
	}
	// Final transient failure.
	s.Publish(ctx, notification.Event{Type: notification.DeploymentBlocked, Title: "bloqué"})
	id3 := q.ids[len(q.ids)-1]
	snd.err = errors.New("timeout")
	if err := s.Deliver(ctx, id3, true); err == nil || st.deliveries[id3].Status != notification.DeliveryFailed {
		t.Fatalf("final: %v", err)
	}

	// Disabled meanwhile: skipped.
	s.Publish(ctx, notification.Event{Type: notification.DeploymentBlocked, Title: "bloqué"})
	id4 := q.ids[len(q.ids)-1]
	in := webhookInput()
	in.Enabled = &off
	if _, err := s.Update(ctx, admin, c.ID, in); err != nil {
		t.Fatal(err)
	}
	if err := s.Deliver(ctx, id4, false); err != nil || st.deliveries[id4].Status != notification.DeliverySkipped {
		t.Fatalf("disabled: %v %+v", err, st.deliveries[id4])
	}
	// Deleted channel / delivery: nothing to do.
	if err := s.Deliver(ctx, uuid.New(), false); err != nil {
		t.Fatal(err)
	}
}

func TestTestReconcilePrune(t *testing.T) {
	s, st, q, snd := setup(Options{})
	ctx := context.Background()
	c, _ := s.Create(ctx, admin, webhookInput())
	got, err := s.Test(ctx, admin, c.ID)
	if err != nil || got.LastStatus != notification.StatusOK || len(snd.sent) != 1 || snd.sent[0].Event.Type != notification.Test ||
		snd.sent[0].Event.Link != "https://deploy.example.com/settings" {
		t.Fatalf("test %+v %v", got, err)
	}
	snd.err = fmt.Errorf("%w: webhook: HTTP 401", notification.ErrRejected)
	got, err = s.Test(ctx, admin, c.ID)
	if err != nil || got.LastStatus != notification.StatusFailed || !strings.Contains(got.LastError, "401") {
		t.Fatalf("failed test %+v %v", got, err)
	}
	if _, err := s.Test(ctx, dev, c.ID); kindOf(err) != apperror.KindForbidden {
		t.Fatal("developer test")
	}

	s.Publish(ctx, notification.Event{Type: notification.DeploymentFailed, Title: "x"})
	q.ids = nil
	if n, err := s.Reconcile(ctx); err != nil || n != 1 || len(q.ids) != 1 {
		t.Fatalf("reconcile %d %v", n, err)
	}
	for id, d := range st.deliveries {
		d.CreatedAt = t0.Add(-31 * 24 * time.Hour)
		st.deliveries[id] = d
	}
	if n, err := s.Prune(ctx); err != nil || n != 1 {
		t.Fatalf("prune %d %v", n, err)
	}
	var nilService *Service
	nilService.Publish(ctx, notification.Event{Type: notification.TaskFailed})
}
