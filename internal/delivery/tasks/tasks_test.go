package tasks

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/hibiken/asynq"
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
