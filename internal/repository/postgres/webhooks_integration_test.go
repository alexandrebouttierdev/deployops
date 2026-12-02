//go:build integration

package postgres

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/application"
	"deployops/internal/domain/git"
	"deployops/internal/domain/webhook"
)

func TestWebhooksRepository(t *testing.T) {
	ctx, apps, _, connID := appFixture(t)
	app := newApp("hooks", application.Production)
	app.Environments[0].AutoDeploy = true
	created, err := apps.CreateApplication(ctx, app, connID, repo42)
	if err != nil {
		t.Fatal(err)
	}
	repo := NewWebhooks(testPool)

	target, err := repo.GetTarget(ctx, created.ID)
	if err != nil || target.Provider != git.GitHub || target.RepositoryExternalID != "42" || target.EncryptedSecret != nil ||
		len(target.Environments) != 1 || !target.Environments[0].AutoDeploy {
		t.Fatalf("target = %+v, %v", target, err)
	}
	if _, err := repo.GetTarget(ctx, uuid.New()); !errors.Is(err, application.ErrNotFound) {
		t.Fatalf("unknown = %v", err)
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := repo.SetSecret(ctx, created.ID, []byte("ct"), now); err != nil {
		t.Fatal(err)
	}
	target, _ = repo.GetTarget(ctx, created.ID)
	if string(target.EncryptedSecret) != "ct" || !target.SecretUpdatedAt.Equal(now) {
		t.Fatalf("secret = %+v", target)
	}
	if err := repo.SetSecret(ctx, uuid.New(), []byte("ct"), now); !errors.Is(err, application.ErrNotFound) {
		t.Fatalf("unknown application = %v", err)
	}

	d := webhook.Delivery{ApplicationID: created.ID, Provider: git.GitHub, DeliveryID: "abc-1", Event: "push", Ref: "main",
		CommitSHA: "deadbeef", Status: webhook.StatusAccepted, Environments: []string{"production"}, ReceivedAt: now}
	first, isNew, err := repo.RecordDelivery(ctx, d)
	if err != nil || !isNew || first.ID == uuid.Nil || first.Environments[0] != "production" {
		t.Fatalf("first = %+v, %v, %v", first, isNew, err)
	}
	again, isNew, err := repo.RecordDelivery(ctx, d)
	if err != nil || isNew || again.ID != first.ID {
		t.Fatalf("duplicate = %+v, %v, %v", again, isNew, err)
	}
	// The same provider ID for GitLab is a different delivery.
	d.Provider = git.GitLab
	if _, isNew, _ := repo.RecordDelivery(ctx, d); !isNew {
		t.Fatal("delivery IDs are unique per provider")
	}

	if ok, err := repo.MarkProcessed(ctx, first.ID, now); err != nil || !ok {
		t.Fatalf("MarkProcessed = %v, %v", ok, err)
	}
	if ok, _ := repo.MarkProcessed(ctx, first.ID, now); ok {
		t.Fatal("processing is recorded once")
	}
	got, err := repo.GetDelivery(ctx, first.ID)
	if err != nil || got.ProcessedAt == nil {
		t.Fatalf("GetDelivery = %+v, %v", got, err)
	}
	if _, err := repo.GetDelivery(ctx, uuid.New()); !errors.Is(err, webhook.ErrNotFound) {
		t.Fatalf("unknown delivery = %v", err)
	}
	list, err := repo.ListDeliveries(ctx, created.ID, 10)
	if err != nil || len(list) != 2 {
		t.Fatalf("ListDeliveries = %d, %v", len(list), err)
	}

	// Deleting the application deletes its deliveries.
	if err := apps.DeleteApplication(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := repo.ListDeliveries(ctx, created.ID, 10); len(list) != 0 {
		t.Fatal("deliveries must be deleted with their application")
	}
}
