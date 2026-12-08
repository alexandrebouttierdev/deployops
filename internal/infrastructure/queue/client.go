package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"

	"deployops/internal/domain/application"
	"deployops/internal/domain/route"
)

// Task types enqueued by the API and the Worker.
const (
	TypeWebhookDelivery = "webhook:delivery"
	TypeDeploymentRun   = "deployment:run"
	// Routing, records and certificates (ADR-010, ADR-011).
	TypeRoutingSync      = "routing:sync"
	TypeCertificateIssue = "certificate:issue"
	TypeDNSRecords       = "dns:records"
	TypeDNSCleanup       = "dns:cleanup"
	// Retirements stop Compose projects after an application or environment
	// is deleted. Retries cover a Docker outage; reconciliation requeues
	// tasks that were archived or lost.
	TypeRuntimeRetirement = "runtime:retire"
	// Notifications (ADR-013).
	TypeNotificationSend = "notification:send"
)

// NotificationMaxRetry is the number of retries of a notification.
const NotificationMaxRetry = 8

// DeploymentTimeout bounds one pipeline run (ADR-009).
const DeploymentTimeout = 45 * time.Minute

// Client enqueues and cancels tasks. Payloads carry identifiers only
// (ADR-003).
type Client struct {
	c *asynq.Client
	i *asynq.Inspector
}

// NewClient returns a client sharing rdb; closing it does not close rdb.
func NewClient(rdb redis.UniversalClient) *Client {
	return &Client{c: asynq.NewClientFromRedisClient(rdb), i: asynq.NewInspectorFromRedisClient(rdb)}
}

// Close releases the client.
func (c *Client) Close() error { return c.c.Close() }

func deploymentTaskID(id uuid.UUID) string { return TypeDeploymentRun + ":" + id.String() }

// EnqueueDeployment queues a pipeline run. Without automatic retry: a
// failure is final and visible (ADR-009). Queuing a pending run again is a
// no-op.
func (c *Client) EnqueueDeployment(ctx context.Context, id uuid.UUID) error {
	_, err := c.enqueueDeployment(ctx, id)
	return err
}

func (c *Client) enqueueDeployment(ctx context.Context, id uuid.UUID) (bool, error) {
	_, err := c.c.EnqueueContext(ctx, asynq.NewTask(TypeDeploymentRun, []byte(id.String())),
		asynq.TaskID(deploymentTaskID(id)),
		asynq.Queue(QueueDefault),
		asynq.MaxRetry(0),
		asynq.Timeout(DeploymentTimeout),
	)
	if errors.Is(err, asynq.ErrTaskIDConflict) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("enqueue deployment %s: %w", id, err)
	}
	return true, nil
}

// RequeueDeployment restores the task of a deployment that is still queued
// in PostgreSQL. Asynq moves archived tasks to pending atomically.
func (c *Client) RequeueDeployment(ctx context.Context, id uuid.UUID) (bool, error) {
	enqueued, err := c.enqueueDeployment(ctx, id)
	if enqueued || err != nil {
		return enqueued, err
	}
	taskID := deploymentTaskID(id)
	info, err := c.i.GetTaskInfo(QueueDefault, taskID)
	if errors.Is(err, asynq.ErrTaskNotFound) {
		return false, nil // the existing task finished
	}
	if err != nil {
		return false, fmt.Errorf("inspect deployment task %s: %w", id, err)
	}
	if info.State != asynq.TaskStateArchived {
		return false, nil
	}
	if err := c.i.RunTask(QueueDefault, taskID); err != nil {
		// Another reconciler may have moved the task after our inspection.
		current, checkErr := c.i.GetTaskInfo(QueueDefault, taskID)
		if errors.Is(checkErr, asynq.ErrTaskNotFound) || (checkErr == nil && current.State != asynq.TaskStateArchived) {
			return false, nil
		}
		return false, fmt.Errorf("restore archived deployment task %s: %w", id, err)
	}
	return true, nil
}

