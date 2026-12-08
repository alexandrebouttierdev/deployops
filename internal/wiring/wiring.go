// Package wiring builds the use cases shared by the API and the Worker
// from the configuration, so that both processes assemble them the same way.
package wiring

import (
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"

	"deployops/internal/config"
	"deployops/internal/domain/git"
	"deployops/internal/infrastructure/encryption"
	"deployops/internal/infrastructure/gitprovider"
	"deployops/internal/repository/postgres"
	"deployops/internal/usecase/apps"
	"deployops/internal/usecase/envvars"
	"deployops/internal/usecase/gitconn"
	"deployops/internal/usecase/webhooks"
)

// Keyring builds the encryption keyring (ADR-005).
func Keyring(cfg config.Config) (*encryption.Keyring, error) {
	k, err := encryption.NewKeyring(cfg.Encryption.Key, cfg.Encryption.PreviousKeys...)
	if err != nil {
		return nil, fmt.Errorf("encryption keys: %w", err)
	}
	return k, nil
}

// GitConnections builds the Git connection use case.
func GitConnections(cfg config.Config, pool *pgxpool.Pool, keys *encryption.Keyring, logger *slog.Logger) *gitconn.Service {
	hc := gitprovider.NewHTTPClient()
	factory := func(kind git.ProviderKind, apiURL string, token git.Token) (gitconn.Provider, error) {
		return gitprovider.New(kind, apiURL, token, hc)
	}
	return gitconn.NewService(postgres.NewGitConnections(pool), keys, factory,
		logger.With("component", "git"), gitconn.Options{AllowInsecureHTTP: cfg.Git.AllowInsecureHTTP})
}

// Applications builds the application use case. queue receives retirement
// tasks; the worker adds the runtime and the deployment lock afterwards.
func Applications(pool *pgxpool.Pool, gitConnections *gitconn.Service, logger *slog.Logger, queue apps.RetirementQueue) *apps.Service {
	return apps.NewService(postgres.NewApplications(pool), gitConnections, logger.With("component", "applications"), nil).
		WithRetirement(queue, nil, nil)
}

// EnvVars builds the environment variable use case.
func EnvVars(pool *pgxpool.Pool, keys *encryption.Keyring, logger *slog.Logger) *envvars.Service {
	return envvars.NewService(postgres.NewEnvVars(pool), keys, logger.With("component", "envvars"), nil)
}

// Webhooks builds the webhook use case. queue may be nil in the Worker,
// which only processes deliveries.
func Webhooks(pool *pgxpool.Pool, queue webhooks.Enqueuer, keys *encryption.Keyring, logger *slog.Logger) *webhooks.Service {
	return webhooks.NewService(postgres.NewWebhooks(pool), queue, keys, logger.With("component", "webhooks"), nil)
}
