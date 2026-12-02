//go:build integration

package queue

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
)

func TestEnqueueDeliveryIsIdempotent(t *testing.T) {
	ctx := context.Background()
	rdb := NewRedisClient(RedisOptions{Addr: testRedisAddr(t), DB: testRedisDB(t)})
	defer rdb.Close()
	if err := rdb.FlushDB(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	client := NewClient(rdb)
	defer client.Close()

	id := uuid.New()
	for i := range 3 {
		if err := client.EnqueueDelivery(ctx, id); err != nil {
			t.Fatalf("enqueue %d: %v", i+1, err)
		}
	}

	inspector := asynq.NewInspectorFromRedisClient(rdb)
	tasks, err := inspector.ListPendingTasks(QueueDefault)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 || tasks[0].Type != TypeWebhookDelivery || string(tasks[0].Payload) != id.String() {
		t.Fatalf("pending tasks = %+v, want exactly one delivery task", tasks)
	}
	got, err := DeliveryID(asynq.NewTask(tasks[0].Type, tasks[0].Payload))
	if err != nil || got != id {
		t.Fatalf("DeliveryID = %s, %v", got, err)
	}
}
