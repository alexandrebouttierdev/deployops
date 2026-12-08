package apps

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/application"
	"deployops/internal/domain/authz"
	"deployops/internal/domain/git"
	"deployops/internal/domain/user"
	"deployops/internal/usecase/gitconn"
)

var (
	dev    = authz.Principal{UserID: uuid.New(), Role: user.RoleDeveloper}
	viewer = authz.Principal{UserID: uuid.New(), Role: user.RoleViewer}
	connID = uuid.New()
	t0     = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
)

type memStore struct {
	apps         map[uuid.UUID]application.Application
	retiringApps map[uuid.UUID]time.Time
	retiringEnvs map[string]bool
	retirements  map[uuid.UUID]application.Retirement
}

func envKey(id uuid.UUID, env application.Environment) string {
	return id.String() + "/" + string(env)
}

func (m *memStore) CreateApplication(_ context.Context, app application.Application, conn uuid.UUID, repo git.Repository) (application.Application, error) {
	for _, a := range m.apps {
		if a.Slug == app.Slug {
			return application.Application{}, application.ErrSlugTaken
		}
	}
	app.ID = uuid.New()
	app.Repository = application.Repository{GitConnectionID: conn, ExternalID: repo.ExternalID, FullName: repo.FullName, DefaultBranch: repo.DefaultBranch}
	m.apps[app.ID] = app
	return app, nil
}

func (m *memStore) visible(a application.Application) application.Application {
	if t, ok := m.retiringApps[a.ID]; ok {
		a.RetiringAt = &t
	}
	a.Environments = slices.DeleteFunc(slices.Clone(a.Environments), func(e application.EnvironmentConfig) bool {
		return m.retiringEnvs[envKey(a.ID, e.Environment)]
	})
	return a
}

func (m *memStore) GetApplication(_ context.Context, id uuid.UUID) (application.Application, error) {
	a, ok := m.apps[id]
	if !ok {
		return application.Application{}, application.ErrNotFound
	}
	return m.visible(a), nil
}

func (m *memStore) ListApplications(_ context.Context, f application.Filter) (application.List, error) {
	var out application.List
	for _, a := range m.apps {
		if _, retiring := m.retiringApps[a.ID]; retiring {
			continue
		}
		out.Items = append(out.Items, m.visible(a))
	}
	out.Total = len(out.Items)
	return out, nil
}

func (m *memStore) UpdateApplication(_ context.Context, app application.Application) (application.Application, error) {
	cur, ok := m.apps[app.ID]
	if !ok {
		return application.Application{}, application.ErrNotFound
	}
	cur.Name, cur.Description, cur.BuildContext, cur.DockerfilePath = app.Name, app.Description, app.BuildContext, app.DockerfilePath
	cur.ContainerPort, cur.HealthCheckPath, cur.UpdatedAt = app.ContainerPort, app.HealthCheckPath, app.UpdatedAt
	m.apps[app.ID] = cur
	return cur, nil
}

func (m *memStore) remember(app application.Application, env application.Environment, at time.Time) application.Retirement {
	item := application.Retirement{
		ID: uuid.New(), ApplicationID: app.ID, Environment: env, Slug: app.Slug,
		Project: application.ComposeProject(app.Slug, env), CreatedAt: at,
	}
	m.retiringEnvs[envKey(app.ID, env)] = true
	m.retirements[item.ID] = item
	return item
}

func (m *memStore) RequestApplicationRetirement(_ context.Context, id uuid.UUID, at time.Time) ([]application.Retirement, error) {
	app, ok := m.apps[id]
	if !ok {
		return nil, application.ErrNotFound
	}
	if _, ok := m.retiringApps[id]; ok {
		return nil, application.ErrNotFound
	}
	m.retiringApps[id] = at
	var out []application.Retirement
	for _, env := range app.Environments {
		if m.retiringEnvs[envKey(id, env.Environment)] {
			continue
		}
		out = append(out, m.remember(app, env.Environment, at))
	}
	if len(out) == 0 {
		pending := false
		for _, item := range m.retirements {
			if item.ApplicationID == id {
				pending = true
				break
			}
		}
		if !pending {
			delete(m.apps, id)
			delete(m.retiringApps, id)
		}
	}
	return out, nil
}

