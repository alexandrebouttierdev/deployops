package ratelimit

import (
	"sync"
	"testing"
	"time"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func TestBurstThenRefill(t *testing.T) {
	clock := &fakeClock{t: time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)}
	l := newWithClock(3, 10*time.Second, clock.now)

	for i := range 3 {
		if ok, _ := l.Allow("1.2.3.4"); !ok {
			t.Fatalf("attempt %d within burst must pass", i+1)
		}
	}
	ok, retry := l.Allow("1.2.3.4")
	if ok || retry != 10*time.Second {
		t.Fatalf("4th attempt = %v, retry %v; want refused, 10s", ok, retry)
	}

	clock.advance(4 * time.Second)
	if ok, retry := l.Allow("1.2.3.4"); ok || retry < 5990*time.Millisecond || retry > 6*time.Second {
		t.Fatalf("after 4s = %v, %v; want refused, 6s (refusals must not consume tokens)", ok, retry)
	}

	clock.advance(6 * time.Second)
	if ok, _ := l.Allow("1.2.3.4"); !ok {
		t.Fatal("a token must be available after the interval")
	}
}

func TestKeysAreIndependent(t *testing.T) {
	l := New(1, time.Minute)
	if ok, _ := l.Allow("a"); !ok {
		t.Fatal("first a")
	}
	if ok, _ := l.Allow("a"); ok {
		t.Fatal("second a must be refused")
	}
	if ok, _ := l.Allow("b"); !ok {
		t.Fatal("b must not be affected by a")
	}
}

func TestIdleBucketsAreEvicted(t *testing.T) {
	clock := &fakeClock{t: time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)}
	l := newWithClock(2, time.Second, clock.now)
	for _, k := range []string{"a", "b", "c"} {
		l.Allow(k)
	}
	if l.Len() != 3 {
		t.Fatalf("Len = %d, want 3", l.Len())
	}
	clock.advance(2 * time.Second)
	l.Allow("d")
	if l.Len() != 1 {
		t.Fatalf("idle buckets must be evicted, Len = %d", l.Len())
	}
}

func TestConcurrentUse(t *testing.T) {
	l := New(100, time.Hour)
	var wg sync.WaitGroup
	var mu sync.Mutex
	allowed := 0
	for range 200 {
		wg.Go(func() {
			if ok, _ := l.Allow("shared"); ok {
				mu.Lock()
				allowed++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if allowed != 100 {
		t.Fatalf("allowed = %d, want exactly the burst (100)", allowed)
	}
}
