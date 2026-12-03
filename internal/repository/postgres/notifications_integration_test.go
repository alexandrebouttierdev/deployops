//go:build integration

package postgres

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/notification"
)

func TestNotifications(t *testing.T) {
	ctx, q := setup(t)
	u := createUser(t, ctx, q, "notifier@example.com")
	repo := NewNotifications(testPool)
	now := time.Now().UTC().Truncate(time.Microsecond)

	c := notification.Channel{
		ID: uuid.New(), Kind: notification.Email, Name: "Ops", Settings: notification.Settings{Recipients: []string{"ops@example.com"}},
		Events: []notification.EventType{notification.DeploymentFailed, notification.TaskFailed}, Enabled: true, CreatedBy: u.ID, CreatedAt: now,
	}
	created, err := repo.CreateChannel(ctx, c, nil)
	if err != nil || created.HasSecret || created.Settings.Recipients[0] != "ops@example.com" || len(created.Events) != 2 {
		t.Fatalf("create %+v %v", created, err)
	}
	dup := c
	dup.ID, dup.Name = uuid.New(), "OPS"
	if _, err := repo.CreateChannel(ctx, dup, nil); err != notification.ErrNameTaken {
		t.Fatalf("case-insensitive name: %v", err)
	}
	hook := notification.Channel{
		ID: uuid.New(), Kind: notification.Webhook, Name: "CI", Settings: notification.Settings{URL: "https://hooks.example.com"},
		Events: []notification.EventType{notification.DeploymentFailed}, Enabled: false, CreatedAt: now,
	}
	if _, err := repo.CreateChannel(ctx, hook, []byte("encrypted")); err != nil {
		t.Fatal(err)
	}
	got, enc, err := repo.GetChannel(ctx, hook.ID)
	if err != nil || string(enc) != "encrypted" || !got.HasSecret || got.Settings.URL != "https://hooks.example.com" {
		t.Fatalf("get %+v %q %v", got, enc, err)
	}

	// Only enabled subscribed channels.
	ids, err := repo.SubscribedChannels(ctx, notification.DeploymentFailed)
	if err != nil || len(ids) != 1 || ids[0] != c.ID {
		t.Fatalf("subscribed %v %v", ids, err)
	}

	// Update keeping, then replacing the secret.
	hook.Enabled, hook.Name = true, "CI 2"
	if u, err := repo.UpdateChannel(ctx, hook, false, nil, now); err != nil || u.Name != "CI 2" || !u.HasSecret {
		t.Fatalf("update %+v %v", u, err)
	}
	if _, err := repo.UpdateChannel(ctx, hook, true, []byte("rotated"), now); err != nil {
		t.Fatal(err)
	}
	if _, enc, _ := repo.GetChannel(ctx, hook.ID); string(enc) != "rotated" {
		t.Fatalf("secret %q", enc)
	}
	if ids, _ := repo.SubscribedChannels(ctx, notification.DeploymentFailed); len(ids) != 2 {
		t.Fatalf("subscribed after enabling: %v", ids)
	}

	// Deliveries: deduplicated per channel.
	e := notification.Event{Type: notification.DeploymentFailed, Title: "échec", Text: "t", Link: "https://x/deployments/1", DedupKey: "k1", OccurredAt: now}
	d1 := uuid.New()
	if ok, err := repo.CreateDelivery(ctx, d1, c.ID, e, now); !ok || err != nil {
		t.Fatalf("delivery %v %v", ok, err)
	}
	if ok, err := repo.CreateDelivery(ctx, uuid.New(), c.ID, e, now); ok || err != nil {
		t.Fatalf("duplicate delivery %v %v", ok, err)
	}
	if ok, err := repo.CreateDelivery(ctx, uuid.New(), hook.ID, e, now); !ok || err != nil {
		t.Fatalf("other channel %v %v", ok, err)
	}
	if ok, err := repo.CreateDelivery(ctx, uuid.New(), uuid.New(), e, now); ok || err != nil {
		t.Fatalf("deleted channel %v %v", ok, err)
	}
	d, err := repo.GetDelivery(ctx, d1)
	if err != nil || d.Status != notification.DeliveryPending || d.Event.Title != "échec" || d.Event.Link != e.Link || !d.Event.OccurredAt.Equal(now) {
		t.Fatalf("get delivery %+v %v", d, err)
	}
	if ids, _ := repo.StalePending(ctx, now.Add(time.Minute), 10); len(ids) != 2 {
		t.Fatalf("stale %v", ids)
	}
	if err := repo.RecordAttempt(ctx, d1, notification.DeliveryPending, "HTTP 503", now); err != nil {
		t.Fatal(err)
	}
	if err := repo.RecordAttempt(ctx, d1, notification.DeliverySent, "", now); err != nil {
		t.Fatal(err)
	}
	if d, _ := repo.GetDelivery(ctx, d1); d.Status != notification.DeliverySent || d.Attempts != 2 || d.SentAt == nil {
		t.Fatalf("after attempts %+v", d)
	}
	if err := repo.RecordChannelResult(ctx, c.ID, notification.StatusOK, "", now); err != nil {
		t.Fatal(err)
	}
	if ch, _, _ := repo.GetChannel(ctx, c.ID); ch.LastStatus != notification.StatusOK || ch.LastSentAt == nil {
		t.Fatalf("channel result %+v", ch)
	}
	if ds, err := repo.ListDeliveries(ctx, c.ID, 10); err != nil || len(ds) != 1 {
		t.Fatalf("list %v %v", ds, err)
	}
	if n, err := repo.PruneDeliveries(ctx, now.Add(time.Second)); err != nil || n != 2 {
		t.Fatalf("prune %d %v", n, err)
	}
	if err := repo.DeleteChannel(ctx, hook.ID); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeleteChannel(ctx, hook.ID); err != notification.ErrNotFound {
		t.Fatalf("delete twice %v", err)
	}
	if l, _ := repo.ListChannels(ctx); len(l) != 1 {
		t.Fatalf("list channels %d", len(l))
	}
}