func (m *memStore) RequestEnvironmentRetirement(_ context.Context, id uuid.UUID, env application.Environment, at time.Time) (application.Retirement, error) {
	app, ok := m.apps[id]
	if !ok {
		return application.Retirement{}, application.ErrNotFound
	}
	if _, ok := m.retiringApps[id]; ok {
		return application.Retirement{}, application.ErrNotFound
	}
	var live []application.EnvironmentConfig
	for _, e := range app.Environments {
		if !m.retiringEnvs[envKey(id, e.Environment)] {
			live = append(live, e)
		}
	}
	found := slices.ContainsFunc(live, func(e application.EnvironmentConfig) bool { return e.Environment == env })
	if !found {
		return application.Retirement{}, application.ErrEnvironmentNotFound
	}
	if len(live) <= 1 {
		return application.Retirement{}, application.ErrLastEnvironment
	}
	return m.remember(app, env, at), nil
}

func (m *memStore) GetRetirement(_ context.Context, id uuid.UUID) (application.Retirement, error) {
	item, ok := m.retirements[id]
	if !ok {
		return application.Retirement{}, application.ErrNotFound
	}
	return item, nil
}

func (m *memStore) ListRetirements(context.Context) ([]application.Retirement, error) {
	out := make([]application.Retirement, 0, len(m.retirements))
	for _, item := range m.retirements {
		out = append(out, item)
	}
	return out, nil
}

func (m *memStore) FinishRetirement(_ context.Context, id uuid.UUID) error {
	item, ok := m.retirements[id]
	if !ok {
		return application.ErrNotFound
	}
	delete(m.retirements, id)
	delete(m.retiringEnvs, envKey(item.ApplicationID, item.Environment))
	app, ok := m.apps[item.ApplicationID]
	if !ok {
		return nil
	}
	app.Environments = slices.DeleteFunc(app.Environments, func(e application.EnvironmentConfig) bool {
		return e.Environment == item.Environment
	})
	m.apps[app.ID] = app
	for _, other := range m.retirements {
		if other.ApplicationID == item.ApplicationID {
			return nil
		}
	}
	if _, retiring := m.retiringApps[item.ApplicationID]; retiring {
		delete(m.apps, item.ApplicationID)
		delete(m.retiringApps, item.ApplicationID)
	}
	return nil
}

func (m *memStore) PutEnvironment(_ context.Context, id uuid.UUID, env application.EnvironmentConfig) (application.Application, error) {
	a, ok := m.apps[id]
	if !ok {
		return application.Application{}, application.ErrNotFound
	}
	if m.retiringEnvs[envKey(id, env.Environment)] {
		return application.Application{}, application.ErrEnvironmentNotFound
	}
	a.Environments = slices.DeleteFunc(slices.Clone(a.Environments), func(e application.EnvironmentConfig) bool { return e.Environment == env.Environment })
	a.Environments = append(a.Environments, env)
	m.apps[id] = a
	return m.visible(a), nil
}

// fakeGit knows one repository with branches main and develop.
type fakeGit struct{ commits int }

func (f *fakeGit) Client(_ context.Context, id uuid.UUID) (git.Connection, gitconn.Provider, error) {
	if id != connID {
		return git.Connection{}, nil, apperror.New(apperror.KindNotFound, "Connexion Git introuvable.")
	}
	return git.Connection{ID: connID, Provider: git.GitHub}, f, nil
}
func (f *fakeGit) Verify(context.Context) (git.Account, error) { return git.Account{}, nil }
func (f *fakeGit) ListRepositories(context.Context, git.PageRequest) (git.Page[git.Repository], error) {
	return git.Page[git.Repository]{}, nil
}
func (f *fakeGit) GetRepository(_ context.Context, id string) (git.Repository, error) {
	if id != "42" {
		return git.Repository{}, git.ErrNotFound
	}
	return git.Repository{ExternalID: "42", FullName: "acme/api", DefaultBranch: "main", CloneURL: "https://x/acme/api.git"}, nil
}
func (f *fakeGit) ListBranches(context.Context, string, git.PageRequest) (git.Page[git.Branch], error) {
	return git.Page[git.Branch]{}, nil
}
func (f *fakeGit) GetCommit(_ context.Context, _ string, ref string) (git.Commit, error) {
	f.commits++
	if ref != "main" && ref != "develop" {
		return git.Commit{}, git.ErrNotFound
	}
	return git.Commit{SHA: "abc"}, nil
}

