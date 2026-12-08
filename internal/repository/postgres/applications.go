package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"deployops/internal/domain/application"
	"deployops/internal/domain/git"
	"deployops/internal/repository/postgres/sqlcgen"
)

// Applications persists applications and their environments.
type Applications struct {
	pool *pgxpool.Pool
	q    *sqlcgen.Queries
}

// NewApplications returns the application repository.
func NewApplications(pool *pgxpool.Pool) *Applications {
	return &Applications{pool: pool, q: sqlcgen.New(pool)}
}

// CreateApplication records the repository (if new), the application and
// its environments in one transaction.
func (r *Applications) CreateApplication(ctx context.Context, app application.Application, connectionID uuid.UUID, repo git.Repository) (application.Application, error) {
	var id uuid.UUID
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		q := r.q.WithTx(tx)
		repoRow, err := q.UpsertRepository(ctx, sqlcgen.UpsertRepositoryParams{
			GitConnectionID: connectionID, ExternalID: repo.ExternalID, FullName: repo.FullName,
			DefaultBranch: repo.DefaultBranch, CloneUrl: repo.CloneURL, WebUrl: repo.WebURL,
		})
		if err != nil {
			return fmt.Errorf("upsert repository: %w", err)
		}
		row, err := q.CreateApplication(ctx, sqlcgen.CreateApplicationParams{
			Slug: app.Slug, Name: app.Name, Description: app.Description, RepositoryID: repoRow.ID,
			BuildContext: app.BuildContext, DockerfilePath: app.DockerfilePath,
			ContainerPort: int32(app.ContainerPort), HealthCheckPath: app.HealthCheckPath,
			CreatedBy: uuid.NullUUID{UUID: app.CreatedBy, Valid: app.CreatedBy != uuid.Nil},
		})
		if pgErrCode(err) == pgUniqueViolation {
			return application.ErrSlugTaken
		}
		if err != nil {
			return fmt.Errorf("insert application: %w", err)
		}
		id = row.ID
		for _, env := range app.Environments {
			if err := q.UpsertApplicationEnvironment(ctx, sqlcgen.UpsertApplicationEnvironmentParams{
				ApplicationID: id, Environment: string(env.Environment), Branch: env.Branch, AutoDeploy: env.AutoDeploy, At: row.CreatedAt,
			}); err != nil {
				return fmt.Errorf("insert environment %s: %w", env.Environment, err)
			}
		}
		return nil
	})
	if err != nil {
		return application.Application{}, err
	}
	return r.GetApplication(ctx, id)
}

// GetApplication returns an application with its repository and environments.
func (r *Applications) GetApplication(ctx context.Context, id uuid.UUID) (application.Application, error) {
	row, err := r.q.GetApplication(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return application.Application{}, application.ErrNotFound
	}
	if err != nil {
		return application.Application{}, fmt.Errorf("get application: %w", err)
	}
	apps := []application.Application{toApplication(sqlcgen.ListApplicationsRow(row))}
	if err := r.attachEnvironments(ctx, apps); err != nil {
		return application.Application{}, err
	}
	return apps[0], nil
}

// ListApplications returns one page of applications and the total count.
func (r *Applications) ListApplications(ctx context.Context, f application.Filter) (application.List, error) {
	total, err := r.q.CountApplications(ctx, f.Search)
	if err != nil {
		return application.List{}, fmt.Errorf("count applications: %w", err)
	}
	rows, err := r.q.ListApplications(ctx, sqlcgen.ListApplicationsParams{
		Search: f.Search, PageLimit: int32(f.PerPage), PageOffset: int32((f.Page - 1) * f.PerPage),
	})
	if err != nil {
		return application.List{}, fmt.Errorf("list applications: %w", err)
	}
	out := application.List{Items: make([]application.Application, 0, len(rows)), Total: int(total)}
	for _, row := range rows {
		out.Items = append(out.Items, toApplication(row))
	}
	if err := r.attachEnvironments(ctx, out.Items); err != nil {
		return application.List{}, err
	}
	return out, nil
}

