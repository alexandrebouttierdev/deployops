//go:build integration

package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/audit"
)

func TestAuditLog(t *testing.T) {
	ctx, q := setup(t)
	u := createUser(t, ctx, q, "auditor@example.com")
	repo := NewAudit(testPool)
	now := time.Now().UTC().Truncate(time.Microsecond)
	app := uuid.NewString()
	entries := []audit.Entry{
		{OccurredAt: now.Add(-48 * time.Hour), ActorEmail: "x@example.com", Action: "auth.login", ResourceType: "session", Outcome: audit.Denied, StatusCode: 401, ClientIP: "203.0.113.7"},
		{OccurredAt: now.Add(-time.Minute), ActorID: u.ID, ActorEmail: u.Email, Action: "application.create", ResourceType: "application", ResourceID: app, Outcome: audit.Success, StatusCode: 201, RequestID: "r1"},
		{OccurredAt: now, ActorID: u.ID, ActorEmail: u.Email, Action: "variable.set", ResourceType: "application", ResourceID: app, Outcome: audit.Success, StatusCode: 200,
			Details: map[string]string{"environment": "production", "key": "DB_PASSWORD"}},
	}
	for _, e := range entries {
		if err := repo.Record(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	all, err := repo.List(ctx, audit.Filter{Page: 1, PerPage: 2})
	if err != nil || all.Total != 3 || len(all.Items) != 2 || all.Items[0].Action != "variable.set" || all.Items[0].Details["key"] != "DB_PASSWORD" {
		t.Fatalf("%+v %v", all, err)
	}
	if l, _ := repo.List(ctx, audit.Filter{ActorID: u.ID, Page: 1, PerPage: 10}); l.Total != 2 {
		t.Fatalf("actor filter %d", l.Total)
	}
	if l, _ := repo.List(ctx, audit.Filter{Action: "auth", Page: 1, PerPage: 10}); l.Total != 1 || l.Items[0].ActorID != uuid.Nil || l.Items[0].ClientIP != "203.0.113.7" {
		t.Fatalf("action prefix filter %+v", l)
	}
	if l, _ := repo.List(ctx, audit.Filter{ResourceType: "application", ResourceID: app, Page: 1, PerPage: 10}); l.Total != 2 {
		t.Fatalf("resource filter %d", l.Total)
	}
	n, err := repo.DeleteBefore(context.Background(), now.Add(-24*time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("prune %d %v", n, err)
	}
	// The actor's email stays readable after the user is deleted.
	if _, err := testPool.Exec(ctx, "DELETE FROM users WHERE id = $1", u.ID); err != nil {
		t.Fatal(err)
	}
	if l, _ := repo.List(ctx, audit.Filter{Page: 1, PerPage: 10}); l.Total != 2 || l.Items[0].ActorID != uuid.Nil || l.Items[0].ActorEmail != u.Email {
		t.Fatalf("after user deletion %+v", l.Items)
	}
}
