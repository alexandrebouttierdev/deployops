package pipeline

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/application"
	"deployops/internal/domain/deployment"
	"deployops/internal/domain/route"
)

// stepError is a failure with a message safe to show in the interface.
type stepError struct {
	summary string
	cause   error
}

func (e *stepError) Error() string {
	if e.cause == nil {
		return e.summary
	}
	return e.summary + ": " + e.cause.Error()
}

func (e *stepError) Unwrap() error { return e.cause }

func failf(cause error, format string, args ...any) error {
	return &stepError{summary: fmt.Sprintf(format, args...), cause: cause}
}

// run holds the state of one pipeline execution.
type run struct {
	s    *Service
	d    deployment.Deployment
	app  application.Application
	cur  deployment.Status
	step deployment.StepName
	logs *logWriter
}

// Run executes a queued deployment (Worker task). It is safe to call
// several times: anything but a queued deployment is left alone, except an
// active one, left by an interrupted Worker, which is marked failed.
func (s *Service) Run(ctx context.Context, id uuid.UUID) error {
	d, err := s.store.Get(ctx, id)
	if errors.Is(err, deployment.ErrNotFound) {
		s.logger.WarnContext(ctx, "deployment vanished", "deployment_id", id)
		return nil
	}
	if err != nil {
		return err
	}
	if d.Status.Terminal() {
		return nil
	}

	unlock, err := s.store.Lock(ctx, d.ApplicationID, d.Environment)
	if err != nil {
		return fmt.Errorf("wait for environment lock: %w", err)
	}
	defer unlock()

	// Re-read: the deployment may have been cancelled, or its target retired,
	// while waiting for the lock.
	if d, err = s.store.Get(ctx, id); err != nil {
		if errors.Is(err, deployment.ErrNotFound) {
			return nil
		}
		return err
	}
	if d.Status.Active() {
		// We own the target lock now, so no previous attempt is running.
		return s.markInterrupted(ctx, d)
	}
	if d.Status != deployment.Queued {
		return nil
	}
	if d.CancelRequestedAt != nil {
		return s.cancelQueued(ctx, d)
	}

	logs, err := newLogWriter(ctx, s.store, d.ID, s.now, s.logger)
	if err != nil {
		return err
	}
	defer logs.close()
	r := &run{s: s, d: d, cur: deployment.Queued, logs: logs}
	if err := r.transition(ctx, deployment.Preparing); err != nil {
		if !errors.Is(err, deployment.ErrStaleStatus) {
			return err
		}
		current, err := s.store.Get(ctx, id)
		if err != nil {
			return err
		}
		if current.Status == deployment.Queued && current.CancelRequestedAt != nil {
			return s.cancelQueued(ctx, current)
		}
		return nil
	}

	runCtx, cancel := context.WithCancel(ctx)
	heartbeatDone := s.heartbeat(runCtx, d.ID, cancel)
	defer func() {
		cancel()
		<-heartbeatDone
	}()

	err = r.execute(runCtx)
	r.finish(runCtx, err)
	s.notifyOutcome(ctx, d)
	return nil
}

func (s *Service) heartbeat(ctx context.Context, id uuid.UUID, cancel context.CancelFunc) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(s.opts.Heartbeat)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				requested, err := s.store.Touch(ctx, id, s.now())
				if err != nil && ctx.Err() == nil {
					s.logger.WarnContext(ctx, "deployment heartbeat", "deployment_id", id, "error", err)
				}
				if requested {
					cancel()
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	return done
}

func (r *run) transition(ctx context.Context, to deployment.Status) error {
	if err := r.s.store.Transition(ctx, r.d.ID, r.cur, to, "", r.s.now()); err != nil {
		return err
	}
	r.cur = to
	return nil
}

func (r *run) startStep(ctx context.Context, name deployment.StepName) error {
	r.step = name
	r.logs.setStep(name)
	return r.s.store.UpdateStep(ctx, r.d.ID, name, deployment.StepRunning, "", r.s.now())
}

func (r *run) endStep(ctx context.Context, st deployment.StepStatus, summary string) error {
	return r.s.store.UpdateStep(ctx, r.d.ID, r.step, st, summary, r.s.now())
}