func newService() (*Service, *memStore, *fakeGit) {
	store := &memStore{
		apps:         map[uuid.UUID]application.Application{},
		retiringApps: map[uuid.UUID]time.Time{},
		retiringEnvs: map[string]bool{},
		retirements:  map[uuid.UUID]application.Retirement{},
	}
	g := &fakeGit{}
	return NewService(store, g, slog.New(slog.NewTextHandler(io.Discard, nil)), func() time.Time { return t0 }), store, g
}

func validInput() CreateInput {
	return CreateInput{Name: "Mon API", GitConnectionID: connID, RepositoryExternalID: "42", ContainerPort: 8080}
}

func details(t *testing.T, err error) []string {
	t.Helper()
	e, ok := apperror.As(err)
	if !ok || e.Kind != apperror.KindValidation {
		t.Fatalf("error = %v, want validation", err)
	}
	var fields []string
	for _, d := range e.Details {
		fields = append(fields, d.Field)
	}
	return fields
}

func TestCreateWithDefaults(t *testing.T) {
	svc, _, _ := newService()
	app, err := svc.Create(context.Background(), dev, validInput())
	if err != nil {
		t.Fatal(err)
	}
	if app.Slug != "mon-api" || app.BuildContext != "." || app.DockerfilePath != "Dockerfile" || app.CreatedBy != dev.UserID {
		t.Fatalf("app = %+v", app)
	}
	if len(app.Environments) != 1 || app.Environments[0] != (application.EnvironmentConfig{Environment: application.Production, Branch: "main"}) {
		t.Fatalf("environments = %+v", app.Environments)
	}
	if app.Repository.FullName != "acme/api" {
		t.Fatalf("repository = %+v", app.Repository)
	}
}

func TestCreateValidation(t *testing.T) {
	svc, store, g := newService()
	in := CreateInput{Name: "", Slug: "Bad Slug", BuildContext: "../x", DockerfilePath: "/etc/passwd", ContainerPort: 0, HealthCheckPath: "health",
		GitConnectionID: connID, RepositoryExternalID: "42"}
	_, err := svc.Create(context.Background(), dev, in)
	got := details(t, err)
	want := []string{"name", "build_context", "dockerfile_path", "container_port", "health_check_path"}
	if !slices.Equal(got, want) {
		t.Fatalf("fields = %v, want %v (all reported at once)", got, want)
	}

	cases := map[string]struct {
		mutate func(*CreateInput)
		field  string
	}{
		"slug":        {func(i *CreateInput) { i.Slug = "Bad" }, "slug"},
		"unknown env": {func(i *CreateInput) { i.Environments = []EnvironmentInput{{Environment: "prod", Branch: "main"}} }, "environments[0].environment"},
		"duplicate env": {func(i *CreateInput) {
			i.Environments = []EnvironmentInput{{"staging", "main", false}, {"staging", "develop", false}}
		}, "environments[1].environment"},
		"bad branch": {func(i *CreateInput) { i.Environments = []EnvironmentInput{{"staging", "a..b", false}} }, "environments[0].branch"},
		"missing branch": {func(i *CreateInput) {
			i.Environments = []EnvironmentInput{{"staging", "main", false}, {"production", "release", true}}
		}, "environments[1].branch"},
		"no repository": {func(i *CreateInput) { i.RepositoryExternalID = "" }, "repository_external_id"},
		"unknown repo":  {func(i *CreateInput) { i.RepositoryExternalID = "99" }, "repository_external_id"},
		"unknown conn":  {func(i *CreateInput) { i.GitConnectionID = uuid.New() }, "git_connection_id"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			in := validInput()
			c.mutate(&in)
			_, err := svc.Create(context.Background(), dev, in)
			if f := details(t, err); len(f) != 1 || f[0] != c.field {
				t.Fatalf("fields = %v, want %s", f, c.field)
			}
		})
	}
	if len(store.apps) != 0 {
		t.Fatal("nothing may be stored")
	}
	_ = g
}

