package pipeline

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/application"
	"deployops/internal/domain/authz"
	"deployops/internal/domain/deployment"
	"deployops/internal/domain/user"
	"deployops/internal/domain/webhook"
)

var (
	dev    = authz.Principal{UserID: uuid.New(), Role: user.RoleDeveloper}
	viewer = authz.Principal{UserID: uuid.New(), Role: user.RoleViewer}
)

type fixture struct {
	svc    *Service
	store  *memStore
	engine *fakeEngine
	src    *fakeSources
	prober *fakeProber
	queue  *fakeQueue
	app    application.Application
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	app := application.Application{
		ID: uuid.New(), Slug: "api", Name: "API", BuildContext: ".", DockerfilePath: "Dockerfile", ContainerPort: 8080,
		HealthCheckPath: "/health",
		Repository:      application.Repository{GitConnectionID: uuid.New(), ExternalID: "42", FullName: "acme/api", CloneURL: "https://github.com/acme/api.git"},
		Environments: []application.EnvironmentConfig{
			{Environment: application.Production, Branch: "main", AutoDeploy: true},
			{Environment: application.Staging, Branch: "develop"},
		},
	}
	f := &fixture{
		store:  newMemStore(),
		engine: &fakeEngine{container: Container{ID: "c1", State: "running", IP: "172.18.0.5"}, images: map[string]bool{}},
		src:    &fakeSources{},
		prober: &fakeProber{},
		queue:  &fakeQueue{},
		app:    app,
	}
	f.svc = NewService(Deps{
		Store: f.store, Applications: &fakeApps{app: app}, Git: fakeGit{}, Variables: fakeVars{},
		Sources: f.src, Engine: f.engine, Prober: f.prober, Queue: f.queue, Logger: discard(),
	}, Options{
		DataDir: t.TempDir(), Stabilization: 5 * time.Millisecond, PollInterval: time.Millisecond,
		HealthTimeout: 50 * time.Millisecond, Heartbeat: time.Hour,
	})
	return f
}