// CancelDeployment cancels the context of a running pipeline task.
func (c *Client) CancelDeployment(_ context.Context, id uuid.UUID) error {
	return c.i.CancelProcessing(deploymentTaskID(id))
}

// EnqueueDelivery queues the processing of a webhook delivery. The task ID
// is the delivery ID: queuing it again while pending is a no-op.
func (c *Client) EnqueueDelivery(ctx context.Context, id uuid.UUID) error {
	task := asynq.NewTask(TypeWebhookDelivery, []byte(id.String()))
	_, err := c.c.EnqueueContext(ctx, task,
		asynq.TaskID(TypeWebhookDelivery+":"+id.String()),
		asynq.Queue(QueueDefault),
		asynq.MaxRetry(10),
		asynq.Timeout(time.Minute),
	)
	if errors.Is(err, asynq.ErrTaskIDConflict) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("enqueue webhook delivery %s: %w", id, err)
	}
	return nil
}

// DeliveryID reads the delivery ID of a webhook delivery task.
func DeliveryID(t *asynq.Task) (uuid.UUID, error) { return TaskUUID(t) }

// TaskUUID reads the identifier carried by a task payload.
func TaskUUID(t *asynq.Task) (uuid.UUID, error) {
	id, err := uuid.ParseBytes(t.Payload())
	if err != nil {
		return uuid.Nil, fmt.Errorf("%w: invalid payload: %v", asynq.SkipRetry, err)
	}
	return id, nil
}

type targetPayload struct {
	ApplicationID uuid.UUID `json:"application_id"`
	Environment   string    `json:"environment"`
}

// EnqueueRoutingSync queues the projection of one environment onto
// Traefik. Projections are idempotent and read the current state, so no
// task ID: a change made while a sync runs gets its own sync.
func (c *Client) EnqueueRoutingSync(ctx context.Context, t route.Target) error {
	payload, err := json.Marshal(targetPayload{ApplicationID: t.ApplicationID, Environment: string(t.Environment)})
	if err != nil {
		return err
	}
	if _, err := c.c.EnqueueContext(ctx, asynq.NewTask(TypeRoutingSync, payload),
		asynq.Queue(QueueCritical), asynq.MaxRetry(5), asynq.Timeout(2*time.Minute)); err != nil {
		return fmt.Errorf("enqueue routing sync: %w", err)
	}
	return nil
}

// RoutingTarget reads the payload of a routing sync task.
func RoutingTarget(t *asynq.Task) (route.Target, error) {
	var p targetPayload
	if err := json.Unmarshal(t.Payload(), &p); err != nil || p.ApplicationID == uuid.Nil {
		return route.Target{}, fmt.Errorf("%w: invalid payload", asynq.SkipRetry)
	}
	env, err := application.ParseEnvironment(p.Environment)
	if err != nil {
		return route.Target{}, fmt.Errorf("%w: invalid environment", asynq.SkipRetry)
	}
	return route.Target{ApplicationID: p.ApplicationID, Environment: env}, nil
}

// EnqueueCertificate queues an issuance. One per domain at a time (task
// ID); the use case schedules retries itself (ADR-011), hence MaxRetry 0.
func (c *Client) EnqueueCertificate(ctx context.Context, domainID uuid.UUID) error {
	_, err := c.c.EnqueueContext(ctx, asynq.NewTask(TypeCertificateIssue, []byte(domainID.String())),
		asynq.TaskID(TypeCertificateIssue+":"+domainID.String()),
		asynq.Queue(QueueDefault), asynq.MaxRetry(0), asynq.Timeout(10*time.Minute))
	if err != nil && !errors.Is(err, asynq.ErrTaskIDConflict) {
		return fmt.Errorf("enqueue certificate %s: %w", domainID, err)
	}
	return nil
}

