package queue

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"
)

// Queue names, processed with weighted priority (ADR-003).
const (
	QueueCritical = "critical"
	QueueDefault  = "default"
	QueueLow      = "low"
)

var queuePriorities = map[string]int{
	QueueCritical: 6,
	QueueDefault:  3,
	QueueLow:      1,
}

// ServerOptions configures the task server.
type ServerOptions struct {
	Concurrency     int
	ShutdownTimeout time.Duration
}

// NewServer returns an Asynq server sharing rdb. The caller remains
// responsible for closing rdb after the server has shut down.
func NewServer(rdb redis.UniversalClient, opts ServerOptions, logger *slog.Logger) *asynq.Server {
	return asynq.NewServerFromRedisClient(rdb, asynq.Config{
		Concurrency:     opts.Concurrency,
		Queues:          queuePriorities,
		ShutdownTimeout: opts.ShutdownTimeout,
		Logger:          slogAdapter{logger.With("component", "asynq")},
		// Let the slog handler apply the configured level.
		LogLevel: asynq.DebugLevel,
		ErrorHandler: asynq.ErrorHandlerFunc(func(ctx context.Context, task *asynq.Task, err error) {
			id, _ := asynq.GetTaskID(ctx)
			retried, _ := asynq.GetRetryCount(ctx)
			maxRetry, _ := asynq.GetMaxRetry(ctx)
			logger.ErrorContext(ctx, "task failed",
				"task_type", task.Type(),
				"task_id", id,
				"retry", retried,
				"max_retry", maxRetry,
				"error", err,
			)
		}),
		HealthCheckFunc: func(err error) {
			if err != nil {
				logger.Warn("task server cannot reach redis", "error", err)
			}
		},
	})
}

// slogAdapter implements asynq.Logger on top of slog.
type slogAdapter struct{ logger *slog.Logger }

func (a slogAdapter) Debug(args ...any) { a.logger.Debug(fmt.Sprint(args...)) }
func (a slogAdapter) Info(args ...any)  { a.logger.Info(fmt.Sprint(args...)) }
func (a slogAdapter) Warn(args ...any)  { a.logger.Warn(fmt.Sprint(args...)) }
func (a slogAdapter) Error(args ...any) { a.logger.Error(fmt.Sprint(args...)) }

// Fatal honors the asynq.Logger contract: log then exit with status 1.
func (a slogAdapter) Fatal(args ...any) {
	a.logger.Error(fmt.Sprint(args...), "fatal", true)
	os.Exit(1)
}
