// Package postgres holds the PostgreSQL connection pool and the persistence
// adapters. The sqlc generated package (sqlcgen) must only be imported here:
// repositories convert generated models into domain entities.
package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Options configures the connection pool.
type Options struct {
	URL      string
	MaxConns int32
}

// NewPool creates a connection pool. Connections are established lazily, so
// an unreachable database is reported by readiness rather than at startup.
// Sessions use the UTC time zone.
func NewPool(ctx context.Context, opts Options) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(opts.URL)
	if err != nil {
		// pgx redacts the password from parse errors.
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	if opts.MaxConns > 0 {
		cfg.MaxConns = opts.MaxConns
	}
	cfg.ConnConfig.RuntimeParams["timezone"] = "UTC"

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("create database pool: %w", err)
	}
	return pool, nil
}

// Checker reports whether PostgreSQL is reachable.
type Checker struct {
	Pool *pgxpool.Pool
}

func (Checker) Name() string { return "postgres" }

func (c Checker) Check(ctx context.Context) error {
	return c.Pool.Ping(ctx)
}
