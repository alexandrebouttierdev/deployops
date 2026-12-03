package tasks

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"

	"deployops/internal/domain/notification"
	"deployops/internal/infrastructure/queue"
	"deployops/internal/metrics"
	"deployops/internal/usecase/notifications"
	"deployops/internal/usecase/pipeline"
)

type purger struct {
	calls int
	err   error
}

func (p *purger) PurgeSessions(context.Context) (int64, error) {
	p.calls++
	return 3, p.err
}

func TestSessionPurgeHandler(t *testing.T) {
	p := &purger{}
	mux := NewMux(Dependencies{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Sessions: p})

	task := asynq.NewTask(TypeSessionPurge, nil)
	if err := mux.ProcessTask(context.Background(), task); err != nil || p.calls != 1 {
		t.Fatalf("ProcessTask = %v, calls %d", err, p.calls)
	}

	// Replaying the task is harmless (idempotent purge).
	if err := mux.ProcessTask(context.Background(), task); err != nil || p.calls != 2 {
		t.Fatalf("replay = %v, calls %d", err, p.calls)
	}

	p.err = errors.New("db down")
	if err := mux.ProcessTask(context.Background(), task); err == nil {
		t.Fatal("a failed purge must be reported so that Asynq retries it")
	}
}

type verifier struct{ err error }

func (v verifier) VerifyAll(context.Context) (int, error) { return 1, v.err }

func TestGitVerifyHandler(t *testing.T) {
	mux := NewMux(Dependencies{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Git: verifier{}})
	if err := mux.ProcessTask(context.Background(), asynq.NewTask(TypeGitVerifyConnections, nil)); err != nil {
		t.Fatal(err)
	}
	mux = NewMux(Dependencies{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Git: verifier{err: errors.New("gitlab down")}})
	if err := mux.ProcessTask(context.Background(), asynq.NewTask(TypeGitVerifyConnections, nil)); err == nil {
		t.Fatal("failures must be reported for retry")
	}
}

func TestPeriodicTasksAreRegisteredTypes(t *testing.T) {
	mux := NewMux(Dependencies{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Sessions: &purger{}, Git: verifier{}, Deployments: &deployments{}})
	for _, p := range Periodic() {
		if h, pattern := mux.Handler(p.Task); pattern == "" || h == nil {
			t.Errorf("periodic task %q has no handler", p.Task.Type())
		}
	}
}

type processor struct{ got uuid.UUID }

func (p *processor) Process(_ context.Context, id uuid.UUID) error {
	p.got = id
	return nil
}

func TestWebhookDeliveryHandler(t *testing.T) {
	p := &processor{}
	mux := NewMux(Dependencies{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Webhooks: p})
	id := uuid.New()
	if err := mux.ProcessTask(context.Background(), asynq.NewTask(queue.TypeWebhookDelivery, []byte(id.String()))); err != nil || p.got != id {
		t.Fatalf("ProcessTask = %v, got %s", err, p.got)
	}
	err := mux.ProcessTask(context.Background(), asynq.NewTask(queue.TypeWebhookDelivery, []byte("garbage")))
	if !errors.Is(err, asynq.SkipRetry) {
		t.Fatalf("invalid payload = %v, want SkipRetry", err)
	}
}

type deployments struct{ ran []uuid.UUID }

func (d *deployments) Run(_ context.Context, id uuid.UUID) error {
	d.ran = append(d.ran, id)
	return nil
}
func (d *deployments) Reconcile(context.Context) (pipeline.ReconcileReport, error) {
	return pipeline.ReconcileReport{}, nil
}
func (d *deployments) Prune(context.Context) (pipeline.PruneReport, error) {
	return pipeline.PruneReport{}, nil
}

func TestDeploymentRunHandler(t *testing.T) {
	d := &deployments{}
	mux := NewMux(Dependencies{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Deployments: d})
	id := uuid.New()
	if err := mux.ProcessTask(context.Background(), asynq.NewTask(queue.TypeDeploymentRun, []byte(id.String()))); err != nil || len(d.ran) != 1 || d.ran[0] != id {
		t.Fatalf("run = %v, %v", err, d.ran)
	}
}

