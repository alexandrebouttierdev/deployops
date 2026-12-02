// Package apps manages applications and their logical environments
// (ADR-007).
package apps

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
	"deployops/internal/domain/git"
	"deployops/internal/usecase/gitconn"
)

// Store persists applications.
type Store interface {
	CreateApplication(ctx context.Context, app application.Application, connectionID uuid.UUID, repo git.Repository) (application.Application, error)
	GetApplication(ctx context.Context, id uuid.UUID) (application.Application, error)
	ListApplications(ctx context.Context, f application.Filter) (application.List, error)
	UpdateApplication(ctx context.Context, app application.Application) (application.Application, error)
	DeleteApplication(ctx context.Context, id uuid.UUID) error
	PutEnvironment(ctx context.Context, appID uuid.UUID, env application.EnvironmentConfig) (application.Application, error)
	DeleteEnvironment(ctx context.Context, appID uuid.UUID, env application.Environment) error
}

// GitClients gives access to the provider client of a Git connection.
type GitClients interface {
	Client(ctx context.Context, connectionID uuid.UUID) (git.Connection, gitconn.Provider, error)
}

// Service is the application use case.
type Service struct {
	store  Store
	git    GitClients
	logger *slog.Logger
	now    func() time.Time
}

// NewService assembles the use case. now may be nil.
func NewService(store Store, gitClients GitClients, logger *slog.Logger, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{store: store, git: gitClients, logger: logger, now: now}
}

var errNotFound = apperror.New(apperror.KindNotFound, "Application introuvable.")

// EnvironmentInput configures one environment.
type EnvironmentInput struct {
	Environment string
	Branch      string
	AutoDeploy  bool
}

// CreateInput describes a new application.
type CreateInput struct {
	Name                 string
	Slug                 string
	Description          string
	GitConnectionID      uuid.UUID
	RepositoryExternalID string
	BuildContext         string
	DockerfilePath       string
	ContainerPort        int
	HealthCheckPath      string
	// Environments defaults to production on the repository default branch.
	Environments []EnvironmentInput
}

// Create validates the input, checks the repository and branches with the
// provider, and stores the application.
func (s *Service) Create(ctx context.Context, p authz.Principal, in CreateInput) (application.Application, error) {
	if err := authz.Require(p, authz.ApplicationsWrite); err != nil {
		return application.Application{}, err
	}
	app, err := s.validateCommon(in.Name, in.Description, in.BuildContext, in.DockerfilePath, in.ContainerPort, in.HealthCheckPath)
	if err != nil {
		return application.Application{}, err
	}
	if in.Slug == "" {
		in.Slug = application.SlugFromName(app.Name)
	}
	if app.Slug, err = application.ValidateSlug(in.Slug); err != nil {
		return application.Application{}, err
	}
	envs, err := parseEnvironments(in.Environments)
	if err != nil {
		return application.Application{}, err
	}
	if in.GitConnectionID == uuid.Nil || in.RepositoryExternalID == "" {
		return application.Application{}, apperror.New(apperror.KindValidation, "La requête est invalide.",
			apperror.Detail{Field: "repository_external_id", Message: "Choisissez une connexion Git et un dépôt."})
	}

	conn, client, err := s.git.Client(ctx, in.GitConnectionID)
	if err != nil {
		if e, ok := apperror.As(err); ok && e.Kind == apperror.KindNotFound {
			return application.Application{}, apperror.New(apperror.KindValidation, "La requête est invalide.",
				apperror.Detail{Field: "git_connection_id", Message: "Connexion Git introuvable."})
		}
		return application.Application{}, err
	}
	repo, err := client.GetRepository(ctx, in.RepositoryExternalID)
	if errors.Is(err, git.ErrNotFound) {
		return application.Application{}, apperror.New(apperror.KindValidation, "La requête est invalide.",
			apperror.Detail{Field: "repository_external_id", Message: "Dépôt introuvable ou inaccessible avec cette connexion."})
	}
	if err != nil {
		return application.Application{}, gitconn.ProviderError(conn.Provider, err)
	}
	if len(envs) == 0 {
		if repo.DefaultBranch == "" {
			return application.Application{}, apperror.New(apperror.KindValidation, "La requête est invalide.",
				apperror.Detail{Field: "environments", Message: "Le dépôt est vide : indiquez la branche à déployer."})
		}
		envs = []application.EnvironmentConfig{{Environment: application.Production, Branch: repo.DefaultBranch}}
	}
	for i, env := range envs {
		if err := checkBranch(ctx, conn, client, repo.ExternalID, env.Branch, fmt.Sprintf("environments[%d].branch", i)); err != nil {
			return application.Application{}, err
		}
	}

	app.Environments = envs
	app.CreatedBy = p.UserID
	created, err := s.store.CreateApplication(ctx, app, conn.ID, repo)
	if errors.Is(err, application.ErrSlugTaken) {
		return application.Application{}, apperror.New(apperror.KindConflict, "Cet identifiant est déjà utilisé par une autre application.",
			apperror.Detail{Field: "slug", Message: "Choisissez un autre identifiant."})
	}
	if err != nil {
		return application.Application{}, err
	}
	s.logger.InfoContext(ctx, "application created", "application_id", created.ID, "slug", created.Slug, "repository", repo.FullName, "user_id", p.UserID)
	return created, nil
}

