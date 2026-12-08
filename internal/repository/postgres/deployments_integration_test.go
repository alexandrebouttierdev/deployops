//go:build integration

package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"deployops/internal/domain/application"
	"deployops/internal/domain/deployment"
	"deployops/internal/domain/git"
	"deployops/internal/domain/webhook"
)

func deploymentFixture(t *testing.T) (context.Context, *Deployments, application.Application) {
	t.Helper()
	ctx, apps, _, connID := appFixture(t)
	app, err := apps.CreateApplication(ctx, newApp("deploy-me", application.Production, application.Staging), connID, repo42)
	if err != nil {
		t.Fatal(err)
	}
	return ctx, NewDeployments(testPool), app
}

func newDeployment(app application.Application, env application.Environment, trigger deployment.Trigger) deployment.Deployment {
	now := time.Now().UTC().Truncate(time.Microsecond)
	return deployment.Deployment{
		ID: uuid.New(), ApplicationID: app.ID, Environment: env, Trigger: trigger, Branch: "main",
		CommitSHA: "6dcb09b5b57875f334f61aebed695e2e4193db5e", Config: deployment.ConfigOf(app),
		Steps: deployment.PlannedSteps(trigger), QueuedAt: now,
	}
}

func digest(n int) string { return fmt.Sprintf("sha256:%064x", n) }

func TestDeploymentLifecycle(t *testing.T) {
	ctx, repo, app := deploymentFixture(t)
	d, err := repo.Create(ctx, newDeployment(app, application.Production, deployment.TriggerManual))
	if err != nil {
		t.Fatal(err)
	}
	if d.Status != deployment.Queued || len(d.Steps) != 6 || d.Steps[0].Name != deployment.StepPrepare || d.Config.ContainerPort != 8080 {
		t.Fatalf("created = %+v", d)
	}

	now := time.Now().UTC()
	if err := repo.Transition(ctx, d.ID, deployment.Queued, deployment.Preparing, "", now); err != nil {
		t.Fatal(err)
	}
	if err := repo.Transition(ctx, d.ID, deployment.Queued, deployment.Preparing, "", now); !errors.Is(err, deployment.ErrStaleStatus) {
		t.Fatalf("stale transition = %v", err)
	}
	if err := repo.Transition(ctx, d.ID, deployment.Preparing, deployment.Succeeded, "", now); !errors.Is(err, deployment.ErrInvalidTransition) {
		t.Fatalf("invalid transition = %v", err)
	}
	if err := repo.UpdateStep(ctx, d.ID, deployment.StepPrepare, deployment.StepRunning, "", now); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdateStep(ctx, d.ID, deployment.StepPrepare, deployment.StepFailed, "Dépôt inaccessible.", now); err != nil {
		t.Fatal(err)
	}
	if err := repo.Transition(ctx, d.ID, deployment.Preparing, deployment.Failed, "Dépôt inaccessible.", now); err != nil {
		t.Fatal(err)
	}
	if err := repo.CloseOpenSteps(ctx, d.ID, deployment.StepSkipped, now); err != nil {
		t.Fatal(err)
	}

	got, _ := repo.Get(ctx, d.ID)
	if got.Status != deployment.Failed || got.StartedAt == nil || got.FinishedAt == nil || got.ErrorSummary != "Dépôt inaccessible." {
		t.Fatalf("failed deployment = %+v", got)
	}
	if got.Steps[0].Status != deployment.StepFailed || got.Steps[0].StartedAt == nil || got.Steps[0].EndedAt == nil {
		t.Fatalf("prepare step = %+v", got.Steps[0])
	}
	for _, s := range got.Steps[1:] {
		if s.Status != deployment.StepSkipped {
			t.Fatalf("remaining steps must be skipped: %+v", s)
		}
	}
	if _, err := repo.Get(ctx, uuid.New()); !errors.Is(err, deployment.ErrNotFound) {
		t.Fatalf("unknown = %v", err)
	}
}

