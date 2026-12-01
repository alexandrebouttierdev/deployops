//go:build integration

package queue

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/hibiken/asynq"
)

// testRedisDB isolates task tests from a Worker that may run on the default
// database during development. It is flushed by the test.
func testRedisDB(t *testing.T) int {
	t.Helper()
	db := 15
	if v := os.Getenv("DEPLOYOPS_TEST_REDIS_DB"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			t.Fatalf("DEPLOYOPS_TEST_REDIS_DB: %v", err)
		}
		db = n
	}
	return db
}

func TestServerProcessesTaskAndShutsDown(t *testing.T) {
	rdb := NewRedisClient(RedisOptions{Addr: testRedisAddr(t), DB: testRedisDB(t)})
	defer rdb.Close()
	ctx := context.Background()
	if err := rdb.FlushDB(ctx).Err(); err != nil {
		t.Fatal(err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := NewServer(rdb, ServerOptions{Concurrency: 2, ShutdownTimeout: 5 * time.Second}, logger)

	processed := make(chan string, 1)
	mux := asynq.NewServeMux()
	mux.HandleFunc("test:echo", func(_ context.Context, task *asynq.Task) error {
		processed <- string(task.Payload())
		return nil
	})
	if err := srv.Start(mux); err != nil {
		t.Fatal(err)
	}

	client := asynq.NewClientFromRedisClient(rdb)
	defer client.Close()
	if _, err := client.Enqueue(asynq.NewTask("test:echo", []byte("hello")), asynq.Queue(QueueDefault)); err != nil {
		t.Fatal(err)
	}

	select {
	case got := <-processed:
		if got != "hello" {
			t.Fatalf("payload = %q", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("task not processed within 10s")
	}

	srv.Shutdown()
	// The shared Redis client must still be usable after shutdown.
	if err := rdb.Ping(ctx).Err(); err != nil {
		t.Fatalf("shared redis client closed by server shutdown: %v", err)
	}
}

func TestTaskIDDeduplicatesEnqueue(t *testing.T) {
	rdb := NewRedisClient(RedisOptions{Addr: testRedisAddr(t), DB: testRedisDB(t)})
	defer rdb.Close()
	if err := rdb.FlushDB(context.Background()).Err(); err != nil {
		t.Fatal(err)
	}
	client := asynq.NewClientFromRedisClient(rdb)
	defer client.Close()

	task := asynq.NewTask("test:dedup", nil)
	if _, err := client.Enqueue(task, asynq.TaskID("deployment-1")); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Enqueue(task, asynq.TaskID("deployment-1")); !errors.Is(err, asynq.ErrTaskIDConflict) {
		t.Fatalf("second enqueue error = %v, want ErrTaskIDConflict (ADR-003)", err)
	}
}