// EnqueueDNSRecords queues the reconciliation of the managed records of a
// domain.
func (c *Client) EnqueueDNSRecords(ctx context.Context, domainID uuid.UUID) error {
	if _, err := c.c.EnqueueContext(ctx, asynq.NewTask(TypeDNSRecords, []byte(domainID.String())),
		asynq.Queue(QueueDefault), asynq.MaxRetry(8), asynq.Timeout(2*time.Minute)); err != nil {
		return fmt.Errorf("enqueue dns records %s: %w", domainID, err)
	}
	return nil
}

// EnqueueDNSCleanup queues the deletion of orphan managed records.
func (c *Client) EnqueueDNSCleanup(ctx context.Context) error {
	if _, err := c.c.EnqueueContext(ctx, asynq.NewTask(TypeDNSCleanup, nil),
		asynq.Queue(QueueLow), asynq.MaxRetry(8), asynq.Timeout(5*time.Minute)); err != nil {
		return fmt.Errorf("enqueue dns cleanup: %w", err)
	}
	return nil
}

// EnqueueRetirement queues the cleanup of one retired target. Queuing an
// existing task is a no-op, except an archived one, which is restored.
func (c *Client) EnqueueRetirement(ctx context.Context, id uuid.UUID) error {
	taskID := TypeRuntimeRetirement + ":" + id.String()
	_, err := c.c.EnqueueContext(ctx, asynq.NewTask(TypeRuntimeRetirement, []byte(id.String())),
		asynq.TaskID(taskID),
		asynq.Queue(QueueDefault),
		asynq.MaxRetry(8),
		asynq.Timeout(5*time.Minute),
	)
	if errors.Is(err, asynq.ErrTaskIDConflict) {
		return c.runArchivedRetirement(taskID)
	}
	if err != nil {
		return fmt.Errorf("enqueue retirement %s: %w", id, err)
	}
	return nil
}

func (c *Client) runArchivedRetirement(taskID string) error {
	info, err := c.i.GetTaskInfo(QueueDefault, taskID)
	if errors.Is(err, asynq.ErrTaskNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect retirement task %s: %w", taskID, err)
	}
	if info.State != asynq.TaskStateArchived {
		return nil
	}
	if err := c.i.RunTask(QueueDefault, taskID); err != nil {
		current, checkErr := c.i.GetTaskInfo(QueueDefault, taskID)
		if errors.Is(checkErr, asynq.ErrTaskNotFound) || (checkErr == nil && current.State != asynq.TaskStateArchived) {
			return nil
		}
		return fmt.Errorf("restore archived retirement task %s: %w", taskID, err)
	}
	return nil
}

// EnqueueNotification queues the sending of a notification delivery. The
// task ID is the delivery ID: queuing it again while it exists is a no-op.
func (c *Client) EnqueueNotification(ctx context.Context, id uuid.UUID) error {
	_, err := c.c.EnqueueContext(ctx, asynq.NewTask(TypeNotificationSend, []byte(id.String())),
		asynq.TaskID(TypeNotificationSend+":"+id.String()),
		asynq.Queue(QueueDefault), asynq.MaxRetry(NotificationMaxRetry), asynq.Timeout(time.Minute))
	if err != nil && !errors.Is(err, asynq.ErrTaskIDConflict) {
		return fmt.Errorf("enqueue notification %s: %w", id, err)
	}
	return nil
}

// QueueSizes reports, per queue and state, the number of tasks waiting
// (pending, scheduled, retry) or running (active). Unknown queues (no task
// yet) are reported as empty.
func (c *Client) QueueSizes() map[string]map[string]int {
	out := map[string]map[string]int{}
	for _, q := range []string{QueueCritical, QueueDefault, QueueLow} {
		sizes := map[string]int{"pending": 0, "active": 0, "scheduled": 0, "retry": 0}
		if info, err := c.i.GetQueueInfo(q); err == nil {
			sizes["pending"], sizes["active"], sizes["scheduled"], sizes["retry"] = info.Pending, info.Active, info.Scheduled, info.Retry
		}
		out[q] = sizes
	}
	return out
}