// UpdateApplication stores the editable fields of app.
func (r *Applications) UpdateApplication(ctx context.Context, app application.Application) (application.Application, error) {
	_, err := r.q.UpdateApplication(ctx, sqlcgen.UpdateApplicationParams{
		ID: app.ID, Name: app.Name, Description: app.Description, BuildContext: app.BuildContext,
		DockerfilePath: app.DockerfilePath, ContainerPort: int32(app.ContainerPort),
		HealthCheckPath: app.HealthCheckPath, UpdatedAt: app.UpdatedAt,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return application.Application{}, application.ErrNotFound
	}
	if err != nil {
		return application.Application{}, fmt.Errorf("update application: %w", err)
	}
	return r.GetApplication(ctx, app.ID)
}

// DeleteApplication deletes an application, its environments (cascade) and
// its repository when no other application uses it.
func (r *Applications) DeleteApplication(ctx context.Context, id uuid.UUID) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		q := r.q.WithTx(tx)
		repoID, err := q.DeleteApplication(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return application.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("delete application: %w", err)
		}
		if err := q.DeleteRepositoryIfUnused(ctx, repoID); err != nil {
			return fmt.Errorf("delete unused repository: %w", err)
		}
		return nil
	})
}

// PutEnvironment creates or updates one environment of an application.
func (r *Applications) PutEnvironment(ctx context.Context, appID uuid.UUID, env application.EnvironmentConfig) (application.Application, error) {
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		q := r.q.WithTx(tx)
		if _, err := q.LockApplication(ctx, appID); errors.Is(err, pgx.ErrNoRows) {
			return application.ErrNotFound
		} else if err != nil {
			return fmt.Errorf("lock application: %w", err)
		}
		retiring, err := q.EnvironmentIsRetiring(ctx, sqlcgen.EnvironmentIsRetiringParams{
			ApplicationID: appID, Environment: string(env.Environment),
		})
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return fmt.Errorf("environment retirement: %w", err)
		case retiring:
			return application.ErrEnvironmentNotFound
		}
		return q.UpsertApplicationEnvironment(ctx, sqlcgen.UpsertApplicationEnvironmentParams{
			ApplicationID: appID, Environment: string(env.Environment), Branch: env.Branch, AutoDeploy: env.AutoDeploy, At: env.UpdatedAt,
		})
	})
	if err != nil {
		return application.Application{}, err
	}
	return r.GetApplication(ctx, appID)
}

// DeleteEnvironment removes an environment, refusing to remove the last one.
func (r *Applications) DeleteEnvironment(ctx context.Context, appID uuid.UUID, env application.Environment) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		q := r.q.WithTx(tx)
		if _, err := q.LockApplication(ctx, appID); errors.Is(err, pgx.ErrNoRows) {
			return application.ErrNotFound
		} else if err != nil {
			return fmt.Errorf("lock application: %w", err)
		}
		n, err := q.CountApplicationEnvironments(ctx, appID)
		if err != nil {
			return fmt.Errorf("count environments: %w", err)
		}
		deleted, err := q.DeleteApplicationEnvironment(ctx, sqlcgen.DeleteApplicationEnvironmentParams{ApplicationID: appID, Environment: string(env)})
		switch {
		case err != nil:
			return fmt.Errorf("delete environment: %w", err)
		case deleted == 0:
			return application.ErrEnvironmentNotFound
		case n <= 1:
			return application.ErrLastEnvironment // rolls the deletion back
		}
		return nil
	})
}

func (r *Applications) attachEnvironments(ctx context.Context, apps []application.Application) error {
	if len(apps) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(apps))
	index := make(map[uuid.UUID]int, len(apps))
	for i, a := range apps {
		ids[i], index[a.ID] = a.ID, i
	}
	rows, err := r.q.ListApplicationEnvironments(ctx, ids)
	if err != nil {
		return fmt.Errorf("list environments: %w", err)
	}
	for _, row := range rows {
		i := index[row.ApplicationID]
		apps[i].Environments = append(apps[i].Environments, application.EnvironmentConfig{
			Environment: application.Environment(row.Environment), Branch: row.Branch, AutoDeploy: row.AutoDeploy, UpdatedAt: row.UpdatedAt,
		})
	}
	return nil
}

func toApplication(row sqlcgen.ListApplicationsRow) application.Application {
	return application.Application{
		ID: row.ID, Slug: row.Slug, Name: row.Name, Description: row.Description,
		RepositoryID: row.RepositoryID,
		Repository: application.Repository{
			GitConnectionID: row.GitConnectionID, ExternalID: row.RepositoryExternalID,
			FullName: row.RepositoryFullName, DefaultBranch: row.RepositoryDefaultBranch, WebURL: row.RepositoryWebUrl,
			CloneURL: row.RepositoryCloneUrl,
		},
		BuildContext: row.BuildContext, DockerfilePath: row.DockerfilePath,
		ContainerPort: int(row.ContainerPort), HealthCheckPath: row.HealthCheckPath,
		CreatedBy: row.CreatedBy.UUID, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
		RetiringAt: row.RetiringAt, Environments: []application.EnvironmentConfig{},
	}
}
