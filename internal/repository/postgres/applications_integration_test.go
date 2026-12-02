//go:build integration

package postgres

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/application"
	"deployops/internal/domain/git"
)

func appFixture(t *testing.T) (context.Context, *Applications, *GitConnections, uuid.UUID) {
	t.Helper()
	ctx, q := setup(t)
	owner := createUser(t, ctx, q, "apps@example.com")
	conns := NewGitConnections(testPool)
	c, err := conns.CreateConnection(ctx, newConnection(owner.ID, "1"), []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	return ctx, NewApplications(testPool), conns, c.ID
}

func newApp(slug string, envs ...application.Environment) application.Application {
	a := application.Application{
		Slug: slug, Name: "App " + slug, BuildContext: ".", DockerfilePath: "Dockerfile", ContainerPort: 8080,
	}
	for _, e := range envs {
		a.Environments = append(a.Environments, application.EnvironmentConfig{Environment: e, Branch: "main"})
	}
	return a
}

var repo42 = git.Repository{ExternalID: "42", FullName: "acme/api", DefaultBranch: "main", CloneURL: "https://g/acme/api.git", WebURL: "https://g/acme/api"}

func TestApplicationLifecycle(t *testing.T) {
	ctx, apps, conns, connID := appFixture(t)

	created, err := apps.CreateApplication(ctx, newApp("mon-api", application.Production, application.Development), connID, repo42)
	if err != nil {
		t.Fatal(err)
	}
	if created.Repository.FullName != "acme/api" || created.Repository.GitConnectionID != connID {
		t.Fatalf("repository = %+v", created.Repository)
	}
	if len(created.Environments) != 2 || created.Environments[0].Environment != application.Development {
		t.Fatalf("environments must be ordered development, staging, production: %+v", created.Environments)
	}

	if _, err := apps.CreateApplication(ctx, newApp("mon-api", application.Production), connID, repo42); !errors.Is(err, application.ErrSlugTaken) {
		t.Fatalf("same slug = %v", err)
	}

	created.Name, created.ContainerPort, created.UpdatedAt = "Renamed", 3000, time.Now().UTC()
	updated, err := apps.UpdateApplication(ctx, created)
	if err != nil || updated.Name != "Renamed" || updated.ContainerPort != 3000 || len(updated.Environments) != 2 {
		t.Fatalf("update = %+v, %v", updated, err)
	}

	withStaging, err := apps.PutEnvironment(ctx, created.ID, application.EnvironmentConfig{Environment: application.Staging, Branch: "develop", AutoDeploy: true, UpdatedAt: time.Now().UTC()})
	if err != nil || len(withStaging.Environments) != 3 || withStaging.Environments[1].Branch != "develop" || !withStaging.Environments[1].AutoDeploy {
		t.Fatalf("put staging = %+v, %v", withStaging.Environments, err)
	}

	for _, env := range []application.Environment{application.Staging, application.Development} {
		if err := apps.DeleteEnvironment(ctx, created.ID, env); err != nil {
			t.Fatal(err)
		}
	}
	if err := apps.DeleteEnvironment(ctx, created.ID, application.Production); !errors.Is(err, application.ErrLastEnvironment) {
		t.Fatalf("last environment = %v", err)
	}
	if err := apps.DeleteEnvironment(ctx, created.ID, application.Staging); !errors.Is(err, application.ErrEnvironmentNotFound) {
		t.Fatalf("absent environment = %v", err)
	}
	got, _ := apps.GetApplication(ctx, created.ID)
	if len(got.Environments) != 1 {
		t.Fatalf("the refused deletion must be rolled back: %+v", got.Environments)
	}

	// Deleting the application frees the repository, then the connection.
	if err := conns.DeleteConnection(ctx, connID); !errors.Is(err, git.ErrConnectionInUse) {
		t.Fatalf("connection in use = %v", err)
	}
	if err := apps.DeleteApplication(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := apps.GetApplication(ctx, created.ID); !errors.Is(err, application.ErrNotFound) {
		t.Fatalf("deleted = %v", err)
	}
	if err := apps.DeleteApplication(ctx, created.ID); !errors.Is(err, application.ErrNotFound) {
		t.Fatalf("second delete = %v", err)
	}
	if err := conns.DeleteConnection(ctx, connID); err != nil {
		t.Fatalf("the connection must be deletable once unused: %v", err)
	}
}

func TestSharedRepositoryIsKept(t *testing.T) {
	ctx, apps, _, connID := appFixture(t)
	a, _ := apps.CreateApplication(ctx, newApp("api-a", application.Production), connID, repo42)
	b, err := apps.CreateApplication(ctx, newApp("api-b", application.Production), connID, repo42)
	if err != nil || a.RepositoryID != b.RepositoryID {
		t.Fatalf("both applications must share the repository row: %v", err)
	}
	if err := apps.DeleteApplication(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := apps.GetApplication(ctx, b.ID); err != nil || got.Repository.FullName != "acme/api" {
		t.Fatalf("b = %+v, %v", got, err)
	}
}

func TestListApplications(t *testing.T) {
	ctx, apps, _, connID := appFixture(t)
	for i, slug := range []string{"zeta", "alpha", "billing-api", "beta", "gamma"} {
		app := newApp(slug, application.Production)
		app.Name = fmt.Sprintf("%s %d", slug, i)
		if _, err := apps.CreateApplication(ctx, app, connID, repo42); err != nil {
			t.Fatal(err)
		}
	}

	page, err := apps.ListApplications(ctx, application.Filter{Page: 1, PerPage: 2}.Normalize())
	if err != nil || page.Total != 5 || len(page.Items) != 2 || page.Items[0].Slug != "alpha" || page.Items[1].Slug != "beta" {
		t.Fatalf("page 1 = %d items, total %d, %v", len(page.Items), page.Total, err)
	}
	if len(page.Items[0].Environments) != 1 {
		t.Fatal("environments must be loaded for listed applications")
	}
	last, _ := apps.ListApplications(ctx, application.Filter{Page: 3, PerPage: 2}.Normalize())
	if len(last.Items) != 1 || last.Items[0].Slug != "zeta" {
		t.Fatalf("page 3 = %+v", last.Items)
	}

	found, _ := apps.ListApplications(ctx, application.Filter{Search: "API"}.Normalize())
	if found.Total != 1 || found.Items[0].Slug != "billing-api" {
		t.Fatalf("search = %+v", found)
	}
	none, _ := apps.ListApplications(ctx, application.Filter{Search: "%"}.Normalize())
	if none.Total != 0 {
		t.Fatal("search must treat % literally")
	}
}
