// Package ratelimit provides in-memory token buckets keyed by an arbitrary
// string (client IP, normalized email…). It suits the single-instance V1
// (ADR-004): counters are lost on restart and not shared between processes.
package ratelimit

import (
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// Keyed holds one token bucket per key. Buckets unused for longer than the
// time needed to refill completely are evicted.
type Keyed struct {
	every time.Duration
	burst int
	now   func() time.Time

	mu        sync.Mutex
	buckets   map[string]*bucket
	lastSweep time.Time
}

type bucket struct {
	limiter  *rate.Limiter
	lastUsed time.Time
}

// New returns a limiter allowing burst events at once, then one event every
// interval, for each key.
func New(burst int, every time.Duration) *Keyed {
	return newWithClock(burst, every, time.Now)
}

func newWithClock(burst int, every time.Duration, now func() time.Time) *Keyed {
	return &Keyed{every: every, burst: burst, now: now, buckets: map[string]*bucket{}}
}

// Allow consumes one token for key. When none is available it returns false
// and the delay after which a token will be.
func (k *Keyed) Allow(key string) (bool, time.Duration) {
	now := k.now()

	k.mu.Lock()
	defer k.mu.Unlock()
	k.sweep(now)

	b, ok := k.buckets[key]
	if !ok {
		b = &bucket{limiter: rate.NewLimiter(rate.Every(k.every), k.burst)}
		k.buckets[key] = b
	}
	b.lastUsed = now

	r := b.limiter.ReserveN(now, 1)
	if !r.OK() {
		return false, k.every
	}
	if d := r.DelayFrom(now); d > 0 {
		r.CancelAt(now)
		return false, d
	}
	return true, 0
}

// idleAfter is the time after which an unused bucket is full again and can
// be forgotten without changing behavior.
func (k *Keyed) idleAfter() time.Duration {
	return time.Duration(k.burst) * k.every
}

// sweep evicts idle buckets at most once per idle period. The caller holds mu.
func (k *Keyed) sweep(now time.Time) {
	idle := k.idleAfter()
	if now.Sub(k.lastSweep) < idle {
		return
	}
	k.lastSweep = now
	for key, b := range k.buckets {
		if now.Sub(b.lastUsed) >= idle {
			delete(k.buckets, key)
		}
	}
}

// Len returns the number of tracked keys.
func (k *Keyed) Len() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return len(k.buckets)
}
