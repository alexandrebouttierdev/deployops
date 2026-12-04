package pipeline

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/application"
	"deployops/internal/domain/authz"
	"deployops/internal/domain/deployment"
	"deployops/internal/domain/git"
	"deployops/internal/domain/webhook"
	"deployops/internal/usecase/gitconn"
)

var errDeploymentNotFound = apperror.New(apperror.KindNotFound, "Déploiement introuvable.")

// fullSHA matches SHA-1 and SHA-256 commit identifiers.
var fullSHA = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// create persists a queued deployment, then queues it (ADR-003): a queue
// failure leaves it queued for the reconciler.
func (s *Service) create(ctx context.Context, d deployment.Deployment) (deployment.Deployment, error) {
	d.ID = uuid.New()
	d.Status = deployment.Queued
	d.QueuedAt = s.now()
	d.Steps = deployment.PlannedSteps(d.Trigger)
	created, err := s.store.Create(ctx, d)
	if err != nil {
		return deployment.Deployment{}, err
	}
	if err := s.queue.EnqueueDeployment(ctx, created.ID); err != nil {
		s.logger.WarnContext(ctx, "deployment queued in database only, the reconciler will retry", "deployment_id", created.ID, "error", err)
	}
	s.logger.InfoContext(ctx, "deployment created", "deployment_id", created.ID, "application_id", d.ApplicationID,
		"environment", d.Environment, "trigger", d.Trigger, "commit", d.CommitSHA)
	return created, nil
}

func (s *Service) application(ctx context.Context, appID uuid.UUID, rawEnv string) (application.Application, application.EnvironmentConfig, error) {
	app, err := s.apps.GetApplication(ctx, appID)
	if errors.Is(err, application.ErrNotFound) {
		return application.Application{}, application.EnvironmentConfig{}, apperror.New(apperror.KindNotFound, "Application introuvable.")
	}
	if err != nil {
		return application.Application{}, application.EnvironmentConfig{}, err
	}
	env, err := application.ParseEnvironment(rawEnv)
	if err != nil {
		return application.Application{}, application.EnvironmentConfig{}, apperror.New(apperror.KindNotFound, "Environnement introuvable.")
	}
	for _, e := range app.Environments {
		if e.Environment == env {
			return app, e, nil
		}
	}
	return application.Application{}, application.EnvironmentConfig{}, apperror.New(apperror.KindNotFound, "Environnement non configuré pour cette application.")
}

// Deploy starts a deployment of the head of the environment branch.
func (s *Service) Deploy(ctx context.Context, p authz.Principal, appID uuid.UUID, rawEnv string) (deployment.Deployment, error) {
	if err := authz.Require(p, authz.DeploymentsTrigger); err != nil {
		return deployment.Deployment{}, err
	}
	app, env, err := s.application(ctx, appID, rawEnv)
	if err != nil {
		return deployment.Deployment{}, err
	}
	conn, client, err := s.git.Client(ctx, app.Repository.GitConnectionID)
	if err != nil {
		return deployment.Deployment{}, err
	}
	commit, err := client.GetCommit(ctx, app.Repository.ExternalID, env.Branch)
	if errors.Is(err, git.ErrNotFound) {
		return deployment.Deployment{}, apperror.New(apperror.KindConflict, fmt.Sprintf("La branche %q n'existe plus dans le dépôt.", env.Branch))
	}
	if err != nil {
		return deployment.Deployment{}, gitconn.ProviderError(conn.Provider, err)
	}
	if !fullSHA.MatchString(commit.SHA) {
		return deployment.Deployment{}, apperror.New(apperror.KindUnavailable, "Le fournisseur Git a renvoyé un identifiant de commit inattendu.")
	}
	return s.create(ctx, deployment.Deployment{
		ApplicationID: app.ID, Environment: env.Environment, Trigger: deployment.TriggerManual, TriggeredBy: p.UserID,
		Branch: env.Branch, CommitSHA: commit.SHA, CommitMessage: firstLine(commit.Message), Config: deployment.ConfigOf(app),
	})
}

// Redeploy deploys again the image and configuration of a successful
// deployment, without building (§13.4). Current variables are used.
func (s *Service) Redeploy(ctx context.Context, p authz.Principal, sourceID uuid.UUID) (deployment.Deployment, error) {
	if err := authz.Require(p, authz.DeploymentsTrigger); err != nil {
		return deployment.Deployment{}, err
	}
	src, err := s.store.Get(ctx, sourceID)
	if errors.Is(err, deployment.ErrNotFound) {
		return deployment.Deployment{}, errDeploymentNotFound
	}
	if err != nil {
		return deployment.Deployment{}, err
	}
	if src.Status != deployment.Succeeded || src.ImageDigest == "" {
		return deployment.Deployment{}, apperror.New(apperror.KindConflict, "Seul un déploiement réussi peut être redéployé.")
	}
	d, err := s.create(ctx, deployment.Deployment{
		ApplicationID: src.ApplicationID, Environment: src.Environment, Trigger: deployment.TriggerRedeploy,
		TriggeredBy: p.UserID, SourceDeploymentID: src.ID, Branch: src.Branch, CommitSHA: src.CommitSHA,
		CommitMessage: src.CommitMessage, ImageRef: src.ImageRef, ImageDigest: src.ImageDigest, Config: src.Config,
	})
	if errors.Is(err, application.ErrEnvironmentNotFound) {
		return deployment.Deployment{}, apperror.New(apperror.KindConflict, "L'environnement de ce déploiement n'existe plus.")
	}
	return d, err
}

