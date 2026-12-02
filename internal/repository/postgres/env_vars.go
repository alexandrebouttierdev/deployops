package postgres

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"deployops/internal/domain/application"
	"deployops/internal/domain/envvar"
	"deployops/internal/repository/postgres/sqlcgen"
)

// EnvVars persists environment variables.
type EnvVars struct {
	q *sqlcgen.Queries
}

// NewEnvVars returns the environment variable repository.
func NewEnvVars(pool *pgxpool.Pool) *EnvVars {
	return &EnvVars{q: sqlcgen.New(pool)}
}

// EnvironmentExists reports whether the application has this environment.
func (r *EnvVars) EnvironmentExists(ctx context.Context, appID uuid.UUID, env application.Environment) (bool, error) {
	ok, err := r.q.ApplicationEnvironmentExists(ctx, sqlcgen.ApplicationEnvironmentExistsParams{ApplicationID: appID, Environment: string(env)})
	if err != nil {
		return false, fmt.Errorf("check environment: %w", err)
	}
	return ok, nil
}

// ListVariables returns the variables of an environment, by key.
func (r *EnvVars) ListVariables(ctx context.Context, appID uuid.UUID, env application.Environment) ([]envvar.Stored, error) {
	rows, err := r.q.ListEnvVars(ctx, sqlcgen.ListEnvVarsParams{ApplicationID: appID, Environment: string(env)})
	if err != nil {
		return nil, fmt.Errorf("list variables: %w", err)
	}
	out := make([]envvar.Stored, 0, len(rows))
	for _, row := range rows {
		out = append(out, toStoredVar(row))
	}
	return out, nil
}

// UpsertVariable creates or replaces a variable.
func (r *EnvVars) UpsertVariable(ctx context.Context, appID uuid.UUID, env application.Environment, v envvar.Stored) (envvar.Stored, error) {
	row, err := r.q.UpsertEnvVar(ctx, sqlcgen.UpsertEnvVarParams{
		ApplicationID: appID, Environment: string(env), Key: v.Key, Value: v.Value,
		EncryptedValue: v.Encrypted, IsSecret: v.IsSecret, At: v.UpdatedAt,
	})
	if pgErrCode(err) == pgForeignKeyViolation {
		return envvar.Stored{}, envvar.ErrEnvironmentNotFound
	}
	if err != nil {
		return envvar.Stored{}, fmt.Errorf("upsert variable: %w", err)
	}
	return toStoredVar(row), nil
}

// DeleteVariable removes a variable.
func (r *EnvVars) DeleteVariable(ctx context.Context, appID uuid.UUID, env application.Environment, key string) error {
	n, err := r.q.DeleteEnvVar(ctx, sqlcgen.DeleteEnvVarParams{ApplicationID: appID, Environment: string(env), Key: key})
	if err != nil {
		return fmt.Errorf("delete variable: %w", err)
	}
	if n == 0 {
		return envvar.ErrNotFound
	}
	return nil
}

func toStoredVar(row sqlcgen.ApplicationEnvVar) envvar.Stored {
	return envvar.Stored{Key: row.Key, Value: row.Value, Encrypted: row.EncryptedValue, IsSecret: row.IsSecret, UpdatedAt: row.UpdatedAt}
}
