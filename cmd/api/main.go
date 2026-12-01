// Command deployops-api serves the DeployOps HTTP API.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"deployops/internal/config"
	"deployops/internal/delivery/httpapi"
	"deployops/internal/delivery/probe"
	"deployops/internal/httpserver"
	"deployops/internal/infrastructure/queue"
	"deployops/internal/logging"
	"deployops/internal/repository/postgres"
	"deployops/internal/usecase/health"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "deployops-api:", err)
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
	logger := logging.New(os.Stdout, cfg.Log.Level, cfg.Log.Format).With("process", "api")
	slog.SetDefault(logger)
	logger.Info("starting deployops-api", "config", cfg)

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

	router, err := httpapi.NewRouter(httpapi.Dependencies{
		Logger:         logger,
		Probe:          probe.NewHandler(healthSvc, logger),
		TrustedProxies: cfg.API.TrustedProxies,
	})
	if err != nil {
		return err
	}

	srv := &http.Server{
		Addr:              cfg.API.Addr,
		Handler:           router,
		ReadHeaderTimeout: cfg.API.ReadHeaderTimeout,
		ReadTimeout:       cfg.API.ReadTimeout,
		WriteTimeout:      cfg.API.WriteTimeout,
		IdleTimeout:       cfg.API.IdleTimeout,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
	}
	return httpserver.Run(ctx, srv, cfg.API.ShutdownTimeout, logger)
}
