package queue

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"
)

// Task types enqueued by the API.
const (
	TypeWebhookDelivery = "webhook:delivery"
)

// Client enqueues tasks. Payloads carry identifiers only (ADR-003).
type Client struct {
	c *asynq.Client
}

// NewClient returns a client sharing rdb; closing it does not close rdb.
func NewClient(rdb redis.UniversalClient) *Client {
	return &Client{c: asynq.NewClientFromRedisClient(rdb)}
}

// Close releases the client.
func (c *Client) Close() error { return c.c.Close() }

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
func DeliveryID(t *asynq.Task) (uuid.UUID, error) {
	id, err := uuid.ParseBytes(t.Payload())
	if err != nil {
		return uuid.Nil, fmt.Errorf("%w: invalid payload: %v", asynq.SkipRetry, err)
	}
	return id, nil
}