func (f *fixture) manual(t *testing.T) deployment.Deployment {
	t.Helper()
	d, err := f.svc.Deploy(context.Background(), dev, f.app.ID, "production")
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func (f *fixture) get(t *testing.T, id uuid.UUID) deployment.Deployment {
	t.Helper()
	d, err := f.store.Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestSuccessfulBuildAndDeploy(t *testing.T) {
	f := newFixture(t)
	d := f.manual(t)
	if d.Status != deployment.Queued || d.CommitSHA != headSHA || d.CommitMessage != "Fix login" || d.TriggeredBy != dev.UserID {
		t.Fatalf("created = %+v", d)
	}
	if len(f.queue.deploys) != 1 || f.queue.deploys[0] != d.ID {
		t.Fatal("the deployment must be queued after being persisted")
	}

	if err := f.svc.Run(context.Background(), d.ID); err != nil {
		t.Fatal(err)
	}
	got := f.get(t, d.ID)
	if got.Status != deployment.Succeeded || got.ImageDigest != imageID || !strings.HasPrefix(got.ImageRef, "deployops/api:6dcb09b5b578-") || got.ComposeFile == "" {
		t.Fatalf("deployment = %+v (summary %q)", got, got.ErrorSummary)
	}
	want := map[deployment.StepName]deployment.StepStatus{
		deployment.StepPrepare: deployment.StepSucceeded, deployment.StepClone: deployment.StepSucceeded,
		deployment.StepBuild: deployment.StepSucceeded, deployment.StepScan: deployment.StepSkipped,
		deployment.StepDeploy: deployment.StepSucceeded, deployment.StepVerify: deployment.StepSucceeded,
	}
	for name, st := range stepStatuses(got) {
		if want[name] != st {
			t.Errorf("step %s = %s, want %s", name, st, want[name])
		}
	}

	req := f.src.reqs[0]
	if req.CommitSHA != headSHA || req.Token != gitToken || req.Username != "x-access-token" || req.CloneURL != f.app.Repository.CloneURL {
		t.Fatalf("fetch request = %+v", req)
	}
	dep := f.engine.deploys[0]
	if dep.Project != "dop-api-production" || dep.ImageID != imageID || dep.Values["DB_PASSWORD"] != secretVal || dep.Labels["io.deployops.deployment"] != d.ID.String() {
		t.Fatalf("deploy request = %+v", dep)
	}
	if len(f.prober.urls) == 0 || f.prober.urls[0] != "http://172.18.0.5:8080/health" {
		t.Fatalf("health check URL = %v", f.prober.urls)
	}

	logs := f.store.logText(d.ID)
	if strings.Contains(logs, gitToken) || strings.Contains(logs, secretVal) {
		t.Fatalf("secrets must be masked in logs:\n%s", logs)
	}
	if !strings.Contains(logs, "clone|stderr|Authorization with token ***") || !strings.Contains(logs, "build|stdout|#5 RUN echo ***") {
		t.Fatalf("logs must keep tool output with secrets masked, per step:\n%s", logs)
	}
	if !strings.Contains(logs, "Déploiement réussi.") {
		t.Fatalf("logs = %s", logs)
	}
}

func TestRunIsIdempotent(t *testing.T) {
	f := newFixture(t)
	d := f.manual(t)
	for range 3 {
		if err := f.svc.Run(context.Background(), d.ID); err != nil {
			t.Fatal(err)
		}
	}
	if f.engine.builds != 1 || len(f.engine.deploys) != 1 {
		t.Fatalf("builds = %d, deploys = %d: replays must do nothing", f.engine.builds, len(f.engine.deploys))
	}
	if err := f.svc.Run(context.Background(), uuid.New()); err != nil {
		t.Fatal("an unknown deployment is ignored")
	}
}

func TestBuildFailure(t *testing.T) {
	f := newFixture(t)
	f.engine.buildErr = errors.New("exit status 1")
	d := f.manual(t)
	_ = f.svc.Run(context.Background(), d.ID)

	got := f.get(t, d.ID)
	st := stepStatuses(got)
	if got.Status != deployment.Failed || !strings.Contains(got.ErrorSummary, "build de l'image a échoué") {
		t.Fatalf("deployment = %s %q", got.Status, got.ErrorSummary)
	}
	if st[deployment.StepBuild] != deployment.StepFailed || st[deployment.StepDeploy] != deployment.StepSkipped || st[deployment.StepVerify] != deployment.StepSkipped {
		t.Fatalf("steps = %v", st)
	}
	if len(f.engine.deploys) != 0 {
		t.Fatal("nothing may be deployed after a failed build")
	}
}

func TestCloneFailureAndMissingDockerfile(t *testing.T) {
	f := newFixture(t)
	f.src.err = errors.New("fatal: remote error: upload-pack: not our ref")
	d := f.manual(t)
	_ = f.svc.Run(context.Background(), d.ID)
	if got := f.get(t, d.ID); got.Status != deployment.Failed || stepStatuses(got)[deployment.StepClone] != deployment.StepFailed {
		t.Fatalf("clone failure = %+v", got)
	}

	f2 := newFixture(t)
	f2.app.DockerfilePath = "docker/Dockerfile.prod"
	f2.svc.apps = &fakeApps{app: f2.app}
	d2 := f2.manual(t)
	_ = f2.svc.Run(context.Background(), d2.ID)
	if got := f2.get(t, d2.ID); !strings.Contains(got.ErrorSummary, "Dockerfile introuvable : ./docker/Dockerfile.prod") {
		t.Fatalf("summary = %q", got.ErrorSummary)
	}
}

func TestHealthCheckFailureKeepsContainerLogs(t *testing.T) {
	f := newFixture(t)
	f.prober.failures = 1_000_000
	d := f.manual(t)
	_ = f.svc.Run(context.Background(), d.ID)

	got := f.get(t, d.ID)
	if got.Status != deployment.Failed || stepStatuses(got)[deployment.StepVerify] != deployment.StepFailed ||
		!strings.Contains(got.ErrorSummary, "vérification HTTP de /health") {
		t.Fatalf("deployment = %s %q", got.Status, got.ErrorSummary)
	}
	if !strings.Contains(f.store.logText(d.ID), "panic: cannot connect to database") {
		t.Fatal("container logs must be kept on failure (§13.3)")
	}
}

func TestHealthCheckRetriesUntilReady(t *testing.T) {
	f := newFixture(t)
	f.prober.failures = 3
	d := f.manual(t)
	_ = f.svc.Run(context.Background(), d.ID)
	if got := f.get(t, d.ID); got.Status != deployment.Succeeded || f.prober.calls != 4 {
		t.Fatalf("status = %s after %d probes", got.Status, f.prober.calls)
	}
}

func TestCrashingContainer(t *testing.T) {
	f := newFixture(t)
	f.engine.containerFn = func(call int) Container {
		if call >= 3 {
			return Container{ID: "c1", State: "restarting", RestartCount: 2, IP: "172.18.0.5"}
		}
		return Container{ID: "c1", State: "running", IP: "172.18.0.5"}
	}
	f.svc.opts.Stabilization = time.Second
	d := f.manual(t)
	_ = f.svc.Run(context.Background(), d.ID)
	if got := f.get(t, d.ID); got.Status != deployment.Failed || !strings.Contains(got.ErrorSummary, "arrêté") {
		t.Fatalf("deployment = %s %q", got.Status, got.ErrorSummary)
	}
}

func TestRedeploy(t *testing.T) {
	f := newFixture(t)
	first := f.manual(t)
	_ = f.svc.Run(context.Background(), first.ID)

	if _, err := f.svc.Redeploy(context.Background(), viewer, first.ID); kind(err) != apperror.KindForbidden {
		t.Fatalf("viewer redeploy = %v", err)
	}
	re, err := f.svc.Redeploy(context.Background(), dev, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if re.Trigger != deployment.TriggerRedeploy || re.SourceDeploymentID != first.ID || re.ImageDigest != imageID {
		t.Fatalf("redeploy = %+v", re)
	}

	// The image was pruned: the redeploy fails with an explicit reason.
	_ = f.svc.Run(context.Background(), re.ID)
	if got := f.get(t, re.ID); got.Status != deployment.Failed || !strings.Contains(got.ErrorSummary, "n'existe plus") {
		t.Fatalf("missing image = %s %q", got.Status, got.ErrorSummary)
	}

	re2, _ := f.svc.Redeploy(context.Background(), dev, first.ID)
	f.engine.images[imageID] = true
	_ = f.svc.Run(context.Background(), re2.ID)
	got := f.get(t, re2.ID)
	st := stepStatuses(got)
	if got.Status != deployment.Succeeded || f.engine.builds != 1 || st[deployment.StepBuild] != deployment.StepSkipped || st[deployment.StepClone] != deployment.StepSkipped {
		t.Fatalf("redeploy = %s, builds %d, steps %v", got.Status, f.engine.builds, st)
	}

	if _, err := f.svc.Redeploy(context.Background(), dev, re.ID); kind(err) != apperror.KindConflict {
		t.Fatalf("redeploy of a failed deployment = %v", err)
	}
}

func TestCancelQueued(t *testing.T) {
	f := newFixture(t)
	d := f.manual(t)
	got, err := f.svc.Cancel(context.Background(), dev, d.ID)
	if err != nil || got.Status != deployment.Cancelled {
		t.Fatalf("Cancel = %s, %v", got.Status, err)
	}
	_ = f.svc.Run(context.Background(), d.ID)
	if f.engine.builds != 0 {
		t.Fatal("a cancelled deployment must not run")
	}
	if _, err := f.svc.Cancel(context.Background(), dev, d.ID); kind(err) != apperror.KindConflict {
		t.Fatalf("cancel twice = %v", err)
	}
}

func TestCancelRunning(t *testing.T) {
	f := newFixture(t)
	f.engine.buildBlock = make(chan struct{})
	d := f.manual(t)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- f.svc.Run(ctx, d.ID) }()
	waitFor(t, func() bool { return f.get(t, d.ID).Status == deployment.Building && f.engine.buildCount() == 1 })

	if _, err := f.svc.Cancel(context.Background(), dev, d.ID); err != nil {
		t.Fatal(err)
	}
	if len(f.queue.cancels) != 1 {
		t.Fatal("the running task must be signalled")
	}
	cancel() // what Asynq does on CancelProcessing
	<-done

	got := f.get(t, d.ID)
	if got.Status != deployment.Cancelled || stepStatuses(got)[deployment.StepBuild] != deployment.StepCancelled {
		t.Fatalf("cancelled run = %s %v", got.Status, stepStatuses(got))
	}
}

type cancelBeforeClaimStore struct {
	Store
}

func (s cancelBeforeClaimStore) Transition(ctx context.Context, id uuid.UUID, from, to deployment.Status, summary string, at time.Time) error {
	if from == deployment.Queued && to == deployment.Preparing {
		if _, err := s.Store.RequestCancel(ctx, id, at); err != nil {
			return err
		}
	}
	return s.Store.Transition(ctx, id, from, to, summary, at)
}

func TestCancelBetweenReadAndClaim(t *testing.T) {
	f := newFixture(t)
	f.svc.store = cancelBeforeClaimStore{Store: f.store}
	d := f.manual(t)
	if err := f.svc.Run(t.Context(), d.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.get(t, d.ID); got.Status != deployment.Cancelled || got.StartedAt != nil || f.engine.buildCount() != 0 {
		t.Fatalf("cancelled before claim: status=%s started=%v builds=%d", got.Status, got.StartedAt, f.engine.buildCount())
	}
}

func TestCancelRunningWhenQueueSignalFails(t *testing.T) {
	f := newFixture(t)
	f.queue.cancelErr = errors.New("Redis unavailable")
	f.svc.opts.Heartbeat = 10 * time.Millisecond
	f.engine.buildBlock = make(chan struct{})
	d := f.manual(t)

	done := make(chan error, 1)
	go func() { done <- f.svc.Run(t.Context(), d.ID) }()
	waitFor(t, func() bool { return f.engine.buildCount() == 1 })
	if _, err := f.svc.Cancel(t.Context(), dev, d.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not observe the recorded cancellation")
	}
	got := f.get(t, d.ID)
	if got.Status != deployment.Cancelled || stepStatuses(got)[deployment.StepBuild] != deployment.StepCancelled {
		t.Fatalf("cancelled run = %s %v", got.Status, stepStatuses(got))
	}
}

func TestWorkerShutdownFailsDeployment(t *testing.T) {
	f := newFixture(t)
	f.engine.buildBlock = make(chan struct{})
	d := f.manual(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- f.svc.Run(ctx, d.ID) }()
	waitFor(t, func() bool { return f.engine.buildCount() == 1 })
	cancel()
	<-done
	if got := f.get(t, d.ID); got.Status != deployment.Failed || !strings.Contains(got.ErrorSummary, "Worker") {
		t.Fatalf("shutdown = %s %q", got.Status, got.ErrorSummary)
	}
}

func TestOrphanedActiveDeploymentIsMarkedInterrupted(t *testing.T) {
	f := newFixture(t)
	d := f.manual(t)
	_ = f.store.Transition(context.Background(), d.ID, deployment.Queued, deployment.Preparing, "", time.Now())
	if err := f.svc.Run(context.Background(), d.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.get(t, d.ID); got.Status != deployment.Failed || !strings.Contains(got.ErrorSummary, "interrompu") || f.engine.builds != 0 {
		t.Fatalf("orphan = %s %q", got.Status, got.ErrorSummary)
	}
}

func TestDeploymentsOfOneEnvironmentAreSerialized(t *testing.T) {
	f := newFixture(t)
	f.engine.buildBlock = make(chan struct{})
	a, b := f.manual(t), f.manual(t)

	doneA := make(chan error)
	go func() { doneA <- f.svc.Run(context.Background(), a.ID) }()
	waitFor(t, func() bool { return f.engine.buildCount() == 1 })
	doneB := make(chan error)
	go func() { doneB <- f.svc.Run(context.Background(), b.ID) }()
	time.Sleep(50 * time.Millisecond)
	if st := f.get(t, b.ID).Status; st != deployment.Queued {
		t.Fatalf("the second deployment must wait, got %s", st)
	}
	close(f.engine.buildBlock)
	<-doneA
	<-doneB
	if f.get(t, a.ID).Status != deployment.Succeeded || f.get(t, b.ID).Status != deployment.Succeeded {
		t.Fatal("both deployments must complete in order")
	}
}

func TestFromDeliveryIsIdempotent(t *testing.T) {
	f := newFixture(t)
	delivery := webhook.Delivery{ID: uuid.New(), ApplicationID: f.app.ID, Ref: "main", CommitSHA: headSHA, Environments: []string{"production", "staging"}}
	for range 2 {
		if err := f.svc.FromDelivery(context.Background(), delivery); err != nil {
			t.Fatal(err)
		}
	}
	list, _ := f.store.List(context.Background(), deployment.Filter{ApplicationID: f.app.ID})
	if list.Total != 2 {
		t.Fatalf("deployments = %d, want one per environment", list.Total)
	}
	for _, d := range list.Items {
		if d.Trigger != deployment.TriggerWebhook || d.WebhookDeliveryID != delivery.ID || d.CommitSHA != headSHA {
			t.Fatalf("deployment = %+v", d)
		}
	}
}

func TestDeployValidation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.Deploy(ctx, viewer, f.app.ID, "production"); kind(err) != apperror.KindForbidden {
		t.Fatalf("viewer = %v", err)
	}
	if _, err := f.svc.Deploy(ctx, dev, f.app.ID, "development"); kind(err) != apperror.KindNotFound {
		t.Fatalf("unconfigured environment = %v", err)
	}
	if _, err := f.svc.Deploy(ctx, dev, f.app.ID, "staging"); kind(err) != apperror.KindConflict {
		t.Fatalf("missing branch = %v", err)
	}
	f.app.Environments[1].Branch = "short"
	f.svc.apps = &fakeApps{app: f.app}
	if _, err := f.svc.Deploy(ctx, dev, f.app.ID, "staging"); kind(err) != apperror.KindUnavailable {
		t.Fatalf("abbreviated SHA from the provider = %v", err)
	}
	if _, err := f.svc.Deploy(ctx, dev, uuid.New(), "production"); kind(err) != apperror.KindNotFound {
		t.Fatalf("unknown application = %v", err)
	}
	if _, err := f.svc.Get(ctx, viewer, f.manual(t).ID); err != nil {
		t.Fatalf("viewers read deployments: %v", err)
	}
}

func TestRecentAcrossApplications(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	d := f.manual(t)
	res, err := f.svc.Recent(ctx, viewer, deployment.Filter{Environment: "production"})
	if err != nil || res.Total != 1 || res.Items[0].ID != d.ID {
		t.Fatalf("viewer reads the instance history = %+v, %v", res, err)
	}
	if res, _ := f.svc.Recent(ctx, viewer, deployment.Filter{Environment: "staging"}); res.Total != 0 {
		t.Fatalf("environment filter = %+v", res)
	}
	if _, err := f.svc.Recent(ctx, viewer, deployment.Filter{Environment: "qa"}); kind(err) != apperror.KindValidation {
		t.Fatalf("unknown environment = %v", err)
	}
	if _, err := f.svc.Recent(ctx, authz.Principal{}, deployment.Filter{}); err == nil {
		t.Fatal("an anonymous principal must be refused")
	}
}

func TestReconcile(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	queued := f.manual(t)
	stale := f.manual(t)
	_ = f.store.Transition(ctx, stale.ID, deployment.Queued, deployment.Building, "", time.Now())
	_ = f.store.update(queued.ID, func(d *deployment.Deployment) { d.UpdatedAt = time.Now().Add(-2 * time.Minute) })
	_ = f.store.update(stale.ID, func(d *deployment.Deployment) {
		d.Status = deployment.Building
		d.UpdatedAt = time.Now().Add(-2 * time.Hour)
	})
	f.store.unproc = []uuid.UUID{uuid.New()}
	f.queue.deploys = nil

	rep, err := f.svc.Reconcile(ctx)
	if err != nil || rep != (ReconcileReport{Requeued: 1, Interrupted: 1, Deliveries: 1}) {
		t.Fatalf("Reconcile = %+v, %v", rep, err)
	}
	if f.queue.deploys[0] != queued.ID || f.get(t, stale.ID).Status != deployment.Failed {
		t.Fatal("queued must be requeued and stale marked failed")
	}
}

func TestPrune(t *testing.T) {
	old := time.Now().Add(-48 * time.Hour)
	images := []Image{
		{ID: imageID, Ref: "deployops/api:kept", Created: old},
		{ID: "sha256:aa", Ref: "deployops/api:old", Created: old},
		{ID: "sha256:bb", Ref: "deployops/api:in-use", Created: old},
		{ID: "sha256:cc", Ref: "deployops/api:fresh", Created: time.Now()},
		{ID: "sha256:dd", Ref: "deployops/api:<none>", Created: old},
		{ID: "sha256:ee", Ref: "postgres:18", Created: old},
		{ID: "sha256:ff", Ref: "deployops/api:unknown-date"},
	}
	plan := PlanPrune(images, map[string]bool{imageID: true}, time.Now().Add(-time.Hour))
	var refs []string
	for _, p := range plan {
		refs = append(refs, p.Repository+":"+p.Tag)
	}
	if strings.Join(refs, ",") != "deployops/api:old,deployops/api:in-use" {
		t.Fatalf("plan = %v", refs)
	}

	f := newFixture(t)
	f.engine.listed = images
	rep, err := f.svc.Prune(context.Background())
	if err != nil || rep.ImagesRemoved != 1 || rep.ImagesKept != 1 {
		t.Fatalf("Prune = %+v, %v", rep, err)
	}
}

func TestLogLimits(t *testing.T) {
	store := newMemStore()
	id := uuid.New()
	w, err := newLogWriter(context.Background(), store, id, time.Now, discard())
	if err != nil {
		t.Fatal(err)
	}
	w.mask("ab", "s3cret") // too short to mask, then a real secret
	w.write("stdout", strings.Repeat("é", deployment.MaxLogLineBytes))
	w.write("stdout", "ab s3cret "+"czNjcmV0")
	for range deployment.MaxLogLines + 10 {
		w.write("stdout", "x")
	}
	w.close()

	lines := store.logs[id]
	if len(lines) != deployment.MaxLogLines+1 {
		t.Fatalf("lines = %d, want the limit plus one truncation notice", len(lines))
	}
	if len(lines[0].Line) > deployment.MaxLogLineBytes || !strings.HasPrefix(lines[0].Line, "é") {
		t.Fatalf("long line not cut on a rune boundary: %d bytes", len(lines[0].Line))
	}
	if lines[1].Line != "ab *** ***" {
		t.Fatalf("masked line = %q (base64 forms are masked too)", lines[1].Line)
	}
	if lines[len(lines)-1].Line != truncated || lines[len(lines)-1].Stream != "system" {
		t.Fatalf("last line = %+v", lines[len(lines)-1])
	}
	for i, l := range lines {
		if l.Seq != int64(i+1) {
			t.Fatalf("seq %d at %d", l.Seq, i)
		}
	}
}

func kind(err error) apperror.Kind {
	if e, ok := apperror.As(err); ok {
		return e.Kind
	}
	return ""
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