func TestInstrument(t *testing.T) {
	reg := metrics.NewRegistry()
	h := Instrument(reg)(asynq.HandlerFunc(func(_ context.Context, t *asynq.Task) error {
		if string(t.Payload()) == "fail" {
			return errors.New("boom")
		}
		return nil
	}))
	_ = h.ProcessTask(context.Background(), asynq.NewTask("deployment:run", nil))
	_ = h.ProcessTask(context.Background(), asynq.NewTask("deployment:run", []byte("fail")))
	var b strings.Builder
	_ = reg.Write(&b)
	for _, want := range []string{
		`deployops_tasks_processed_total{type="deployment:run",result="success"} 1`,
		`deployops_tasks_processed_total{type="deployment:run",result="failure"} 1`,
		`deployops_task_duration_seconds_count{type="deployment:run"} 2`,
	} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("missing %q in:\n%s", want, b.String())
		}
	}
}

type recordingNotifier struct{ events []notification.Event }

func (r *recordingNotifier) Publish(_ context.Context, e notification.Event) {
	r.events = append(r.events, e)
}

type notifier struct {
	final  []bool
	err    error
	pruned bool
}

func (n *notifier) Deliver(_ context.Context, _ uuid.UUID, final bool) error {
	n.final = append(n.final, final)
	return n.err
}
func (n *notifier) Reconcile(context.Context) (int, error) { return 0, nil }
func (n *notifier) Prune(context.Context) (int64, error) {
	n.pruned = true
	return 0, nil
}

func TestNotificationSendHandler(t *testing.T) {
	n := &notifier{}
	mux := NewMux(Dependencies{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Notifications: n})
	task := asynq.NewTask(queue.TypeNotificationSend, []byte(uuid.NewString()))
	if err := mux.ProcessTask(context.Background(), task); err != nil || len(n.final) != 1 {
		t.Fatalf("deliver: %v", err)
	}
	n.err = fmt.Errorf("%w: 404", notifications.ErrPermanent)
	if err := mux.ProcessTask(context.Background(), task); !errors.Is(err, asynq.SkipRetry) {
		t.Fatalf("permanent failures are not retried: %v", err)
	}
	n.err = errors.New("timeout")
	if err := mux.ProcessTask(context.Background(), task); err == nil || errors.Is(err, asynq.SkipRetry) {
		t.Fatalf("transient failures are retried: %v", err)
	}
	if err := mux.ProcessTask(context.Background(), asynq.NewTask(queue.TypeNotificationSend, []byte("x"))); !errors.Is(err, asynq.SkipRetry) {
		t.Fatalf("bad payload: %v", err)
	}
}

func TestNotifyFailures(t *testing.T) {
	rec := &recordingNotifier{}
	day := time.Date(2026, 12, 3, 4, 0, 0, 0, time.UTC)
	mw := NotifyFailures(rec, func() time.Time { return day })
	failing := mw(asynq.HandlerFunc(func(context.Context, *asynq.Task) error { return errors.New("token s3cret rejected") }))
	ok := mw(asynq.HandlerFunc(func(context.Context, *asynq.Task) error { return nil }))

	// Outside an Asynq server there is no retry left: the failure is final.
	if err := failing.ProcessTask(context.Background(), asynq.NewTask(TypeGitVerifyConnections, nil)); err == nil {
		t.Fatal("the error is returned")
	}
	_ = ok.ProcessTask(context.Background(), asynq.NewTask(TypeGitVerifyConnections, nil))
	_ = failing.ProcessTask(context.Background(), asynq.NewTask(queue.TypeNotificationSend, nil)) // not scheduled
	if len(rec.events) != 1 {
		t.Fatalf("events %+v", rec.events)
	}
	e := rec.events[0]
	if e.Type != notification.TaskFailed || e.DedupKey != "task.failed:git:verify-connections:2026-12-03" ||
		!strings.Contains(e.Title, "connexions Git") || strings.Contains(e.Text, "s3cret") {
		t.Fatalf("event %+v", e)
	}
	for _, p := range Periodic() {
		if _, ok := taskLabels[p.Task.Type()]; !ok {
			t.Errorf("periodic task %s has no label", p.Task.Type())
		}
	}
}