func (s *Service) validateCommon(name, description, buildContext, dockerfile string, port int, health string) (application.Application, error) {
	var app application.Application
	var errs []apperror.Detail
	collect := func(err error) {
		if e, ok := apperror.As(err); ok {
			errs = append(errs, e.Details...)
		}
	}
	var err error
	if app.Name, err = application.ValidateName(name); err != nil {
		collect(err)
	}
	if app.Description, err = application.ValidateDescription(description); err != nil {
		collect(err)
	}
	if app.BuildContext, err = application.CleanRelativePath("build_context", buildContext, "."); err != nil {
		collect(err)
	}
	if app.DockerfilePath, err = application.CleanRelativePath("dockerfile_path", dockerfile, "Dockerfile"); err != nil {
		collect(err)
	}
	if err = application.ValidatePort(port); err != nil {
		collect(err)
	}
	app.ContainerPort = port
	if app.HealthCheckPath, err = application.ValidateHealthCheckPath(health); err != nil {
		collect(err)
	}
	if len(errs) > 0 {
		return application.Application{}, apperror.New(apperror.KindValidation, "La requête est invalide.", errs...)
	}
	return app, nil
}

func parseEnvironments(in []EnvironmentInput) ([]application.EnvironmentConfig, error) {
	seen := map[application.Environment]bool{}
	out := make([]application.EnvironmentConfig, 0, len(in))
	for i, e := range in {
		env, err := application.ParseEnvironment(e.Environment)
		if err != nil {
			return nil, renameField(err, fmt.Sprintf("environments[%d].environment", i))
		}
		if seen[env] {
			return nil, apperror.New(apperror.KindValidation, "La requête est invalide.",
				apperror.Detail{Field: fmt.Sprintf("environments[%d].environment", i), Message: "Environnement en double."})
		}
		seen[env] = true
		branch, err := application.ValidateBranch(fmt.Sprintf("environments[%d].branch", i), e.Branch)
		if err != nil {
			return nil, err
		}
		out = append(out, application.EnvironmentConfig{Environment: env, Branch: branch, AutoDeploy: e.AutoDeploy})
	}
	return out, nil
}

func renameField(err error, field string) error {
	if e, ok := apperror.As(err); ok && len(e.Details) == 1 {
		return apperror.New(e.Kind, e.Message, apperror.Detail{Field: field, Message: e.Details[0].Message})
	}
	return err
}

// checkBranch verifies that branch exists in the repository.
func checkBranch(ctx context.Context, conn git.Connection, client gitconn.Provider, repoID, branch, field string) error {
	_, err := client.GetCommit(ctx, repoID, branch)
	if errors.Is(err, git.ErrNotFound) {
		return apperror.New(apperror.KindValidation, "La requête est invalide.",
			apperror.Detail{Field: field, Message: fmt.Sprintf("La branche %q n'existe pas dans le dépôt.", branch)})
	}
	if err != nil {
		return gitconn.ProviderError(conn.Provider, err)
	}
	return nil
}

// Get returns one application.
func (s *Service) Get(ctx context.Context, p authz.Principal, id uuid.UUID) (application.Application, error) {
	if err := authz.Require(p, authz.ApplicationsRead); err != nil {
		return application.Application{}, err
	}
	return s.get(ctx, id)
}

func (s *Service) get(ctx context.Context, id uuid.UUID) (application.Application, error) {
	app, err := s.store.GetApplication(ctx, id)
	if errors.Is(err, application.ErrNotFound) {
		return application.Application{}, errNotFound
	}
	return app, err
}

