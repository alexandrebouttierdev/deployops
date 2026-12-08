//go:build integration

package queue

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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

func TestRequeueArchivedDeployment(t *testing.T) {
	ctx := context.Background()
	rdb := NewRedisClient(RedisOptions{Addr: testRedisAddr(t), DB: testRedisDB(t)})
	defer rdb.Close()
	if err := rdb.FlushDB(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	client := NewClient(rdb)
	defer client.Close()
	id := uuid.New()
	if err := client.EnqueueDeployment(ctx, id); err != nil {
		t.Fatal(err)
	}
	start := func(run func(context.Context, *asynq.Task) error) *asynq.Server {
		t.Helper()
		server := NewServer(rdb, ServerOptions{Concurrency: 1}, slog.New(slog.DiscardHandler))
		mux := asynq.NewServeMux()
		mux.HandleFunc(TypeDeploymentRun, run)
		if err := server.Start(mux); err != nil {
			t.Fatal(err)
		}
		return server
	}
	failing := start(func(context.Context, *asynq.Task) error {
		return errors.New("PostgreSQL unavailable before the deployment was claimed")
	})
	deadline := time.Now().Add(5 * time.Second)
	for {
		task, err := client.i.GetTaskInfo(QueueDefault, deploymentTaskID(id))
		if err == nil && task.State == asynq.TaskStateArchived {
			break
		}
		if time.Now().After(deadline) {
			failing.Shutdown()
			t.Fatalf("task was not archived: %+v, %v", task, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	failing.Shutdown()

	var requeued atomic.Int32
	var group sync.WaitGroup
	for range 2 {
		group.Go(func() {
			changed, err := client.RequeueDeployment(ctx, id)
			if err != nil {
				t.Error(err)
			}
			if changed {
				requeued.Add(1)
			}
		})
	}
	group.Wait()
	if got := requeued.Load(); got != 1 {
		t.Fatalf("requeued %d times, want 1", got)
	}
	pending, err := client.i.ListPendingTasks(QueueDefault)
	if err != nil || len(pending) != 1 || pending[0].ID != deploymentTaskID(id) {
		t.Fatalf("pending tasks = %+v, error %v", pending, err)
	}
	ran := make(chan uuid.UUID, 1)
	recovered := start(func(_ context.Context, task *asynq.Task) error {
		got, err := TaskUUID(task)
		if err == nil {
			ran <- got
		}
		return err
	})
	defer recovered.Shutdown()
	select {
	case got := <-ran:
		if got != id {
			t.Fatalf("ran deployment %s, want %s", got, id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("requeued deployment was not processed")
	}
}
