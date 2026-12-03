// Package tasks is the Asynq delivery layer of the Worker: it maps task
// types to use cases, as httpapi maps routes. Payloads only carry
// identifiers (ADR-003).
package tasks

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"

	"deployops/internal/domain/route"
	"deployops/internal/infrastructure/queue"
	"deployops/internal/metrics"
	"deployops/internal/usecase/dnsproviders"
	"deployops/internal/usecase/pipeline"
)

// Task types.
const (
	TypeSessionPurge         = "session:purge"
	TypeGitVerifyConnections = "git:verify-connections"
	TypeDeploymentReconcile  = "deployment:reconcile"
	TypeRetention            = "retention:prune"
	TypeRoutingReconcile     = "routing:reconcile"
	TypeCertificatesRenew    = "certificates:renew"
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

// Deployments runs and maintains deployments.
type Deployments interface {
	Run(ctx context.Context, id uuid.UUID) error
	Reconcile(ctx context.Context) (pipeline.ReconcileReport, error)
	Prune(ctx context.Context) (pipeline.PruneReport, error)
}

// Routing projects domains onto Traefik (ADR-010).
type Routing interface {
	SyncEnvironment(ctx context.Context, t route.Target) error
	Reconcile(ctx context.Context) error
}

// Certificates issues and renews certificates (ADR-011).
type Certificates interface {
	Issue(ctx context.Context, domainID uuid.UUID) error
	RenewDue(ctx context.Context) (int, error)
}

// DNSRecords maintains managed DNS records (ADR-011).
type DNSRecords interface {
	SyncRecords(ctx context.Context, domainID uuid.UUID) error
	CleanupOrphans(ctx context.Context) (int, error)
}

// AuditPruner applies the audit log retention.
type AuditPruner interface {
	Prune(ctx context.Context) (int64, error)
}

// Dependencies are the use cases the Worker executes.
type Dependencies struct {
	Logger       *slog.Logger
	Sessions     SessionPurger
	Git          GitVerifier
	Webhooks     DeliveryProcessor
	Deployments  Deployments
	Routing      Routing
	Certificates Certificates
	DNS          DNSRecords
	Audit        AuditPruner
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
	mux.HandleFunc(queue.TypeDeploymentRun, func(ctx context.Context, t *asynq.Task) error {
		id, err := queue.TaskUUID(t)
		if err != nil {
			return err
		}
		return deps.Deployments.Run(ctx, id)
	})
	mux.HandleFunc(TypeDeploymentReconcile, func(ctx context.Context, _ *asynq.Task) error {
		_, err := deps.Deployments.Reconcile(ctx)
		return err
	})
	mux.HandleFunc(TypeRetention, func(ctx context.Context, _ *asynq.Task) error {
		_, err := deps.Deployments.Prune(ctx)
		if deps.Audit != nil {
			n, aerr := deps.Audit.Prune(ctx)
			deps.Logger.InfoContext(ctx, "audit log retention applied", "deleted", n)
			err = errors.Join(err, aerr)
		}
		return err
	})
	mux.HandleFunc(queue.TypeRoutingSync, func(ctx context.Context, t *asynq.Task) error {
		target, err := queue.RoutingTarget(t)
		if err != nil {
			return err
		}
		return deps.Routing.SyncEnvironment(ctx, target)
	})
	mux.HandleFunc(TypeRoutingReconcile, func(ctx context.Context, _ *asynq.Task) error {
		return deps.Routing.Reconcile(ctx)
	})
	mux.HandleFunc(queue.TypeCertificateIssue, func(ctx context.Context, t *asynq.Task) error {
		id, err := queue.TaskUUID(t)
		if err != nil {
			return err
		}
		// Failures are recorded with their own back-off (ADR-011): no
		// Asynq retry, the error is only logged.
		if err := deps.Certificates.Issue(ctx, id); err != nil {
			deps.Logger.WarnContext(ctx, "certificate not issued", "domain_id", id, "error", err)
		}
		return nil
	})
	mux.HandleFunc(TypeCertificatesRenew, func(ctx context.Context, _ *asynq.Task) error {
		n, err := deps.Certificates.RenewDue(ctx)
		if n > 0 {
			deps.Logger.InfoContext(ctx, "certificate issuances queued", "count", n)
		}
		return err
	})
	mux.HandleFunc(queue.TypeDNSRecords, func(ctx context.Context, t *asynq.Task) error {
		id, err := queue.TaskUUID(t)
		if err != nil {
			return err
		}
		if err := deps.DNS.SyncRecords(ctx, id); err != nil {
			if errors.Is(err, dnsproviders.ErrPermanent) {
				return fmt.Errorf("%w: %w", asynq.SkipRetry, err)
			}
			return err
		}
		return nil
	})
	mux.HandleFunc(queue.TypeDNSCleanup, func(ctx context.Context, _ *asynq.Task) error {
		n, err := deps.DNS.CleanupOrphans(ctx)
		if n > 0 {
			deps.Logger.InfoContext(ctx, "orphan dns records deleted", "count", n)
		}
		return err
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
	}, {
		// Lost tasks and crashed Workers (ADR-009, §26.8).
		Cron: "@every 2m",
		Task: asynq.NewTask(TypeDeploymentReconcile, nil),
		Opts: []asynq.Option{
			asynq.Queue(queue.QueueCritical),
			asynq.MaxRetry(0),
			asynq.Timeout(time.Minute),
			asynq.Unique(90 * time.Second),
		},
	}, {
		Cron: "43 4 * * *",
		Task: asynq.NewTask(TypeRetention, nil),
		Opts: []asynq.Option{
			asynq.Queue(queue.QueueLow),
			asynq.MaxRetry(2),
			asynq.Timeout(30 * time.Minute),
			asynq.Unique(23 * time.Hour),
		},
	}, {
		// Traefik files, certificate files and network attachments are
		// rebuilt from the database (ADR-010).
		Cron: "@every 10m",
		Task: asynq.NewTask(TypeRoutingReconcile, nil),
		Opts: []asynq.Option{
			asynq.Queue(queue.QueueCritical),
			asynq.MaxRetry(0),
			asynq.Timeout(5 * time.Minute),
			asynq.Unique(9 * time.Minute),
		},
	}, {
		// Missing, expiring and failed certificates (ADR-011).
		Cron: "@every 1h",
		Task: asynq.NewTask(TypeCertificatesRenew, nil),
		Opts: []asynq.Option{
			asynq.Queue(queue.QueueLow),
			asynq.MaxRetry(2),
			asynq.Timeout(5 * time.Minute),
			asynq.Unique(50 * time.Minute),
		},
	}, {
		Cron: "@every 1h",
		Task: asynq.NewTask(queue.TypeDNSCleanup, nil),
		Opts: []asynq.Option{
			asynq.Queue(queue.QueueLow),
			asynq.MaxRetry(2),
			asynq.Timeout(5 * time.Minute),
			asynq.Unique(50 * time.Minute),
		},
	}}
}

// Instrument records the duration and outcome of every task (§17).
func Instrument(reg *metrics.Registry) asynq.MiddlewareFunc {
	processed := reg.Counter("deployops_tasks_processed_total", "Worker tasks by type and result.")
	duration := reg.Histogram("deployops_task_duration_seconds", "Worker task duration by type.", metrics.DefaultBuckets)
	return func(next asynq.Handler) asynq.Handler {
		return asynq.HandlerFunc(func(ctx context.Context, t *asynq.Task) error {
			start := time.Now()
			err := next.ProcessTask(ctx, t)
			result := "success"
			if err != nil {
				result = "failure"
			}
			processed.Inc(metrics.Labels("type", t.Type(), "result", result))
			duration.Observe(metrics.Labels("type", t.Type()), time.Since(start).Seconds())
			return err
		})
	}
}
