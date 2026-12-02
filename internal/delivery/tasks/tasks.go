// Package tasks is the Asynq delivery layer of the Worker: it maps task
// types to use cases, as httpapi maps routes. Payloads only carry
// identifiers (ADR-003).
package tasks

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/hibiken/asynq"

	"deployops/internal/infrastructure/queue"
)

// Task types.
const (
	TypeSessionPurge = "session:purge"
)

// SessionPurger deletes ended sessions.
type SessionPurger interface {
	PurgeSessions(ctx context.Context) (int64, error)
}

// Dependencies are the use cases the Worker executes.
type Dependencies struct {
	Logger   *slog.Logger
	Sessions SessionPurger
}

// NewMux registers the task handlers.
func NewMux(deps Dependencies) *asynq.ServeMux {
	mux := asynq.NewServeMux()
	mux.HandleFunc(TypeSessionPurge, func(ctx context.Context, _ *asynq.Task) error {
		n, err := deps.Sessions.PurgeSessions(ctx)
		if err != nil {
			return fmt.Errorf("purge sessions: %w", err)
		}
		deps.Logger.InfoContext(ctx, "sessions purged", "deleted", n)
		return nil
	})
	return mux
}

// Periodic lists the tasks enqueued on a schedule by the Worker. The purge
// is idempotent; Unique avoids piling up runs if the Worker was down.
func Periodic() []queue.Periodic {
	return []queue.Periodic{{
		Cron: "@every 1h",
		Task: asynq.NewTask(TypeSessionPurge, nil),
		Opts: []asynq.Option{
			asynq.Queue(queue.QueueLow),
			asynq.MaxRetry(3),
			asynq.Timeout(time.Minute),
			asynq.Unique(50 * time.Minute),
		},
	}}
}
