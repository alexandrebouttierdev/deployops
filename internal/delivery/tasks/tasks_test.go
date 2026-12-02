package tasks

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"

	"deployops/internal/infrastructure/queue"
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
	mux := NewMux(Dependencies{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Sessions: &purger{}, Git: verifier{}})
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
