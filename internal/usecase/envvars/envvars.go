// Package envvars manages the environment variables of application
// environments. Secret values are encrypted at rest and write-only through
// the API (§6.3, §18.2, ADR-005).
package envvars

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/application"
	"deployops/internal/domain/authz"
	"deployops/internal/domain/envvar"
)

// Store persists variables.
type Store interface {
	EnvironmentExists(ctx context.Context, appID uuid.UUID, env application.Environment) (bool, error)
	ListVariables(ctx context.Context, appID uuid.UUID, env application.Environment) ([]envvar.Stored, error)
	UpsertVariable(ctx context.Context, appID uuid.UUID, env application.Environment, v envvar.Stored) (envvar.Stored, error)
	DeleteVariable(ctx context.Context, appID uuid.UUID, env application.Environment, key string) error
}

// Cipher encrypts secrets at rest, bound to a context.
type Cipher interface {
	Encrypt(plaintext []byte, context string) ([]byte, error)
	Decrypt(ciphertext []byte, context string) ([]byte, error)
}

// Service is the environment variable use case.
type Service struct {
	store  Store
	cipher Cipher
	logger *slog.Logger
	now    func() time.Time
}

// NewService assembles the use case. now may be nil.
func NewService(store Store, cipher Cipher, logger *slog.Logger, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{store: store, cipher: cipher, logger: logger, now: now}
}

var errEnvironmentNotFound = apperror.New(apperror.KindNotFound, "Application ou environnement introuvable.")

// environment checks that the application environment exists.
func (s *Service) environment(ctx context.Context, appID uuid.UUID, rawEnv string) (application.Environment, error) {
	env, err := application.ParseEnvironment(rawEnv)
	if err != nil {
		return "", errEnvironmentNotFound
	}
	ok, err := s.store.EnvironmentExists(ctx, appID, env)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errEnvironmentNotFound
	}
	return env, nil
}

// List returns the variables of an environment; secret values are omitted.
func (s *Service) List(ctx context.Context, p authz.Principal, appID uuid.UUID, rawEnv string) ([]envvar.Variable, error) {
	if err := authz.Require(p, authz.ApplicationsRead); err != nil {
		return nil, err
	}
	env, err := s.environment(ctx, appID, rawEnv)
	if err != nil {
		return nil, err
	}
	stored, err := s.store.ListVariables(ctx, appID, env)
	if err != nil {
		return nil, err
	}
	out := make([]envvar.Variable, 0, len(stored))
	for _, v := range stored {
		out = append(out, public(v))
	}
	return out, nil
}

func public(v envvar.Stored) envvar.Variable {
	out := envvar.Variable{Key: v.Key, IsSecret: v.IsSecret, UpdatedAt: v.UpdatedAt}
	if !v.IsSecret && v.Value != nil {
		out.Value = *v.Value
	}
	return out
}

// SetInput is a value to store.
type SetInput struct {
	Value    string
	IsSecret bool
}

// Set creates or replaces a variable.
func (s *Service) Set(ctx context.Context, p authz.Principal, appID uuid.UUID, rawEnv, rawKey string, in SetInput) (envvar.Variable, error) {
	if err := authz.Require(p, authz.ApplicationsWrite); err != nil {
		return envvar.Variable{}, err
	}
	key, err := envvar.ValidateKey(rawKey)
	if err != nil {
		return envvar.Variable{}, err
	}
	if err := envvar.ValidateValue(in.Value); err != nil {
		return envvar.Variable{}, err
	}
	env, err := s.environment(ctx, appID, rawEnv)
	if err != nil {
		return envvar.Variable{}, err
	}
	existing, err := s.store.ListVariables(ctx, appID, env)
	if err != nil {
		return envvar.Variable{}, err
	}
	if len(existing) >= envvar.MaxPerEnvironment && !hasKey(existing, key) {
		return envvar.Variable{}, apperror.New(apperror.KindConflict,
			fmt.Sprintf("Un environnement compte au plus %d variables.", envvar.MaxPerEnvironment))
	}

	v := envvar.Stored{Key: key, IsSecret: in.IsSecret, UpdatedAt: s.now().UTC()}
	if in.IsSecret {
		v.Encrypted, err = s.cipher.Encrypt([]byte(in.Value), envvar.SecretContext(appID, string(env), key))
		if err != nil {
			return envvar.Variable{}, fmt.Errorf("encrypt variable: %w", err)
		}
	} else {
		value := in.Value
		v.Value = &value
	}
	saved, err := s.store.UpsertVariable(ctx, appID, env, v)
	if errors.Is(err, envvar.ErrEnvironmentNotFound) {
		return envvar.Variable{}, errEnvironmentNotFound
	}
	if err != nil {
		return envvar.Variable{}, err
	}
	s.logger.InfoContext(ctx, "environment variable set", "application_id", appID, "environment", env, "key", key, "secret", in.IsSecret, "user_id", p.UserID)
	return public(saved), nil
}

func hasKey(vars []envvar.Stored, key string) bool {
	for _, v := range vars {
		if v.Key == key {
			return true
		}
	}
	return false
}

// Delete removes a variable.
func (s *Service) Delete(ctx context.Context, p authz.Principal, appID uuid.UUID, rawEnv, key string) error {
	if err := authz.Require(p, authz.ApplicationsWrite); err != nil {
		return err
	}
	env, err := s.environment(ctx, appID, rawEnv)
	if err != nil {
		return err
	}
	err = s.store.DeleteVariable(ctx, appID, env, key)
	if errors.Is(err, envvar.ErrNotFound) {
		return apperror.New(apperror.KindNotFound, "Variable introuvable.")
	}
	if err == nil {
		s.logger.InfoContext(ctx, "environment variable deleted", "application_id", appID, "environment", env, "key", key, "user_id", p.UserID)
	}
	return err
}

// Resolve returns every variable of an environment with secrets decrypted,
// for injection at deployment time (Worker only, never exposed by the API).
func (s *Service) Resolve(ctx context.Context, appID uuid.UUID, env application.Environment) (map[string]string, error) {
	values, _, err := s.ResolveWithSecrets(ctx, appID, env)
	return values, err
}

// ResolveWithSecrets is Resolve plus the decrypted secret values, which the
// pipeline masks in its logs.
func (s *Service) ResolveWithSecrets(ctx context.Context, appID uuid.UUID, env application.Environment) (map[string]string, []string, error) {
	stored, err := s.store.ListVariables(ctx, appID, env)
	if err != nil {
		return nil, nil, err
	}
	out := make(map[string]string, len(stored))
	var secrets []string
	for _, v := range stored {
		if !v.IsSecret {
			if v.Value != nil {
				out[v.Key] = *v.Value
			}
			continue
		}
		plain, err := s.cipher.Decrypt(v.Encrypted, envvar.SecretContext(appID, string(env), v.Key))
		if err != nil {
			return nil, nil, fmt.Errorf("decrypt variable %s: %w", v.Key, err)
		}
		out[v.Key] = string(plain)
		secrets = append(secrets, string(plain))
	}
	return out, secrets, nil
}
