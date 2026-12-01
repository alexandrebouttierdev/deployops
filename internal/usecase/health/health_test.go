package health

import (
	"context"
	"errors"
	"testing"
	"time"
)

type fakeChecker struct {
	name string
	err  error
	wait bool // block until ctx is done
}

func (f fakeChecker) Name() string { return f.name }

func (f fakeChecker) Check(ctx context.Context) error {
	if f.wait {
		<-ctx.Done()
		return ctx.Err()
	}
	return f.err
}

func TestReadinessAllUp(t *testing.T) {
	svc := NewService(time.Second, fakeChecker{name: "postgres"}, fakeChecker{name: "redis"})

	report := svc.Readiness(context.Background())

	if !report.Ready {
		t.Fatal("report must be ready when every checker succeeds")
	}
	if len(report.Checks) != 2 || report.Checks[0].Name != "postgres" || report.Checks[1].Name != "redis" {
		t.Fatalf("checks must keep registration order: %+v", report.Checks)
	}
}

func TestReadinessOneDown(t *testing.T) {
	boom := errors.New("connection refused")
	svc := NewService(time.Second, fakeChecker{name: "postgres"}, fakeChecker{name: "redis", err: boom})

	report := svc.Readiness(context.Background())

	if report.Ready {
		t.Fatal("report must not be ready when a checker fails")
	}
	got := report.Checks[1]
	if got.Status != StatusDown || !errors.Is(got.Err, boom) {
		t.Fatalf("redis result = %+v", got)
	}
	if report.Checks[0].Status != StatusUp {
		t.Fatal("a failure must not affect other results")
	}
}

func TestReadinessTimeout(t *testing.T) {
	svc := NewService(20*time.Millisecond, fakeChecker{name: "slow", wait: true})

	start := time.Now()
	report := svc.Readiness(context.Background())

	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("readiness took %s, timeout not applied", elapsed)
	}
	if report.Ready || !errors.Is(report.Checks[0].Err, context.DeadlineExceeded) {
		t.Fatalf("slow checker must be reported down by deadline: %+v", report.Checks[0])
	}
}

func TestReadinessWithoutCheckers(t *testing.T) {
	if !NewService(time.Second).Readiness(context.Background()).Ready {
		t.Fatal("a service without dependencies is ready")
	}
}
