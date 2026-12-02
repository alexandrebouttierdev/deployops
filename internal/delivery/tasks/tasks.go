// Package tasks is the Asynq delivery layer of the Worker: it maps task
// types to use cases, as httpapi maps routes. Payloads only carry
// identifiers (ADR-003).
package tasks

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"

	"deployops/internal/infrastructure/queue"
)

// Task types.
const (
	TypeSessionPurge         = "session:purge"
	TypeGitVerifyConnections = "git:verify-connections"
)

// SessionPurger deletes ended sessions.
type SessionPurger interface {
	PurgeSessions(ctx context.Context) (int64, error)
}

// GitVerifier re-checks every Git connection.
type GitVerifier interface {
	VerifyAll(ctx context.Context) (invalid int, err error)
}

// DeliveryProcessor handles a recorded webhook delivery.
type DeliveryProcessor interface {
	Process(ctx context.Context, id uuid.UUID) error
}

// Dependencies are the use cases the Worker executes.
type Dependencies struct {
	Logger   *slog.Logger
	Sessions SessionPurger
	Git      GitVerifier
	Webhooks DeliveryProcessor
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
	mux.HandleFunc(TypeGitVerifyConnections, func(ctx context.Context, _ *asynq.Task) error {
		invalid, err := deps.Git.VerifyAll(ctx)
		deps.Logger.InfoContext(ctx, "git connections verified", "invalid", invalid)
		if err != nil {
			// Provider outages: retried later, other connections were checked.
			return fmt.Errorf("verify git connections: %w", err)
		}
		return nil
	})
	mux.HandleFunc(queue.TypeWebhookDelivery, func(ctx context.Context, t *asynq.Task) error {
		id, err := queue.DeliveryID(t)
		if err != nil {
			return err
		}
		return deps.Webhooks.Process(ctx, id)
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
	}, {
		// Daily, at a minute unlikely to collide with other schedules.
		Cron: "17 3 * * *",
		Task: asynq.NewTask(TypeGitVerifyConnections, nil),
		Opts: []asynq.Option{
			asynq.Queue(queue.QueueLow),
			asynq.MaxRetry(3),
			asynq.Timeout(10 * time.Minute),
			asynq.Unique(23 * time.Hour),
		},
	}}
}