func (r *run) execute(ctx context.Context) error {
	s := r.s
	if err := r.startStep(ctx, deployment.StepPrepare); err != nil {
		return err
	}
	r.logs.system(fmt.Sprintf("Déploiement %s : %s, commit %s.", r.d.ID, r.d.Environment, short(r.d.CommitSHA)))

	app, err := s.apps.GetApplication(ctx, r.d.ApplicationID)
	if err != nil {
		return failf(err, "Application introuvable")
	}
	r.app = app
	values, secrets, err := s.vars.ResolveWithSecrets(ctx, app.ID, r.d.Environment)
	if err != nil {
		return failf(err, "Variables d'environnement illisibles (clé de chiffrement ?)")
	}
	r.logs.mask(secrets...)

	if r.d.NeedsBuild() {
		if err := r.build(ctx); err != nil {
			return err
		}
	} else {
		if r.d.ImageDigest == "" || !s.engine.ImageExists(ctx, r.d.ImageDigest) {
			return failf(nil, "L'image du déploiement d'origine n'existe plus (politique de rétention) : relancez un build")
		}
		r.logs.system("Redéploiement de l'image " + r.d.ImageDigest + " sans nouveau build.")
		if err := r.endStep(ctx, deployment.StepSucceeded, ""); err != nil {
			return err
		}
		if err := r.transition(ctx, deployment.Deploying); err != nil {
			return err
		}
	}

	if err := r.deploy(ctx, values); err != nil {
		return err
	}
	return r.verify(ctx)
}

func (r *run) build(ctx context.Context) error {
	s := r.s
	_, client, err := s.git.Client(ctx, r.app.Repository.GitConnectionID)
	if err != nil {
		return failf(err, "Connexion Git indisponible")
	}
	user, token := client.CloneCredentials()
	r.logs.mask(token.Reveal())
	if c, err := client.GetCommit(ctx, r.app.Repository.ExternalID, r.d.CommitSHA); err == nil {
		_ = s.store.SetCommitMessage(ctx, r.d.ID, firstLine(c.Message), s.now())
	}
	if err := r.endStep(ctx, deployment.StepSucceeded, ""); err != nil {
		return err
	}

	if err := r.transition(ctx, deployment.Building); err != nil {
		return err
	}
	if err := r.startStep(ctx, deployment.StepClone); err != nil {
		return err
	}
	workRoot := filepath.Join(s.opts.DataDir, "builds")
	if err := os.MkdirAll(workRoot, 0o700); err != nil {
		return failf(err, "Répertoire de travail inaccessible")
	}
	work, err := os.MkdirTemp(workRoot, r.d.ID.String()+"-")
	if err != nil {
		return failf(err, "Répertoire de travail inaccessible")
	}
	defer os.RemoveAll(work)
	r.logs.system("Récupération de " + r.app.Repository.FullName + "@" + short(r.d.CommitSHA) + ".")
	if err := s.sources.Fetch(ctx, FetchRequest{
		CloneURL: r.app.Repository.CloneURL, Username: user, Token: token.Reveal(), CommitSHA: r.d.CommitSHA, Dir: work,
	}, r.logs.sink); err != nil {
		return failf(err, "Impossible de récupérer le commit %s", short(r.d.CommitSHA))
	}
	if err := r.endStep(ctx, deployment.StepSucceeded, ""); err != nil {
		return err
	}

	if err := r.startStep(ctx, deployment.StepBuild); err != nil {
		return err
	}
	cfg := r.d.Config
	contextDir := filepath.Join(work, filepath.FromSlash(cfg.BuildContext))
	if _, err := os.Stat(filepath.Join(contextDir, filepath.FromSlash(cfg.DockerfilePath))); err != nil {
		return failf(nil, "Dockerfile introuvable : %s/%s", cfg.BuildContext, cfg.DockerfilePath)
	}
	select {
	case s.builds <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-s.builds }()

	bctx, cancel := context.WithTimeout(ctx, s.opts.BuildTimeout)
	defer cancel()
	tag := deployment.ImageTag(cfg.Slug, r.d.CommitSHA, r.d.ID)
	r.logs.system("Build de l'image " + tag + ".")
	imageID, err := s.engine.Build(bctx, BuildRequest{
		ContextDir: contextDir, Dockerfile: cfg.DockerfilePath, Tag: tag, Labels: r.labels(),
	}, r.logs.sink)
	if errors.Is(bctx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
		return failf(err, "Le build a dépassé la durée maximale (%s)", s.opts.BuildTimeout)
	}
	if err != nil {
		return failf(err, "Le build de l'image a échoué : consultez les logs de l'étape build")
	}
	if err := s.store.SetImage(ctx, r.d.ID, tag, imageID, s.now()); err != nil {
		return err
	}
	r.d.ImageDigest, r.d.ImageRef = imageID, tag
	r.logs.system("Image construite : " + imageID + ".")
	if err := r.endStep(ctx, deployment.StepSucceeded, ""); err != nil {
		return err
	}

	if err := r.scan(ctx, work); err != nil {
		return err
	}
	return r.transition(ctx, deployment.Deploying)
}

