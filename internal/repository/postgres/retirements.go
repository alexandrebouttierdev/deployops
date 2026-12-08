package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"deployops/internal/domain/application"
	"deployops/internal/repository/postgres/sqlcgen"
)

func toRetirement(row sqlcgen.TargetRetirement) application.Retirement {
	env := application.Environment(row.Environment)
	return application.Retirement{
		ID: row.ID, ApplicationID: row.ApplicationID, Environment: env,
		Slug: row.Slug, Project: application.ComposeProject(row.Slug, env), CreatedAt: row.CreatedAt,
	}
}

// RequestApplicationRetirement keeps the application row, and therefore its
// slug, until every environment's runtime has been stopped.
func (r *Applications) RequestApplicationRetirement(ctx context.Context, id uuid.UUID, at time.Time) ([]application.Retirement, error) {
	var out []application.Retirement
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		q := r.q.WithTx(tx)
		if _, err := q.LockApplication(ctx, id); errors.Is(err, pgx.ErrNoRows) {
			return application.ErrNotFound
		} else if err != nil {
			return fmt.Errorf("lock application: %w", err)
		}
		marked, err := q.MarkApplicationRetiring(ctx, sqlcgen.MarkApplicationRetiringParams{ID: id, At: at})
		if errors.Is(err, pgx.ErrNoRows) {
			return application.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("mark application retiring: %w", err)
		}
		envs, err := q.ListLiveEnvironments(ctx, id)
		if err != nil {
			return fmt.Errorf("list environments: %w", err)
		}
		if len(envs) == 0 {
			// Pending retirements of environments deleted earlier still have
			// to stop their projects. The last one releases the slug.
			n, err := q.CountTargetRetirements(ctx, id)
			if err != nil {
				return fmt.Errorf("count retirements: %w", err)
			}
			if n == 0 {
				if _, err := q.DeleteRetiredApplication(ctx, id); err != nil {
					return fmt.Errorf("delete application without environment: %w", err)
				}
			}
			return nil
		}
		for _, env := range envs {
			n, err := q.MarkEnvironmentRetiring(ctx, sqlcgen.MarkEnvironmentRetiringParams{
				ApplicationID: id, Environment: env, At: at,
			})
			if err != nil {
				return fmt.Errorf("mark environment retiring: %w", err)
			}
			if n == 0 {
				return fmt.Errorf("mark environment %s retiring: not updated", env)
			}
			row, err := q.InsertTargetRetirement(ctx, sqlcgen.InsertTargetRetirementParams{
				ApplicationID: id, Environment: env, Slug: marked.Slug, At: at,
			})
			if err != nil {
				return fmt.Errorf("insert retirement: %w", err)
			}
			out = append(out, toRetirement(row))
		}
		return nil
	})
	return out, err
}

// RequestEnvironmentRetirement retires one environment. The last live
// environment of an application cannot be retired on its own.
func (r *Applications) RequestEnvironmentRetirement(ctx context.Context, appID uuid.UUID, env application.Environment, at time.Time) (application.Retirement, error) {
	var out application.Retirement
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		q := r.q.WithTx(tx)
		if _, err := q.LockApplication(ctx, appID); errors.Is(err, pgx.ErrNoRows) {
			return application.ErrNotFound
		} else if err != nil {
			return fmt.Errorf("lock application: %w", err)
		}
		appRetiring, err := q.ApplicationIsRetiring(ctx, appID)
		if errors.Is(err, pgx.ErrNoRows) {
			return application.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("application retirement: %w", err)
		}
		if appRetiring {
			return application.ErrNotFound
		}
		envs, err := q.ListLiveEnvironments(ctx, appID)
		if err != nil {
			return fmt.Errorf("list environments: %w", err)
		}
		live := false
		for _, name := range envs {
			if name == string(env) {
				live = true
				break
			}
		}
		if !live {
			return application.ErrEnvironmentNotFound
		}
		if len(envs) <= 1 {
			return application.ErrLastEnvironment
		}
		app, err := q.GetApplication(ctx, appID)
		if err != nil {
			return fmt.Errorf("get application: %w", err)
		}
		n, err := q.MarkEnvironmentRetiring(ctx, sqlcgen.MarkEnvironmentRetiringParams{
			ApplicationID: appID, Environment: string(env), At: at,
		})
		if err != nil {
			return fmt.Errorf("mark environment retiring: %w", err)
		}
		if n == 0 {
			return application.ErrEnvironmentNotFound
		}
		row, err := q.InsertTargetRetirement(ctx, sqlcgen.InsertTargetRetirementParams{
			ApplicationID: appID, Environment: string(env), Slug: app.Slug, At: at,
		})
		if err != nil {
			return fmt.Errorf("insert retirement: %w", err)
		}
		out = toRetirement(row)
		return nil
	})
	return out, err
}

// GetRetirement returns one pending retirement.
func (r *Applications) GetRetirement(ctx context.Context, id uuid.UUID) (application.Retirement, error) {
	row, err := r.q.GetTargetRetirement(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return application.Retirement{}, application.ErrNotFound
	}
	if err != nil {
		return application.Retirement{}, fmt.Errorf("get retirement: %w", err)
	}
	return toRetirement(row), nil
}

// ListRetirements returns every retirement still pending, oldest first.
func (r *Applications) ListRetirements(ctx context.Context) ([]application.Retirement, error) {
	rows, err := r.q.ListTargetRetirements(ctx)
	if err != nil {
		return nil, fmt.Errorf("list retirements: %w", err)
	}
	out := make([]application.Retirement, 0, len(rows))
	for _, row := range rows {
		out = append(out, toRetirement(row))
	}
	return out, nil
}

// FinishRetirement drops the environment after its runtime has been stopped.
// The application row, and its slug, go with the last retirement of an
// application that was itself retired.
func (r *Applications) FinishRetirement(ctx context.Context, id uuid.UUID) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		q := r.q.WithTx(tx)
		row, err := q.DeleteTargetRetirement(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return application.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("delete retirement: %w", err)
		}
		if err := q.DeleteRetiredEnvironment(ctx, sqlcgen.DeleteRetiredEnvironmentParams{
			ApplicationID: row.ApplicationID, Environment: row.Environment,
		}); err != nil {
			return fmt.Errorf("delete environment: %w", err)
		}
		n, err := q.CountTargetRetirements(ctx, row.ApplicationID)
		if err != nil {
			return fmt.Errorf("count retirements: %w", err)
		}
		if n > 0 {
			return nil
		}
		if _, err := q.DeleteRetiredApplication(ctx, row.ApplicationID); err != nil {
			return fmt.Errorf("delete retired application: %w", err)
		}
		return nil
	})
}
