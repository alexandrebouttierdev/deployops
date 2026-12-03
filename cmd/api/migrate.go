package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"

	"deployops/internal/config"
	"deployops/internal/repository/postgres"
	"deployops/migrations"
)

// runMigrate applies the embedded migrations ("up", the default) or prints
// their state ("status") (ADR-014). A PostgreSQL advisory lock serializes
// concurrent runs, so it is safe before every start of the API.
func runMigrate(args []string, stdout io.Writer) error {
	cmd := "up"
	switch {
	case len(args) == 1 && (args[0] == "up" || args[0] == "status"):
		cmd = args[0]
	case len(args) > 0:
		return fmt.Errorf("migrate: unknown argument %q (expected up or status)", args[0])
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	pool, err := postgres.NewPool(ctx, postgres.Options{URL: cfg.Database.URL.Reveal(), MaxConns: 2})
	if err != nil {
		return err
	}
	defer pool.Close()
	db := stdlib.OpenDBFromPool(pool)
	defer db.Close()

	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return err
	}
	provider, err := goose.NewProvider(goose.DialectPostgres, db, migrations.FS, goose.WithSessionLocker(locker))
	if err != nil {
		return err
	}
	if cmd == "status" {
		states, err := provider.Status(ctx)
		if err != nil {
			return err
		}
		for _, s := range states {
			fmt.Fprintf(stdout, "%-8s %s\n", s.State, s.Source.Path)
		}
		return nil
	}
	results, err := provider.Up(ctx)
	for _, r := range results {
		fmt.Fprintf(stdout, "appliquée : %s (%s)\n", r.Source.Path, r.Duration.Round(1e6))
	}
	if err != nil {
		return fmt.Errorf("migration: %w", err)
	}
	version, err := provider.GetDBVersion(ctx)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Schéma à jour (version %d).\n", version)
	return nil
}