// FromDelivery creates the deployments of an accepted webhook delivery.
// Processing a delivery twice creates nothing more.
func (s *Service) FromDelivery(ctx context.Context, d webhook.Delivery) error {
	app, err := s.apps.GetApplication(ctx, d.ApplicationID)
	if errors.Is(err, application.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, raw := range d.Environments {
		env, err := application.ParseEnvironment(raw)
		if err != nil {
			continue
		}
		_, err = s.create(ctx, deployment.Deployment{
			ApplicationID: app.ID, Environment: env, Trigger: deployment.TriggerWebhook, WebhookDeliveryID: d.ID,
			Branch: d.Ref, CommitSHA: d.CommitSHA, Config: deployment.ConfigOf(app),
		})
		switch {
		case errors.Is(err, deployment.ErrAlreadyCreated), errors.Is(err, application.ErrEnvironmentNotFound):
		case err != nil:
			return err
		}
	}
	return nil
}

// Cancel stops a deployment: a queued one is cancelled at once, a running
// one when the Worker notices.
func (s *Service) Cancel(ctx context.Context, p authz.Principal, id uuid.UUID) (deployment.Deployment, error) {
	if err := authz.Require(p, authz.DeploymentsTrigger); err != nil {
		return deployment.Deployment{}, err
	}
	st, err := s.store.RequestCancel(ctx, id, s.now())
	if errors.Is(err, deployment.ErrNotFound) {
		return deployment.Deployment{}, errDeploymentNotFound
	}
	if err != nil {
		return deployment.Deployment{}, err
	}
	switch {
	case st.Terminal():
		return deployment.Deployment{}, apperror.New(apperror.KindConflict, "Ce déploiement est déjà terminé.")
	case st == deployment.Queued:
		d, err := s.store.Get(ctx, id)
		if err != nil {
			return deployment.Deployment{}, err
		}
		if err := s.cancelQueued(ctx, d); err != nil {
			return deployment.Deployment{}, err
		}
	default:
		if err := s.queue.CancelDeployment(ctx, id); err != nil {
			s.logger.WarnContext(ctx, "cancel signal not delivered", "deployment_id", id, "error", err)
		}
	}
	s.logger.InfoContext(ctx, "deployment cancel requested", "deployment_id", id, "user_id", p.UserID)
	return s.store.Get(ctx, id)
}

// Get returns a deployment.
func (s *Service) Get(ctx context.Context, p authz.Principal, id uuid.UUID) (deployment.Deployment, error) {
	if err := authz.Require(p, authz.DeploymentsRead); err != nil {
		return deployment.Deployment{}, err
	}
	d, err := s.store.Get(ctx, id)
	if errors.Is(err, deployment.ErrNotFound) {
		return deployment.Deployment{}, errDeploymentNotFound
	}
	return d, err
}

// List returns the history of an application.
func (s *Service) List(ctx context.Context, p authz.Principal, f deployment.Filter) (deployment.List, error) {
	if err := authz.Require(p, authz.DeploymentsRead); err != nil {
		return deployment.List{}, err
	}
	if f.Environment != "" && !f.Environment.Valid() {
		return deployment.List{}, apperror.New(apperror.KindValidation, "Environnement inconnu.",
			apperror.Detail{Field: "environment", Message: "Valeurs possibles : development, staging, production."})
	}
	if _, err := s.apps.GetApplication(ctx, f.ApplicationID); errors.Is(err, application.ErrNotFound) {
		return deployment.List{}, apperror.New(apperror.KindNotFound, "Application introuvable.")
	} else if err != nil {
		return deployment.List{}, err
	}
	return s.store.List(ctx, f.Normalize())
}

// Recent returns a page of the history of the whole instance, most recent
// first, across applications (dashboard). f.ApplicationID is ignored.
func (s *Service) Recent(ctx context.Context, p authz.Principal, f deployment.Filter) (deployment.RecentList, error) {
	if err := authz.Require(p, authz.DeploymentsRead); err != nil {
		return deployment.RecentList{}, err
	}
	if f.Environment != "" && !f.Environment.Valid() {
		return deployment.RecentList{}, apperror.New(apperror.KindValidation, "Environnement inconnu.",
			apperror.Detail{Field: "environment", Message: "Valeurs possibles : development, staging, production."})
	}
	return s.store.ListRecent(ctx, f.Normalize())
}

// MaxLogPage bounds one page of logs.
const MaxLogPage = 2000

// Logs returns log lines after the sequence number after.
func (s *Service) Logs(ctx context.Context, p authz.Principal, id uuid.UUID, after int64, limit int) ([]deployment.LogLine, error) {
	if _, err := s.Get(ctx, p, id); err != nil {
		return nil, err
	}
	if limit < 1 || limit > MaxLogPage {
		limit = MaxLogPage
	}
	return s.store.ListLogs(ctx, id, after, limit)
}
