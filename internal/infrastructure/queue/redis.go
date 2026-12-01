// Package queue holds the Redis client and the Asynq task infrastructure.
// Redis transports tasks; PostgreSQL remains the source of truth (ADR-003).
package queue

import (
	"context"

	"github.com/redis/go-redis/v9"
)

// RedisOptions configures the Redis connection.
type RedisOptions struct {
	Addr     string
	Username string
	Password string
	DB       int
}

// NewRedisClient returns a Redis client. The connection is established
// lazily; reachability is reported by Checker.
func NewRedisClient(opts RedisOptions) *redis.Client {
	return redis.NewClient(&redis.Options{
		Addr:     opts.Addr,
		Username: opts.Username,
		Password: opts.Password,
		DB:       opts.DB,
	})
}

// Checker reports whether Redis is reachable.
type Checker struct {
	Client redis.UniversalClient
}

func (Checker) Name() string { return "redis" }

func (c Checker) Check(ctx context.Context) error {
	return c.Client.Ping(ctx).Err()
}
