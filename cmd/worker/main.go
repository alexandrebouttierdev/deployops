// Command deployops-worker executes DeployOps background tasks with Asynq.
// It exposes /health and /ready on a dedicated address.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"deployops/internal/config"
	"deployops/internal/delivery/probe"
	"deployops/internal/delivery/tasks"
	"deployops/internal/domain/session"
	"deployops/internal/httpserver"
	"deployops/internal/infrastructure/queue"
	"deployops/internal/logging"
	"deployops/internal/repository/postgres"
	"deployops/internal/usecase/auth"
	"deployops/internal/usecase/health"
	"deployops/internal/wiring"
)

const probeShutdownTimeout = 5 * time.Second

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "deployops-worker:", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	logger := logging.New(os.Stdout, cfg.Log.Level, cfg.Log.Format).With("process", "worker")
	slog.SetDefault(logger)
	logger.Info("starting deployops-worker", "config", cfg)

	pool, err := postgres.NewPool(ctx, postgres.Options{
		URL:      cfg.Database.URL.Reveal(),
		MaxConns: cfg.Database.MaxConns,
	})
	if err != nil {
		return err
	}
	defer pool.Close()

	rdb := queue.NewRedisClient(queue.RedisOptions{
		Addr:     cfg.Redis.Addr,
		Username: cfg.Redis.Username,
		Password: cfg.Redis.Password.Reveal(),
		DB:       cfg.Redis.DB,
	})
	defer func() {
		if err := rdb.Close(); err != nil {
			logger.Warn("close redis client", "error", err)
		}
	}()

	healthSvc := health.NewService(cfg.Health.CheckTimeout,
		postgres.Checker{Pool: pool},
		queue.Checker{Client: rdb},
	)
	probeSrv := &http.Server{
		Addr:              cfg.Worker.HealthAddr,
		Handler:           probe.NewHandler(healthSvc, logger).Routes(),
		ReadHeaderTimeout: 5 * time.Second,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
	}

	taskSrv := queue.NewServer(rdb, queue.ServerOptions{
		Concurrency:     cfg.Worker.Concurrency,
		ShutdownTimeout: cfg.Worker.ShutdownTimeout,
	}, logger)

	// The Worker never signs users in: no hasher or rate limiter needed.
	authSvc := auth.NewService(postgres.NewUsers(pool), postgres.NewSessions(pool), nil,
		logger.With("component", "auth"),
		auth.Options{Policy: session.Policy{TTL: cfg.Auth.SessionTTL, IdleTimeout: cfg.Auth.SessionIdleTimeout}})

	keys, err := wiring.Keyring(cfg)
	if err != nil {
		return err
	}

	mux := tasks.NewMux(tasks.Dependencies{
		Logger:   logger,
		Sessions: authSvc,
		Git:      wiring.GitConnections(cfg, pool, keys, logger),
		Webhooks: wiring.Webhooks(pool, nil, keys, logger),
	})
	if err := taskSrv.Start(mux); err != nil {
		return fmt.Errorf("start task server: %w", err)
	}

	scheduler, err := queue.NewScheduler(rdb, logger, tasks.Periodic()...)
	if err != nil {
		taskSrv.Shutdown()
		return fmt.Errorf("register periodic tasks: %w", err)
	}
	if err := scheduler.Start(); err != nil {
		taskSrv.Shutdown()
		return fmt.Errorf("start scheduler: %w", err)
	}

	probeErr := make(chan error, 1)
	go func() { probeErr <- httpserver.Run(ctx, probeSrv, probeShutdownTimeout, logger) }()

	select {
	case <-ctx.Done():
	case err := <-probeErr:
		// The probe server failed (for example, address in use): stop tasks too.
		scheduler.Shutdown()
		taskSrv.Shutdown()
		return err
	}

	logger.Info("task server shutting down", "timeout", cfg.Worker.ShutdownTimeout.String())
	scheduler.Shutdown()
	taskSrv.Shutdown()
	logger.Info("task server stopped")
	return <-probeErr
}
