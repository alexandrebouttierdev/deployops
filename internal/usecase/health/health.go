// Package health implements the readiness use case: it checks that the
// dependencies a process needs are reachable.
package health

import (
	"context"
	"sync"
	"time"
)

// Checker verifies one dependency. Check must honor ctx cancellation.
type Checker interface {
	Name() string
	Check(ctx context.Context) error
}

type Status string

const (
	StatusUp   Status = "up"
	StatusDown Status = "down"
)

// CheckResult is the outcome of one Checker. Err is meant for logs only.
type CheckResult struct {
	Name   string
	Status Status
	Err    error
}

// Report aggregates the results of every checker, in registration order.
type Report struct {
	Ready  bool
	Checks []CheckResult
}

// Service runs readiness checks concurrently within a bounded delay.
type Service struct {
	timeout  time.Duration
	checkers []Checker
}

func NewService(timeout time.Duration, checkers ...Checker) *Service {
	return &Service{timeout: timeout, checkers: checkers}
}

// Readiness runs every checker and reports whether all of them succeeded.
func (s *Service) Readiness(ctx context.Context) Report {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	results := make([]CheckResult, len(s.checkers))
	var wg sync.WaitGroup
	for i, c := range s.checkers {
		wg.Go(func() {
			res := CheckResult{Name: c.Name(), Status: StatusUp}
			if err := c.Check(ctx); err != nil {
				res.Status, res.Err = StatusDown, err
			}
			results[i] = res
		})
	}
	wg.Wait()

	report := Report{Ready: true, Checks: results}
	for _, r := range results {
		if r.Status != StatusUp {
			report.Ready = false
		}
	}
	return report
}