func TestCreateExplicitEnvironmentsAndConflict(t *testing.T) {
	svc, _, g := newService()
	in := validInput()
	in.Slug = "api"
	in.Environments = []EnvironmentInput{{"staging", "develop", true}, {"production", "main", false}}
	app, err := svc.Create(context.Background(), dev, in)
	if err != nil || len(app.Environments) != 2 || !app.Environments[0].AutoDeploy || g.commits != 2 {
		t.Fatalf("Create = %+v, %v (branches checked %d)", app.Environments, err, g.commits)
	}
	_, err = svc.Create(context.Background(), dev, in)
	if e, ok := apperror.As(err); !ok || e.Kind != apperror.KindConflict || e.Details[0].Field != "slug" {
		t.Fatalf("same slug = %v", err)
	}
}

func TestAuthorization(t *testing.T) {
	svc, _, _ := newService()
	ctx := context.Background()
	app, _ := svc.Create(ctx, dev, validInput())

	if _, err := svc.List(ctx, viewer, application.Filter{}); err != nil {
		t.Fatalf("viewers read applications: %v", err)
	}
	if _, err := svc.Get(ctx, viewer, app.ID); err != nil {
		t.Fatalf("viewers read an application: %v", err)
	}
	for name, call := range map[string]func() error{
		"create": func() error { _, err := svc.Create(ctx, viewer, validInput()); return err },
		"update": func() error { _, err := svc.Update(ctx, viewer, app.ID, UpdateInput{}); return err },
		"delete": func() error { return svc.Delete(ctx, viewer, app.ID) },
		"env": func() error {
			_, err := svc.PutEnvironment(ctx, viewer, app.ID, "staging", EnvironmentInput{Branch: "main"})
			return err
		},
		"rm env": func() error { return svc.DeleteEnvironment(ctx, viewer, app.ID, "production") },
	} {
		if e, ok := apperror.As(call()); !ok || e.Kind != apperror.KindForbidden {
			t.Errorf("viewer %s must be forbidden", name)
		}
	}
}

func TestUpdate(t *testing.T) {
	svc, _, _ := newService()
	ctx := context.Background()
	app, _ := svc.Create(ctx, dev, validInput())

	name, port := "API renommée", 3000
	updated, err := svc.Update(ctx, dev, app.ID, UpdateInput{Name: &name, ContainerPort: &port})
	if err != nil || updated.Name != name || updated.ContainerPort != 3000 || updated.Slug != "mon-api" || !updated.UpdatedAt.Equal(t0) {
		t.Fatalf("Update = %+v, %v", updated, err)
	}
	bad := 0
	if f := details(t, mustErr(svc.Update(ctx, dev, app.ID, UpdateInput{ContainerPort: &bad}))); f[0] != "container_port" {
		t.Fatalf("fields = %v", f)
	}
	if _, err := svc.Update(ctx, dev, uuid.New(), UpdateInput{}); err == nil {
		t.Fatal("unknown application must fail")
	}
}

func mustErr(_ application.Application, err error) error { return err }

