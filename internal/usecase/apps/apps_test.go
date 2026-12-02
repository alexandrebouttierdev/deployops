package apps

import (
	"context"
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
	apps map[uuid.UUID]application.Application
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

func (m *memStore) GetApplication(_ context.Context, id uuid.UUID) (application.Application, error) {
	a, ok := m.apps[id]
	if !ok {
		return application.Application{}, application.ErrNotFound
	}
	return a, nil
}

func (m *memStore) ListApplications(_ context.Context, f application.Filter) (application.List, error) {
	var out application.List
	for _, a := range m.apps {
		out.Items = append(out.Items, a)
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

func (m *memStore) DeleteApplication(_ context.Context, id uuid.UUID) error {
	if _, ok := m.apps[id]; !ok {
		return application.ErrNotFound
	}
	delete(m.apps, id)
	return nil
}

func (m *memStore) PutEnvironment(_ context.Context, id uuid.UUID, env application.EnvironmentConfig) (application.Application, error) {
	a, ok := m.apps[id]
	if !ok {
		return application.Application{}, application.ErrNotFound
	}
	a.Environments = slices.DeleteFunc(slices.Clone(a.Environments), func(e application.EnvironmentConfig) bool { return e.Environment == env.Environment })
	a.Environments = append(a.Environments, env)
	m.apps[id] = a
	return a, nil
}

func (m *memStore) DeleteEnvironment(_ context.Context, id uuid.UUID, env application.Environment) error {
	a, ok := m.apps[id]
	if !ok {
		return application.ErrNotFound
	}
	i := slices.IndexFunc(a.Environments, func(e application.EnvironmentConfig) bool { return e.Environment == env })
	switch {
	case i < 0:
		return application.ErrEnvironmentNotFound
	case len(a.Environments) == 1:
		return application.ErrLastEnvironment
	}
	a.Environments = slices.Delete(slices.Clone(a.Environments), i, i+1)
	m.apps[id] = a
	return nil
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
	store := &memStore{apps: map[uuid.UUID]application.Application{}}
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

func (f *fakeGit) CloneCredentials() (string, git.Token) { return "x-access-token", "tok" }