// List returns a page of applications.
func (s *Service) List(ctx context.Context, p authz.Principal, f application.Filter) (application.List, error) {
	if err := authz.Require(p, authz.ApplicationsRead); err != nil {
		return application.List{}, err
	}
	return s.store.ListApplications(ctx, f.Normalize())
}

// UpdateInput changes the fields that are set (nil = unchanged).
type UpdateInput struct {
	Name            *string
	Description     *string
	BuildContext    *string
	DockerfilePath  *string
	ContainerPort   *int
	HealthCheckPath *string
}

// Update changes editable fields. The slug and repository are immutable.
func (s *Service) Update(ctx context.Context, p authz.Principal, id uuid.UUID, in UpdateInput) (application.Application, error) {
	if err := authz.Require(p, authz.ApplicationsWrite); err != nil {
		return application.Application{}, err
	}
	cur, err := s.get(ctx, id)
	if err != nil {
		return application.Application{}, err
	}
	pick := func(v *string, def string) string {
		if v != nil {
			return *v
		}
		return def
	}
	port := cur.ContainerPort
	if in.ContainerPort != nil {
		port = *in.ContainerPort
	}
	next, err := s.validateCommon(pick(in.Name, cur.Name), pick(in.Description, cur.Description),
		pick(in.BuildContext, cur.BuildContext), pick(in.DockerfilePath, cur.DockerfilePath), port,
		pick(in.HealthCheckPath, cur.HealthCheckPath))
	if err != nil {
		return application.Application{}, err
	}
	next.ID, next.UpdatedAt = id, s.now().UTC()
	updated, err := s.store.UpdateApplication(ctx, next)
	if errors.Is(err, application.ErrNotFound) {
		return application.Application{}, errNotFound
	}
	return updated, err
}

// Delete removes an application and its environments.
func (s *Service) Delete(ctx context.Context, p authz.Principal, id uuid.UUID) error {
	if err := authz.Require(p, authz.ApplicationsWrite); err != nil {
		return err
	}
	err := s.store.DeleteApplication(ctx, id)
	if errors.Is(err, application.ErrNotFound) {
		return errNotFound
	}
	if err == nil {
		s.logger.InfoContext(ctx, "application deleted", "application_id", id, "user_id", p.UserID)
	}
	return err
}

// PutEnvironment creates or updates an environment after checking its
// branch with the provider.
func (s *Service) PutEnvironment(ctx context.Context, p authz.Principal, id uuid.UUID, environment string, in EnvironmentInput) (application.Application, error) {
	if err := authz.Require(p, authz.ApplicationsWrite); err != nil {
		return application.Application{}, err
	}
	env, err := application.ParseEnvironment(environment)
	if err != nil {
		return application.Application{}, errNotFound
	}
	branch, err := application.ValidateBranch("branch", in.Branch)
	if err != nil {
		return application.Application{}, err
	}
	app, err := s.get(ctx, id)
	if err != nil {
		return application.Application{}, err
	}
	conn, client, err := s.git.Client(ctx, app.Repository.GitConnectionID)
	if err != nil {
		return application.Application{}, err
	}
	if err := checkBranch(ctx, conn, client, app.Repository.ExternalID, branch, "branch"); err != nil {
		return application.Application{}, err
	}
	updated, err := s.store.PutEnvironment(ctx, id, application.EnvironmentConfig{
		Environment: env, Branch: branch, AutoDeploy: in.AutoDeploy, UpdatedAt: s.now().UTC(),
	})
	if errors.Is(err, application.ErrNotFound) {
		return application.Application{}, errNotFound
	}
	return updated, err
}

// DeleteEnvironment removes an environment; the last one cannot be removed.
func (s *Service) DeleteEnvironment(ctx context.Context, p authz.Principal, id uuid.UUID, environment string) error {
	if err := authz.Require(p, authz.ApplicationsWrite); err != nil {
		return err
	}
	env, err := application.ParseEnvironment(environment)
	if err != nil {
		return apperror.New(apperror.KindNotFound, "Environnement introuvable.")
	}
	err = s.store.DeleteEnvironment(ctx, id, env)
	switch {
	case errors.Is(err, application.ErrNotFound):
		return errNotFound
	case errors.Is(err, application.ErrEnvironmentNotFound):
		return apperror.New(apperror.KindNotFound, "Environnement introuvable.")
	case errors.Is(err, application.ErrLastEnvironment):
		return apperror.Wrap(apperror.KindConflict, "Une application garde au moins un environnement.", err)
	}
	return err
}