func (r *run) labels() map[string]string {
	return map[string]string{
		"io.deployops.application": r.d.ApplicationID.String(),
		"io.deployops.environment": string(r.d.Environment),
		"io.deployops.deployment":  r.d.ID.String(),
		"io.deployops.commit":      r.d.CommitSHA,
	}
}

func (r *run) project() string { return application.ComposeProject(r.d.Config.Slug, r.d.Environment) }

func (r *run) deploy(ctx context.Context, values map[string]string) error {
	s := r.s
	if err := r.startStep(ctx, deployment.StepDeploy); err != nil {
		return err
	}
	project := r.project()
	r.logs.system("Déploiement du projet Compose " + project + ".")
	compose, err := s.engine.Deploy(ctx, DeployRequest{
		Project: project, Dir: filepath.Join(s.opts.DataDir, "compose", project),
		ImageID: deployment.PinnedImage(r.d.ImageDigest), Values: values, Labels: r.labels(),
		WaitTimeout: s.opts.WaitTimeout,
	}, r.logs.sink)
	if compose != "" {
		_ = s.store.SetCompose(ctx, r.d.ID, compose, s.now())
	}
	if err != nil {
		r.containerLogs(ctx)
		return failf(err, "Le démarrage du projet Compose a échoué")
	}
	if err := r.endStep(ctx, deployment.StepSucceeded, ""); err != nil {
		return err
	}
	return r.transition(ctx, deployment.Verifying)
}

func (r *run) verify(ctx context.Context) error {
	s := r.s
	if err := r.startStep(ctx, deployment.StepVerify); err != nil {
		return err
	}
	project := r.project()
	first, err := s.engine.AppContainer(ctx, project)
	if err != nil {
		return failf(err, "Conteneur de l'application introuvable")
	}

	r.logs.system(fmt.Sprintf("Vérification : le conteneur doit rester en marche %s.", s.opts.Stabilization))
	deadline := time.Now().Add(s.opts.Stabilization)
	ip := first.IP
	for {
		c, err := s.engine.AppContainer(ctx, project)
		switch {
		case err != nil:
			return failf(err, "État du conteneur illisible")
		case c.State != "running":
			r.containerLogs(ctx)
			return failf(nil, "Le conteneur s'est arrêté (état %s)", c.State)
		case c.RestartCount > first.RestartCount:
			r.containerLogs(ctx)
			return failf(nil, "Le conteneur redémarre en boucle")
		case c.Health == "unhealthy":
			r.containerLogs(ctx)
			return failf(nil, "Le healthcheck du conteneur échoue")
		}
		if c.IP != "" {
			ip = c.IP
		}
		if !time.Now().Before(deadline) {
			break
		}
		if err := sleep(ctx, s.opts.PollInterval); err != nil {
			return err
		}
	}

	if path := r.d.Config.HealthCheckPath; path != "" {
		if ip == "" {
			return failf(nil, "Adresse du conteneur inconnue : vérification HTTP impossible")
		}
		url := "http://" + net.JoinHostPort(ip, strconv.Itoa(r.d.Config.ContainerPort)) + path
		r.logs.system("Vérification HTTP de " + path + " sur le port " + strconv.Itoa(r.d.Config.ContainerPort) + ".")
		hctx, cancel := context.WithTimeout(ctx, s.opts.HealthTimeout)
		defer cancel()
		var lastErr error
		for {
			if lastErr = s.prober.Probe(hctx, url); lastErr == nil {
				break
			}
			if err := sleep(hctx, s.opts.PollInterval); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				r.containerLogs(ctx)
				return failf(lastErr, "La vérification HTTP de %s n'a pas réussi en %s", path, s.opts.HealthTimeout)
			}
		}
	}

	// The application is healthy: publish its routes. A routing problem
	// does not fail the deployment; the reconciliation retries it.
	if s.routing != nil {
		target := route.Target{ApplicationID: r.d.ApplicationID, Environment: r.d.Environment}
		if err := s.routing.SyncEnvironment(ctx, target); err != nil {
			r.logs.system("Avertissement : routes Traefik non publiées (" + err.Error() + "), nouvel essai à la prochaine réconciliation.")
		} else {
			r.logs.system("Routes Traefik publiées.")
		}
	}
	if err := r.endStep(ctx, deployment.StepSucceeded, ""); err != nil {
		return err
	}
	if err := r.transition(ctx, deployment.Succeeded); err != nil {
		return err
	}
	r.logs.system("Déploiement réussi.")
	return nil
}