func TestDeploymentPerDeliveryIsUnique(t *testing.T) {
	ctx, repo, app := deploymentFixture(t)
	hooks := NewWebhooks(testPool)
	delivery, _, err := hooks.RecordDelivery(ctx, webhook.Delivery{
		ApplicationID: app.ID, Provider: git.GitHub, DeliveryID: "d-1", Event: "push", Status: webhook.StatusAccepted,
		Environments: []string{"production", "staging"}, ReceivedAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, env := range []application.Environment{application.Production, application.Staging} {
		d := newDeployment(app, env, deployment.TriggerWebhook)
		d.WebhookDeliveryID = delivery.ID
		if _, err := repo.Create(ctx, d); err != nil {
			t.Fatalf("%s: %v", env, err)
		}
	}
	again := newDeployment(app, application.Production, deployment.TriggerWebhook)
	again.WebhookDeliveryID = delivery.ID
	if _, err := repo.Create(ctx, again); !errors.Is(err, deployment.ErrAlreadyCreated) {
		t.Fatalf("second deployment for the delivery = %v", err)
	}
	if _, err := repo.Create(ctx, newDeployment(app, application.Development, deployment.TriggerManual)); !errors.Is(err, application.ErrEnvironmentNotFound) {
		t.Fatalf("unconfigured environment = %v", err)
	}
}

func TestDeploymentHistoryAndReconciliationQueries(t *testing.T) {
	ctx, repo, app := deploymentFixture(t)
	var ids []uuid.UUID
	for i := range 3 {
		d := newDeployment(app, application.Production, deployment.TriggerManual)
		d.QueuedAt = time.Now().UTC().Add(time.Duration(i) * time.Second)
		created, err := repo.Create(ctx, d)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, created.ID)
	}
	if _, err := repo.Create(ctx, newDeployment(app, application.Staging, deployment.TriggerManual)); err != nil {
		t.Fatal(err)
	}

	page, err := repo.List(ctx, deployment.Filter{ApplicationID: app.ID, Environment: application.Production, Page: 1, PerPage: 2})
	if err != nil || page.Total != 3 || len(page.Items) != 2 || page.Items[0].ID != ids[2] || len(page.Items[0].Steps) != 6 {
		t.Fatalf("history = %+v, %v", page, err)
	}
	all, _ := repo.List(ctx, deployment.Filter{ApplicationID: app.ID, Page: 1, PerPage: 10})
	if all.Total != 4 {
		t.Fatalf("all environments = %d", all.Total)
	}
	recent, err := repo.ListRecent(ctx, deployment.Filter{Environment: application.Production, Page: 1, PerPage: 2})
	if err != nil || recent.Total != 3 || len(recent.Items) != 2 || recent.Items[0].ID != ids[2] ||
		recent.Items[0].ApplicationName != app.Name || recent.Items[0].ApplicationSlug != app.Slug || len(recent.Items[0].Steps) != 6 {
		t.Fatalf("recent = %+v, %v", recent, err)
	}
	if everything, _ := repo.ListRecent(ctx, deployment.Filter{Page: 1, PerPage: 10}); everything.Total != 4 || len(everything.Items) != 4 {
		t.Fatalf("recent, all environments = %+v", everything)
	}

	queued, err := repo.ListQueuedBefore(ctx, time.Now().Add(time.Hour))
	if err != nil || len(queued) != 4 {
		t.Fatalf("queued = %v, %v", queued, err)
	}
	_ = repo.Transition(ctx, ids[0], deployment.Queued, deployment.Preparing, "", time.Now().Add(-time.Hour))
	stale, err := repo.ListStaleActive(ctx, time.Now().Add(-30*time.Minute))
	if err != nil || stale[ids[0]] != deployment.Preparing || len(stale) != 1 {
		t.Fatalf("stale = %v, %v", stale, err)
	}

	st, err := repo.RequestCancel(ctx, ids[1], time.Now())
	if err != nil || st != deployment.Queued {
		t.Fatalf("RequestCancel = %s, %v", st, err)
	}
	got, _ := repo.Get(ctx, ids[1])
	if got.CancelRequestedAt == nil {
		t.Fatal("cancel request must be recorded")
	}
}

func TestLastSucceededAndRetention(t *testing.T) {
	ctx, repo, app := deploymentFixture(t)
	succeed := func(n int) uuid.UUID {
		d, err := repo.Create(ctx, newDeployment(app, application.Production, deployment.TriggerManual))
		if err != nil {
			t.Fatal(err)
		}
		at := time.Now().UTC().Add(time.Duration(n) * time.Minute)
		for _, step := range [][2]deployment.Status{
			{deployment.Queued, deployment.Preparing}, {deployment.Preparing, deployment.Building}, {deployment.Building, deployment.Scanning},
			{deployment.Scanning, deployment.Deploying}, {deployment.Deploying, deployment.Verifying}, {deployment.Verifying, deployment.Succeeded},
		} {
			if err := repo.Transition(ctx, d.ID, step[0], step[1], "", at); err != nil {
				t.Fatal(err)
			}
		}
		if err := repo.SetImage(ctx, d.ID, "deployops/deploy-me:x", digest(n), at); err != nil {
			t.Fatal(err)
		}
		return d.ID
	}
	var last uuid.UUID
	for n := 1; n <= 4; n++ {
		last = succeed(n)
	}
	d, err := repo.LastSucceeded(ctx, app.ID, application.Production)
	if err != nil || d.ID != last || d.ImageDigest != digest(4) {
		t.Fatalf("LastSucceeded = %+v, %v", d, err)
	}
	if _, err := repo.LastSucceeded(ctx, app.ID, application.Staging); !errors.Is(err, deployment.ErrNotFound) {
		t.Fatalf("no success yet = %v", err)
	}
	// A deployment in progress keeps its freshly built image.
	inProgress, _ := repo.Create(ctx, newDeployment(app, application.Staging, deployment.TriggerManual))
	_ = repo.Transition(ctx, inProgress.ID, deployment.Queued, deployment.Preparing, "", time.Now())
	_ = repo.SetImage(ctx, inProgress.ID, "deployops/deploy-me:y", digest(99), time.Now())

	kept, err := repo.RetainedDigests(ctx, 2)
	if err != nil || len(kept) != 3 || !kept[digest(4)] || !kept[digest(3)] || !kept[digest(99)] || kept[digest(1)] {
		t.Fatalf("retained = %v, %v", kept, err)
	}
}

func TestDeploymentLogs(t *testing.T) {
	ctx, repo, app := deploymentFixture(t)
	d, _ := repo.Create(ctx, newDeployment(app, application.Production, deployment.TriggerManual))
	now := time.Now().UTC()
	var lines []deployment.LogLine
	for i := 1; i <= 5; i++ {
		lines = append(lines, deployment.LogLine{Seq: int64(i), Step: deployment.StepBuild, Stream: "stdout", Line: fmt.Sprintf("line %d", i), CreatedAt: now})
	}
	if err := repo.AppendLogs(ctx, d.ID, lines); err != nil {
		t.Fatal(err)
	}
	if n, _ := repo.NextLogSeq(ctx, d.ID); n != 5 {
		t.Fatalf("NextLogSeq = %d", n)
	}
	got, err := repo.ListLogs(ctx, d.ID, 2, 2)
	if err != nil || len(got) != 2 || got[0].Line != "line 3" || got[1].Seq != 4 {
		t.Fatalf("ListLogs = %+v, %v", got, err)
	}
	if n, err := repo.DeleteLogsBefore(ctx, now.Add(time.Second)); err != nil || n != 5 {
		t.Fatalf("DeleteLogsBefore = %d, %v", n, err)
	}
}

// TestLockSerializesDeployments checks that a second pipeline waits for
// the first one on the same environment, but not on another one.
func TestLockSerializesDeployments(t *testing.T) {
	ctx, repo, app := deploymentFixture(t)
	unlock, err := repo.Lock(ctx, app.ID, application.Production)
	if err != nil {
		t.Fatal(err)
	}

	other, err := repo.Lock(ctx, app.ID, application.Staging)
	if err != nil {
		t.Fatalf("another environment must not wait: %v", err)
	}
	other()

	var acquired atomic.Bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		u, err := repo.Lock(ctx, app.ID, application.Production)
		if err != nil {
			t.Error(err)
			return
		}
		acquired.Store(true)
		u()
	}()
	time.Sleep(200 * time.Millisecond)
	if acquired.Load() {
		t.Fatal("the second lock must wait")
	}
	unlock()
	<-done
	if !acquired.Load() {
		t.Fatal("the second lock must be granted after release")
	}

	// A cancelled wait returns an error and leaks nothing.
	unlock2, _ := repo.Lock(ctx, app.ID, application.Production)
	cctx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if _, err := repo.Lock(cctx, app.ID, application.Production); err == nil || !strings.Contains(err.Error(), "lock") {
		t.Fatalf("cancelled wait = %v", err)
	}
	unlock2()
}