func TestEnvironments(t *testing.T) {
	svc, _, _ := newService()
	ctx := context.Background()
	app, _ := svc.Create(ctx, dev, validInput())

	updated, err := svc.PutEnvironment(ctx, dev, app.ID, "staging", EnvironmentInput{Branch: "develop", AutoDeploy: true})
	if err != nil || len(updated.Environments) != 2 {
		t.Fatalf("PutEnvironment = %+v, %v", updated.Environments, err)
	}
	if f := details(t, mustErr(svc.PutEnvironment(ctx, dev, app.ID, "staging", EnvironmentInput{Branch: "nope"}))); f[0] != "branch" {
		t.Fatalf("missing branch fields = %v", f)
	}
	if _, err := svc.PutEnvironment(ctx, dev, app.ID, "qa", EnvironmentInput{Branch: "main"}); err == nil {
		t.Fatal("unknown environment must fail")
	}

	if err := svc.DeleteEnvironment(ctx, dev, app.ID, "staging"); err != nil {
		t.Fatal(err)
	}
	err = svc.DeleteEnvironment(ctx, dev, app.ID, "production")
	if e, ok := apperror.As(err); !ok || e.Kind != apperror.KindConflict {
		t.Fatalf("last environment = %v, want conflict", err)
	}
	if e, ok := apperror.As(svc.DeleteEnvironment(ctx, dev, app.ID, "staging")); !ok || e.Kind != apperror.KindNotFound {
		t.Fatal("absent environment must be not found")
	}
}

func TestDelete(t *testing.T) {
	svc, _, _ := newService()
	ctx := context.Background()
	app, _ := svc.Create(ctx, dev, validInput())
	if err := svc.Delete(ctx, dev, app.ID); err != nil {
		t.Fatal(err)
	}
	if e, ok := apperror.As(svc.Delete(ctx, dev, app.ID)); !ok || e.Kind != apperror.KindNotFound {
		t.Fatal("second delete must be not found")
	}
}

type fakeRuntime struct {
	calls   []string
	stopErr error
}

func (f *fakeRuntime) RemoveRoutes(_ context.Context, project string) error {
	f.calls = append(f.calls, "routes "+project)
	return nil
}

func (f *fakeRuntime) StopProject(_ context.Context, project string) error {
	if f.stopErr != nil {
		err := f.stopErr
		f.stopErr = nil
		return err
	}
	f.calls = append(f.calls, "stop "+project)
	return nil
}

type fakeRetirementQueue struct{ ids []uuid.UUID }

func (f *fakeRetirementQueue) EnqueueRetirement(_ context.Context, id uuid.UUID) error {
	f.ids = append(f.ids, id)
	return nil
}

type fakeLocks struct{ keys []string }

func (f *fakeLocks) Lock(_ context.Context, id uuid.UUID, env application.Environment) (func(), error) {
	f.keys = append(f.keys, envKey(id, env))
	return func() {}, nil
}

