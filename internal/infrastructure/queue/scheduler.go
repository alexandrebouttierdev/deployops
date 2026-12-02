package queue

import (
	"log/slog"

	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"
)

// Periodic describes a task enqueued on a schedule.
type Periodic struct {
	// Cron is a cron expression or descriptor such as "@every 1h".
	Cron string
	Task *asynq.Task
	Opts []asynq.Option
}

// NewScheduler returns a scheduler sharing rdb that enqueues every periodic
// task. Schedules are evaluated in UTC.
func NewScheduler(rdb redis.UniversalClient, logger *slog.Logger, periodic ...Periodic) (*asynq.Scheduler, error) {
	s := asynq.NewSchedulerFromRedisClient(rdb, &asynq.SchedulerOpts{
		Logger:   slogAdapter{logger.With("component", "asynq-scheduler")},
		LogLevel: asynq.DebugLevel,
		PostEnqueueFunc: func(info *asynq.TaskInfo, err error) {
			switch {
			case err != nil:
				logger.Warn("periodic task not enqueued", "error", err)
			case info != nil:
				logger.Debug("periodic task enqueued", "task_type", info.Type, "task_id", info.ID)
			}
		},
	})
	for _, p := range periodic {
		if _, err := s.Register(p.Cron, p.Task, p.Opts...); err != nil {
			return nil, err
		}
	}
	return s, nil
}
