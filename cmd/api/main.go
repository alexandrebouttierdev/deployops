// Command deployops-api serves the DeployOps HTTP API.
package main

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"deployops/internal/config"
	"deployops/internal/delivery/httpapi"
	"deployops/internal/delivery/probe"
	"deployops/internal/domain/session"
	"deployops/internal/httpserver"
	"deployops/internal/infrastructure/encryption"
	"deployops/internal/infrastructure/password"
	"deployops/internal/infrastructure/queue"
	"deployops/internal/infrastructure/ratelimit"
	"deployops/internal/logging"
	"deployops/internal/metrics"
	"deployops/internal/repository/postgres"
	"deployops/internal/usecase/auditlog"
	"deployops/internal/usecase/auth"
	"deployops/internal/usecase/health"
	"deployops/internal/usecase/scans"
	"deployops/internal/usecase/users"
	"deployops/internal/wiring"
)

// Sign-in throttling (ADR-004).
const (
	loginIPBurst    = 10
	loginIPEvery    = 6 * time.Second
	loginEmailBurst = 5
	loginEmailEvery = 12 * time.Second
	// Webhook deliveries per client IP: bursts of pushes, then 1 per second.
	webhookBurst = 60
	webhookEvery = time.Second
)

const usage = `Usage:
  deployops-api                          start the API server
  deployops-api create-admin --email E   create the initial administrator
                                         (password read from standard input)
  deployops-api generate-encryption-key  print a new random encryption key
  deployops-api reencrypt                re-encrypt secrets with the current key
  deployops-api migrate [up|status]      apply the database migrations (default up)
  deployops-api verify-secrets           check that the key decrypts every secret
`

func main() {
	var err error
	switch {
	case len(os.Args) > 1 && os.Args[1] == "create-admin":
		err = runCreateAdmin(os.Args[2:], os.Stdin, os.Stderr)
	case len(os.Args) > 1 && os.Args[1] == "migrate":
		err = runMigrate(os.Args[2:], os.Stdout)
	case len(os.Args) == 2 && os.Args[1] == "verify-secrets":
		err = runVerifySecrets(os.Stdout)
	case len(os.Args) == 2 && os.Args[1] == "reencrypt":
		err = runReencrypt(os.Stdout)
	case len(os.Args) == 2 && os.Args[1] == "generate-encryption-key":
		var key string
		if key, err = encryption.GenerateKey(nil); err == nil {
			fmt.Println(key)
		}
	case len(os.Args) > 1:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	default:
		err = run()
	}
	if err != nil {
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

	// One hasher: its semaphore bounds every Argon2id computation.
	hasher := password.NewHasher(password.DefaultParams, cfg.Auth.HashConcurrency)
	authSvc := auth.NewService(
		postgres.NewUsers(pool),
		postgres.NewSessions(pool),
		hasher,
		logger.With("component", "auth"),
		auth.Options{
			Policy:       session.Policy{TTL: cfg.Auth.SessionTTL, IdleTimeout: cfg.Auth.SessionIdleTimeout},
			IPLimiter:    ratelimit.New(loginIPBurst, loginIPEvery),
			EmailLimiter: ratelimit.New(loginEmailBurst, loginEmailEvery),
		},
	)

	if err := authSvc.Warm(ctx); err != nil {
		return fmt.Errorf("prepare authentication: %w", err)
	}

	keys, err := wiring.Keyring(cfg)
	if err != nil {
		return err
	}
	logger.Info("encryption keyring ready", "current_key_id", keys.CurrentKeyID(), "previous_keys", len(cfg.Encryption.PreviousKeys))

	origins := cfg.API.TrustedOrigins
	if o := cfg.PublicOrigin(); o != "" {
		origins = append(origins, o)
	}
	gitConnections := wiring.GitConnections(cfg, pool, keys, logger)
	envVars := wiring.EnvVars(pool, keys, logger)
	tasks := queue.NewClient(rdb)
	defer func() {
		if err := tasks.Close(); err != nil {
			logger.Warn("close task client", "error", err)
		}
	}()
	// The API only serves HTTP-01 answers: no issuer, DNS or routing.
	challenges, err := wiring.Certificates(cfg, pool, keys, nil, nil, nil, nil, logger)
	if err != nil {
		return err
	}
	var web fs.FS
	if d := cfg.API.WebDir; d != "" {
		if _, err := os.Stat(filepath.Join(d, "index.html")); err != nil {
			return fmt.Errorf("web interface: %w", err)
		}
		web = os.DirFS(d)
	}
	router, err := httpapi.NewRouter(httpapi.Dependencies{
		Logger:         logger,
		Probe:          probe.NewHandler(healthSvc, logger),
		Auth:           authSvc,
		Cookie:         httpapi.CookieConfig{Secure: cfg.Auth.CookieSecure},
		GitConnections: gitConnections,
		Applications:   wiring.Applications(pool, gitConnections, logger, tasks),
		EnvVars:        envVars,
		Deployments:    wiring.Pipeline(cfg, pool, nil, gitConnections, envVars, tasks, nil, nil, logger),
		Domains:        wiring.Domains(cfg, pool, tasks, logger),
		DNSProviders:   wiring.DNSProviders(cfg, pool, keys, logger),
		Notifications:  wiring.Notifications(cfg, pool, nil, keys, logger),
		Users: users.NewService(postgres.NewUsers(pool), hasher, logger.With("component", "users"), users.Options{
			PublicURL: cfg.PublicURL, Limiter: ratelimit.New(loginIPBurst, loginIPEvery),
		}),
		Challenges:   challenges,
		Audit:        postgres.NewAudit(pool),
		Metrics:      metrics.NewRegistry(),
		MetricsToken: cfg.MetricsToken.Reveal(),
		AuditLog:     auditlog.NewService(postgres.NewAudit(pool), cfg.Deploy.AuditRetention, nil),
		Security: scans.NewService(postgres.NewSecurity(pool), postgres.NewApplications(pool), postgres.NewDeployments(pool),
			cfg.Deploy.DataDir, nil),
		Webhooks:       wiring.Webhooks(pool, tasks, keys, logger),
		WebhookLimiter: ratelimit.New(webhookBurst, webhookEvery),
		PublicURL:      cfg.PublicURL,
		Exposure:       cfg.Routing.Exposure,
		TrustedProxies: cfg.API.TrustedProxies,
		TrustedOrigins: origins,
		Web:            web,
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