// containerLogs copies the last container output into the deployment logs
// (§13.3: keep the logs of a failure).
func (r *run) containerLogs(ctx context.Context) {
	c, err := r.s.engine.AppContainer(ctx, r.project())
	if err != nil || c.ID == "" {
		return
	}
	r.logs.system("Dernières lignes du conteneur :")
	_ = r.s.engine.ContainerLogs(ctx, c.ID, 100, r.logs.sink)
}

// finish records the outcome of a failed or cancelled run.
func (r *run) finish(ctx context.Context, err error) {
	if err == nil {
		return
	}
	s := r.s
	// The pipeline context may be cancelled: record the outcome anyway.
	fctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	now := s.now()

	d, gerr := s.store.Get(fctx, r.d.ID)
	cancelled := gerr == nil && d.CancelRequestedAt != nil
	if ctx.Err() != nil || cancelled {
		to, stepSt, summary := deployment.Failed, deployment.StepFailed, "Le Worker s'est arrêté pendant le déploiement."
		if cancelled {
			to, stepSt, summary = deployment.Cancelled, deployment.StepCancelled, "Déploiement annulé."
		}
		r.logs.system(summary)
		if r.step != "" {
			_ = s.store.UpdateStep(fctx, r.d.ID, r.step, stepSt, summary, now)
		}
		_ = s.store.CloseOpenSteps(fctx, r.d.ID, deployment.StepCancelled, now)
		if terr := s.store.Transition(fctx, r.d.ID, r.cur, to, summary, now); terr != nil {
			s.logger.Error("record interrupted deployment", "deployment_id", r.d.ID, "error", terr)
		}
		return
	}

	var blocked *blockedError
	if errors.As(err, &blocked) {
		summary := "Bloqué par le Security Gate : " + blocked.summary
		r.logs.system(summary)
		_ = s.store.UpdateStep(fctx, r.d.ID, r.step, deployment.StepFailed, blocked.summary, now)
		_ = s.store.CloseOpenSteps(fctx, r.d.ID, deployment.StepSkipped, now)
		if terr := s.store.Transition(fctx, r.d.ID, r.cur, deployment.Blocked, summary, now); terr != nil {
			s.logger.Error("record blocked deployment", "deployment_id", r.d.ID, "error", terr)
		}
		return
	}

	summary := "Erreur interne du pipeline."
	var se *stepError
	if errors.As(err, &se) {
		summary = se.summary
	}
	s.logger.Warn("deployment failed", "deployment_id", r.d.ID, "step", r.step, "error", err)
	r.logs.system("Échec : " + summary)
	if se != nil && se.cause != nil {
		r.logs.system("Détail : " + se.cause.Error())
	}
	if r.step != "" {
		_ = s.store.UpdateStep(fctx, r.d.ID, r.step, deployment.StepFailed, summary, now)
	}
	_ = s.store.CloseOpenSteps(fctx, r.d.ID, deployment.StepSkipped, now)
	if terr := s.store.Transition(fctx, r.d.ID, r.cur, deployment.Failed, summary, now); terr != nil {
		s.logger.Error("record failed deployment", "deployment_id", r.d.ID, "error", terr)
	}
}

// markInterrupted fails a deployment found active at the start of a task.
func (s *Service) markInterrupted(ctx context.Context, d deployment.Deployment) error {
	const summary = "Déploiement interrompu (arrêt du Worker) : relancez-le."
	now := s.now()
	_ = s.store.CloseOpenSteps(ctx, d.ID, deployment.StepFailed, now)
	err := s.store.Transition(ctx, d.ID, d.Status, deployment.Failed, summary, now)
	if errors.Is(err, deployment.ErrStaleStatus) {
		return nil
	}
	if err == nil {
		s.notifyOutcome(ctx, d)
	}
	return err
}

func (s *Service) cancelQueued(ctx context.Context, d deployment.Deployment) error {
	now := s.now()
	err := s.store.Transition(ctx, d.ID, deployment.Queued, deployment.Cancelled, "Déploiement annulé avant son démarrage.", now)
	if errors.Is(err, deployment.ErrStaleStatus) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.store.CloseOpenSteps(ctx, d.ID, deployment.StepCancelled, now)
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	if len(line) > 500 {
		line = line[:500]
	}
	return line
}