func TestRetirementKeepsTheSlugUntilTheProjectsStop(t *testing.T) {
	svc, store, _ := newService()
	ctx := context.Background()
	app, err := svc.Create(ctx, dev, validInput())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PutEnvironment(ctx, dev, app.ID, "staging", EnvironmentInput{Branch: "develop"}); err != nil {
		t.Fatal(err)
	}
	runtime := &fakeRuntime{}
	queue := &fakeRetirementQueue{}
	locks := &fakeLocks{}
	svc.WithRetirement(queue, runtime, locks)

	if err := svc.Delete(ctx, dev, app.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Get(ctx, dev, app.ID); err == nil {
		t.Fatal("a retired application must disappear from the console")
	}
	if _, err := svc.Create(ctx, dev, validInput()); err == nil {
		t.Fatal("the slug must stay reserved while cleanup is pending")
	}
	if len(queue.ids) != 2 {
		t.Fatalf("enqueued %d retirements, want 2", len(queue.ids))
	}

	pending := queue.ids[0]
	runtime.stopErr = errors.New("docker down")
	if err := svc.ExecuteCleanup(ctx, pending); err == nil {
		t.Fatal("a Docker failure must keep the retirement so it can be retried")
	}
	if _, err := svc.Create(ctx, dev, validInput()); err == nil {
		t.Fatal("the slug must stay reserved after a failed cleanup")
	}
	if err := svc.ExecuteCleanup(ctx, pending); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Create(ctx, dev, validInput()); err == nil {
		t.Fatal("one remaining environment must still reserve the slug")
	}
	if err := svc.ExecuteCleanup(ctx, queue.ids[1]); err != nil {
		t.Fatal(err)
	}
	if len(store.retirements) != 0 {
		t.Fatalf("retirements left: %+v", store.retirements)
	}
	created, err := svc.Create(ctx, dev, validInput())
	if err != nil || created.Slug != "mon-api" {
		t.Fatalf("recreate = %+v, %v", created, err)
	}
	if len(locks.keys) != 3 {
		t.Fatalf("locks = %v, want the failed attempt and both cleanups", locks.keys)
	}
	for _, project := range []string{
		application.ComposeProject("mon-api", application.Production),
		application.ComposeProject("mon-api", application.Staging),
	} {
		routesAt := slices.Index(runtime.calls, "routes "+project)
		stopAt := slices.Index(runtime.calls, "stop "+project)
		if routesAt < 0 || stopAt < 0 || stopAt < routesAt {
			t.Fatalf("project %s routes then stop, calls = %v", project, runtime.calls)
		}
	}
}

func TestEnvironmentRetirement(t *testing.T) {
	svc, _, _ := newService()
	ctx := context.Background()
	app, _ := svc.Create(ctx, dev, validInput())
	if _, err := svc.PutEnvironment(ctx, dev, app.ID, "staging", EnvironmentInput{Branch: "develop"}); err != nil {
		t.Fatal(err)
	}
	runtime := &fakeRuntime{}
	queue := &fakeRetirementQueue{}
	svc.WithRetirement(queue, runtime, &fakeLocks{})

	if err := svc.DeleteEnvironment(ctx, dev, app.ID, "staging"); err != nil {
		t.Fatal(err)
	}
	got, err := svc.Get(ctx, dev, app.ID)
	if err != nil || len(got.Environments) != 1 || got.Environments[0].Environment != application.Production {
		t.Fatalf("after hiding staging: %+v, %v", got.Environments, err)
	}
	if err := svc.ExecuteCleanup(ctx, queue.ids[0]); err != nil {
		t.Fatal(err)
	}
	if runtime.calls[0] != "routes "+application.ComposeProject("mon-api", application.Staging) ||
		runtime.calls[1] != "stop "+application.ComposeProject("mon-api", application.Staging) {
		t.Fatalf("calls = %v", runtime.calls)
	}
	again, err := svc.PutEnvironment(ctx, dev, app.ID, "staging", EnvironmentInput{Branch: "develop"})
	if err != nil || len(again.Environments) != 2 {
		t.Fatalf("staging must be creatable again: %+v, %v", again.Environments, err)
	}
}

func TestDeletingTheApplicationKeepsAnEnvironmentCleanup(t *testing.T) {
	svc, _, _ := newService()
	ctx := context.Background()
	app, _ := svc.Create(ctx, dev, validInput())
	if _, err := svc.PutEnvironment(ctx, dev, app.ID, "staging", EnvironmentInput{Branch: "develop"}); err != nil {
		t.Fatal(err)
	}
	runtime := &fakeRuntime{}
	queue := &fakeRetirementQueue{}
	svc.WithRetirement(queue, runtime, &fakeLocks{})
	if err := svc.DeleteEnvironment(ctx, dev, app.ID, "staging"); err != nil {
		t.Fatal(err)
	}
	staging := queue.ids[0]
	if err := svc.Delete(ctx, dev, app.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Create(ctx, dev, validInput()); err == nil {
		t.Fatal("slug reserved while the environment cleanup is still pending")
	}
	if err := svc.ExecuteCleanup(ctx, staging); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Create(ctx, dev, validInput()); err == nil {
		t.Fatal("the application retirement is still pending")
	}
	if err := svc.ExecuteCleanup(ctx, queue.ids[len(queue.ids)-1]); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Create(ctx, dev, validInput()); err != nil {
		t.Fatal(err)
	}
}

func (f *fakeGit) CloneCredentials() (string, git.Token) { return "x-access-token", "tok" }
