//go:build integration

package queue

import (
	"context"
	"os"
	"testing"
	"time"
)

func testRedisAddr(t *testing.T) string {
	t.Helper()
	addr := os.Getenv("DEPLOYOPS_TEST_REDIS_ADDR")
	if addr == "" {
		t.Fatal("DEPLOYOPS_TEST_REDIS_ADDR is required for integration tests")
	}
	return addr
}

func TestCheckerReachesRedis(t *testing.T) {
	client := NewRedisClient(RedisOptions{Addr: testRedisAddr(t)})
	defer client.Close()

	if err := (Checker{Client: client}).Check(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestCheckerReportsUnreachableRedis(t *testing.T) {
	client := NewRedisClient(RedisOptions{Addr: "127.0.0.1:1"})
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := (Checker{Client: client}).Check(ctx); err == nil {
		t.Fatal("Check must fail when Redis is unreachable")
	}
}
