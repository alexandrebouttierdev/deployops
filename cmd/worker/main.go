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
	"deployops/internal/infrastructure/docker"
	"deployops/internal/infrastructure/queue"
	"deployops/internal/logging"
	"deployops/internal/metrics"
	"deployops/internal/repository/postgres"
	"deployops/internal/usecase/auditlog"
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
	lockPool, err := postgres.NewPool(ctx, postgres.Options{
		URL:      cfg.Database.URL.Reveal(),
		MaxConns: cfg.Worker.LockPoolMaxConns,
	})
	if err != nil {
		return err
	}
	defer lockPool.Close()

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
		wiring.DockerChecker{Client: docker.Client{Bin: cfg.Deploy.DockerBin}},
	)
	reg := metrics.NewRegistry()
	probeSrv := &http.Server{
		Addr:              cfg.Worker.HealthAddr,
		Handler:           probe.NewHandler(healthSvc, logger).Routes(metrics.Handler(reg, cfg.MetricsToken.Reveal())),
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

	taskClient := queue.NewClient(rdb)
	defer func() {
		if err := taskClient.Close(); err != nil {
			logger.Warn("close task client", "error", err)
		}
	}()
	gitConnections := wiring.GitConnections(cfg, pool, keys, logger)
	routes, err := wiring.Routing(cfg, pool, keys, logger)
	if err != nil {
		return fmt.Errorf("traefik directory: %w", err)
	}
	dns := wiring.DNSProviders(cfg, pool, keys, logger)
	notifier := wiring.Notifications(cfg, pool, taskClient, keys, logger)
	certs, err := wiring.Certificates(cfg, pool, keys, dns, routes, taskClient, notifier, logger)
	if err != nil {
		return err
	}
	deployments := wiring.Pipeline(cfg, pool, lockPool, gitConnections, wiring.EnvVars(pool, keys, logger), taskClient, routes, notifier, logger)
	dockerClient := docker.Client{Bin: cfg.Deploy.DockerBin, Builder: cfg.Deploy.Builder}
	retirements := wiring.Applications(pool, gitConnections, logger, taskClient).WithRetirement(
		taskClient,
		wiring.RetirementRuntime(routes, dockerClient),
		postgres.NewDeployments(pool).WithLockPool(lockPool),
	)
	if err := retirements.ReconcileRetirements(ctx); err != nil {
		logger.Warn("pending retirements not requeued", "error", err)
	}
	if a := cfg.Deploy.BuildkitAddr; a != "" {
		if err := dockerClient.EnsureBuilder(ctx, a); err != nil {
			logger.Warn("register the BuildKit builder", "error", err)
		}
	}
	if err := dockerClient.CheckBuilder(ctx); err != nil {
		logger.Warn("BuildKit builder unavailable: builds will fail until it is created (make builder)", "error", err)
	}

	mux := tasks.NewMux(tasks.Dependencies{
		Logger:        logger,
		Sessions:      authSvc,
		Git:           gitConnections,
		Webhooks:      wiring.Webhooks(pool, nil, keys, logger).WithDeployer(deployments),
		Deployments:   deployments,
		Routing:       routes,
		Certificates:  certs,
		DNS:           dns,
		Audit:         auditlog.NewService(postgres.NewAudit(pool), cfg.Deploy.AuditRetention, nil),
		Notifications: notifier,
		Retirements:   retirements,
	})
	// Rebuild Traefik's configuration at startup (Traefik may have been
	// recreated, files edited by hand): ADR-010.
	if err := routes.Reconcile(ctx); err != nil {
		logger.Warn("initial routing reconciliation incomplete", "error", err)
	}
	mux.Use(tasks.Instrument(reg), tasks.NotifyFailures(notifier, nil))
	reg.Gauge("deployops_tasks_queued", "Worker tasks by queue and state (pending, active, scheduled, retry).", func() map[string]float64 {
		out := map[string]float64{}
		for q, states := range taskClient.QueueSizes() {
			for state, n := range states {
				out[metrics.Labels("queue", q, "state", state)] = float64(n)
			}
		}
		return out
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