func TestDeploymentLocksLeaveQueryConnectionsAvailable(t *testing.T) {
	ctx, _, app := deploymentFixture(t)
	cfg := testPool.Config()
	cfg.MaxConns = 1
	queryPool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer queryPool.Close()
	cfg = testPool.Config()
	cfg.MaxConns = 3
	lockPool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer lockPool.Close()

	repo := NewDeployments(queryPool).WithLockPool(lockPool)
	production, err := repo.Lock(ctx, app.ID, application.Production)
	if err != nil {
		t.Fatal(err)
	}
	defer production()
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	staging, err := repo.Lock(probeCtx, app.ID, application.Staging)
	if err != nil {
		t.Fatalf("lock an independent target: %v", err)
	}
	defer staging()
	waitCtx, stopWaiting := context.WithCancel(ctx)
	waiting := make(chan error, 1)
	go func() {
		unlock, err := repo.Lock(waitCtx, app.ID, application.Production)
		if err == nil {
			unlock()
		}
		waiting <- err
	}()
	defer func() {
		stopWaiting()
		if err := <-waiting; !errors.Is(err, context.Canceled) {
			t.Errorf("same-target waiter returned %v, want cancellation", err)
		}
	}()
	if _, err := repo.ListQueuedBefore(probeCtx, time.Now()); err != nil {
		t.Fatalf("query pool must remain available: %v", err)
	}
}
