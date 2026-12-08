//go:build e2e

// Package e2e runs the deployment pipeline against real PostgreSQL, Docker
// and BuildKit (make builder), with a local Git repository. Only the Git
// provider API is faked. Run with:
//
//	DEPLOYOPS_TEST_DATABASE_URL=… go test -tags e2e ./internal/e2e/
package e2e

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"deployops/internal/domain/application"
	"deployops/internal/domain/authz"
	"deployops/internal/domain/deployment"
	"deployops/internal/domain/git"
	"deployops/internal/domain/security"
	"deployops/internal/domain/user"
	"deployops/internal/infrastructure/cmdexec"
	"deployops/internal/infrastructure/docker"
	"deployops/internal/infrastructure/encryption"
	"deployops/internal/infrastructure/gitsource"
	"deployops/internal/infrastructure/httpprobe"
	"deployops/internal/infrastructure/scanner"
	"deployops/internal/repository/postgres"
	"deployops/internal/usecase/envvars"
	"deployops/internal/usecase/gitconn"
	"deployops/internal/usecase/pipeline"
	"deployops/migrations"
)

const appDockerfile = `FROM busybox:1.37
COPY www /www
CMD ["sh", "-c", "echo \"$GREETING\" > /www/greeting.txt && exec httpd -f -p 8080 -h /www"]
`

// localRepo is a bare repository served with file:// (the production
// source adapter only accepts HTTPS).
type localRepo struct {
	t    *testing.T
	work string
	bare string
}

func newLocalRepo(t *testing.T) *localRepo {
	root := t.TempDir()
	r := &localRepo{t: t, work: filepath.Join(root, "work"), bare: filepath.Join(root, "app.git")}
	if err := os.MkdirAll(filepath.Join(r.work, "www"), 0o755); err != nil {
		t.Fatal(err)
	}
	r.git(r.work, "init", "--quiet", "-b", "main")
	return r
}

func (r *localRepo) git(dir string, args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com", "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// commit writes files and returns the new commit SHA.
func (r *localRepo) commit(msg string, files map[string]string) string {
	for name, content := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(r.work, name)), 0o755); err != nil {
			r.t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(r.work, name), []byte(content), 0o644); err != nil {
			r.t.Fatal(err)
		}
	}
	r.git(r.work, "add", ".")
	r.git(r.work, "commit", "--quiet", "-m", msg)
	sha := r.git(r.work, "rev-parse", "HEAD")
	_ = os.RemoveAll(r.bare)
	r.git(filepath.Dir(r.bare), "clone", "--quiet", "--bare", r.work, r.bare)
	r.git(r.bare, "config", "uploadpack.allowAnySHA1InWant", "true")
	return sha
}

// fakeProvider answers like GitHub for the local repository.
type fakeProvider struct{ head func() string }

func (fakeProvider) Verify(context.Context) (git.Account, error) {
	return git.Account{ExternalID: "1", Login: "e2e"}, nil
}
func (fakeProvider) ListRepositories(context.Context, git.PageRequest) (git.Page[git.Repository], error) {
	return git.Page[git.Repository]{}, nil
}
func (fakeProvider) GetRepository(context.Context, string) (git.Repository, error) {
	return git.Repository{}, nil
}
func (fakeProvider) ListBranches(context.Context, string, git.PageRequest) (git.Page[git.Branch], error) {
	return git.Page[git.Branch]{}, nil
}
func (p fakeProvider) GetCommit(_ context.Context, _, ref string) (git.Commit, error) {
	return git.Commit{SHA: p.head(), Message: "commit " + ref}, nil
}
func (fakeProvider) CloneCredentials() (string, git.Token) {
	return "x-access-token", "e2e-token-value"
}

type fakeGit struct{ p fakeProvider }

func (g fakeGit) Client(context.Context, uuid.UUID) (git.Connection, gitconn.Provider, error) {
	return git.Connection{Provider: git.GitHub}, g.p, nil
}

type sources struct{ g gitsource.Git }

func (s sources) Fetch(ctx context.Context, r pipeline.FetchRequest, sink pipeline.Sink) error {
	return s.g.Fetch(ctx, gitsource.Request{CloneURL: r.CloneURL, Username: r.Username, Token: r.Token, CommitSHA: r.CommitSHA, Dir: r.Dir}, cmdexec.Sink(sink))
}

type engine struct{ c docker.Client }

func (e engine) Build(ctx context.Context, r pipeline.BuildRequest, sink pipeline.Sink) (string, error) {
	return e.c.Build(ctx, docker.BuildRequest{ContextDir: r.ContextDir, Dockerfile: r.Dockerfile, Tag: r.Tag, Labels: r.Labels}, cmdexec.Sink(sink))
}
func (e engine) Deploy(ctx context.Context, r pipeline.DeployRequest, sink pipeline.Sink) (string, error) {
	var keys []string
	for k := range r.Values {
		keys = append(keys, k)
	}
	compose, err := docker.Render(docker.ComposeSpec{Project: r.Project, Image: r.ImageID, EnvKeys: keys, Labels: r.Labels})
	if err != nil {
		return "", err
	}
	return string(compose), e.c.Up(ctx, docker.UpRequest{Dir: r.Dir, Project: r.Project, Compose: compose, Env: docker.ComposeEnv(r.Values), WaitTimeout: r.WaitTimeout}, cmdexec.Sink(sink))
}
func (e engine) AppContainer(ctx context.Context, project string) (pipeline.Container, error) {
	c, err := e.c.AppContainer(ctx, project)
	return pipeline.Container{ID: c.ID, State: c.State, Health: c.Health, RestartCount: c.RestartCount, IP: c.IP}, err
}
func (e engine) ContainerLogs(ctx context.Context, id string, tail int, sink pipeline.Sink) error {
	return e.c.Logs(ctx, id, tail, cmdexec.Sink(sink))
}
func (e engine) ImageExists(ctx context.Context, ref string) bool { return e.c.ImageExists(ctx, ref) }
func (e engine) Images(ctx context.Context, p string) ([]pipeline.Image, error) {
	imgs, err := e.c.Images(ctx, p)
	var out []pipeline.Image
	for _, i := range imgs {
		out = append(out, pipeline.Image{ID: i.ID, Ref: i.Ref, Created: i.Created})
	}
	return out, err
}
func (e engine) RemoveImage(ctx context.Context, ref string) error { return e.c.RemoveImage(ctx, ref) }

type noQueue struct{}

func (noQueue) EnqueueDeployment(context.Context, uuid.UUID) error { return nil }
func (noQueue) RequeueDeployment(context.Context, uuid.UUID) (bool, error) {
	return false, nil
}
func (noQueue) CancelDeployment(context.Context, uuid.UUID) error  { return nil }
func (noQueue) EnqueueDelivery(context.Context, uuid.UUID) error   { return nil }

func setupDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("DEPLOYOPS_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("DEPLOYOPS_TEST_DATABASE_URL is required")
	}
	ctx := context.Background()
	pool, err := postgres.NewPool(ctx, postgres.Options{URL: url, MaxConns: 8})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if !strings.HasSuffix(pool.Config().ConnConfig.Database, "_test") {
		t.Fatal("refusing to run against a database not ending with _test")
	}
	db := stdlib.OpenDBFromPool(pool)
	defer db.Close()
	provider, err := goose.NewProvider(goose.DialectPostgres, db, migrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "TRUNCATE users, git_connections CASCADE"); err != nil {
		t.Fatal(err)
	}
	return pool
}

func TestPipelineEndToEnd(t *testing.T) {
	pool := setupDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	// Data: user, Git connection, application with a secret variable.
	users := postgres.NewUsers(pool)
	admin, err := users.CreateInitialAdministrator(ctx, "e2e@example.com", "$argon2id$x")
	if err != nil {
		t.Fatal(err)
	}
	keyText, _ := encryption.GenerateKey(nil)
	key, _ := encryption.ParseKey(keyText)
	keys, _ := encryption.NewKeyring(key)
	conn, err := postgres.NewGitConnections(pool).CreateConnection(ctx, git.Connection{
		ID: uuid.New(), Provider: git.GitHub, Name: "e2e", APIURL: "https://api.github.com", ExternalAccountID: "1",
		AccountLogin: "e2e", Status: git.ConnectionActive, LastVerifiedAt: time.Now(), CreatedBy: admin.ID,
	}, []byte("unused"))
	if err != nil {
		t.Fatal(err)
	}

	repo := newLocalRepo(t)
	head := repo.commit("first", map[string]string{"Dockerfile": appDockerfile, "www/health": "ok\n"})
	slug := fmt.Sprintf("e2e-%d", time.Now().UnixNano()%1_000_000)
	apps := postgres.NewApplications(pool)
	app, err := apps.CreateApplication(ctx, application.Application{
		Slug: slug, Name: "E2E", BuildContext: ".", DockerfilePath: "Dockerfile", ContainerPort: 8080, HealthCheckPath: "/health",
		Environments: []application.EnvironmentConfig{{Environment: application.Production, Branch: "main"}},
	}, conn.ID, git.Repository{ExternalID: "1", FullName: "local/app", DefaultBranch: "main", CloneURL: "file://" + repo.bare, WebURL: "https://example.invalid"})
	if err != nil {
		t.Fatal(err)
	}
	vars := envvars.NewService(postgres.NewEnvVars(pool), keys, logger, nil)
	principal := authz.Principal{UserID: admin.ID, Role: user.RoleAdministrator}
	if _, err := vars.Set(ctx, principal, app.ID, "production", "GREETING", envvars.SetInput{Value: "bonjour-secret-42", IsSecret: true}); err != nil {
		t.Fatal(err)
	}

	// Security Gate (ADR-012): offline scanners keep the test fast and
	// deterministic; the six tools are exercised by make test-docker.
	sec := postgres.NewSecurity(pool)
	if err := sec.PutPolicy(ctx, app.ID, security.Policy{
		Mode: security.Enforce, Scanners: []security.Scanner{security.Gitleaks, security.Hadolint, security.Syft},
		RequiredScanners: []security.Scanner{security.Gitleaks}, MaxFindings: map[security.Severity]int{security.Critical: 0},
		BlockOnSecrets: true,
	}, admin.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()

	client := docker.Client{Builder: "deployops"}
	if err := client.CheckBuilder(ctx); err != nil {
		t.Fatalf("builder unavailable (make builder): %v", err)
	}
	project := application.ComposeProject(slug, application.Production)
	t.Cleanup(func() {
		_ = client.Down(context.Background(), project, nil)
		imgs, _ := client.Images(context.Background(), "deployops/"+slug)
		for _, i := range imgs {
			_ = client.RemoveImage(context.Background(), i.Ref)
		}
	})

	svc := pipeline.NewService(pipeline.Deps{
		Store: postgres.NewDeployments(pool), Applications: apps, Git: fakeGit{p: fakeProvider{head: func() string { return head }}},
		Variables: vars, Sources: sources{g: gitsource.Git{AllowFile: true}}, Engine: engine{c: client},
		Prober: httpprobe.New(5 * time.Second), Queue: noQueue{}, Logger: logger,
		Scanner:  scanners{r: scanner.New(scanner.Options{CacheDir: filepath.Join(t.TempDir(), "scan-cache")})},
		Security: sec,
	}, pipeline.Options{DataDir: dataDir, Stabilization: 3 * time.Second, HealthTimeout: 30 * time.Second, PollInterval: 500 * time.Millisecond})

	run := func(d deployment.Deployment) deployment.Deployment {
		t.Helper()
		if err := svc.Run(ctx, d.ID); err != nil {
			t.Fatal(err)
		}
		got, err := svc.Get(ctx, principal, d.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	logsOf := func(id uuid.UUID) string {
		lines, _ := svc.Logs(ctx, principal, id, 0, pipeline.MaxLogPage)
		var b strings.Builder
		for _, l := range lines {
			b.WriteString(l.Line + "\n")
		}
		return b.String()
	}

	// 1. A repository with a Dockerfile is built, deployed and verified.
	d1, err := svc.Deploy(ctx, principal, app.ID, "production")
	if err != nil {
		t.Fatal(err)
	}
	d1 = run(d1)
	if d1.Status != deployment.Succeeded {
		t.Fatalf("first deployment = %s %q\n%s", d1.Status, d1.ErrorSummary, logsOf(d1.ID))
	}
	if !strings.HasPrefix(d1.ImageDigest, "sha256:") || !client.ImageExists(ctx, d1.ImageDigest) || !strings.Contains(d1.ComposeFile, d1.ImageDigest) {
		t.Fatalf("image = %q, compose:\n%s", d1.ImageDigest, d1.ComposeFile)
	}
	if strings.Contains(d1.ComposeFile, "bonjour-secret-42") || strings.Contains(logsOf(d1.ID), "e2e-token-value") {
		t.Fatal("secrets must appear neither in the Compose file nor in the logs")
	}
	if d1.GateStatus != "passed" || !d1.HasSBOM {
		t.Fatalf("security gate = %q %q, sbom %v\n%s", d1.GateStatus, d1.GateSummary, d1.HasSBOM, logsOf(d1.ID))
	}
	if scans, _ := sec.ListScans(ctx, d1.ID); len(scans) != 3 || scans[2].Scanner != security.Syft || scans[2].Components == 0 {
		t.Fatalf("scans = %+v", scans)
	}
	c, err := client.AppContainer(ctx, project)
	if err != nil || c.State != "running" {
		t.Fatalf("container = %+v, %v", c, err)
	}
	if body := get(t, "http://"+c.IP+":8080/greeting.txt"); strings.TrimSpace(body) != "bonjour-secret-42" {
		t.Fatalf("the secret variable must reach the container, got %q", body)
	}

	// 2. A new commit is deployed.
	head = repo.commit("second", map[string]string{"www/version.txt": "v2\n"})
	d2, _ := svc.Deploy(ctx, principal, app.ID, "production")
	d2 = run(d2)
	if d2.Status != deployment.Succeeded || d2.ImageDigest == d1.ImageDigest {
		t.Fatalf("second deployment = %s %q", d2.Status, d2.ErrorSummary)
	}
	c, _ = client.AppContainer(ctx, project)
	if body := get(t, "http://"+c.IP+":8080/version.txt"); strings.TrimSpace(body) != "v2" {
		t.Fatalf("v2 must be served, got %q", body)
	}

	// 3. The previous version is redeployed by digest, without build.
	re, err := svc.Redeploy(ctx, principal, d1.ID)
	if err != nil {
		t.Fatal(err)
	}
	re = run(re)
	if re.Status != deployment.Succeeded || re.ImageDigest != d1.ImageDigest {
		t.Fatalf("redeploy = %s %q", re.Status, re.ErrorSummary)
	}
	c, _ = client.AppContainer(ctx, project)
	resp, err := http.Get("http://" + c.IP + ":8080/version.txt")
	if err == nil {
		resp.Body.Close()
	}
	if err != nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("v1 has no version.txt: %v %v", err, resp)
	}

	// 4. A broken Dockerfile fails with a persisted, understandable reason.
	head = repo.commit("broken", map[string]string{"Dockerfile": "FROM busybox:1.37\nRUN exit 3\n"})
	d4, _ := svc.Deploy(ctx, principal, app.ID, "production")
	d4 = run(d4)
	if d4.Status != deployment.Failed || !strings.Contains(d4.ErrorSummary, "build") {
		t.Fatalf("broken build = %s %q", d4.Status, d4.ErrorSummary)
	}
	if !strings.Contains(logsOf(d4.ID), "exit 3") {
		t.Fatal("the build output must be kept in the logs")
	}
	// The running version is untouched.
	if c2, _ := client.AppContainer(ctx, project); c2.ID != c.ID || c2.State != "running" {
		t.Fatal("a failed build must not touch the running container")
	}

	// 5. A committed secret blocks the deployment, with a reason that
	// names the rule and the file but never the value.
	token := "gh" + "p_" + strings.Repeat("aB3dE5fG7h", 3) + "J9kL2m"
	head = repo.commit("leak", map[string]string{"Dockerfile": appDockerfile, "config/prod.env": "GITHUB_TOKEN=" + token + "\n"})
	d5, _ := svc.Deploy(ctx, principal, app.ID, "production")
	d5 = run(d5)
	if d5.Status != deployment.Blocked || d5.GateStatus != "failed" || !strings.Contains(d5.ErrorSummary, "config/prod.env:1") {
		t.Fatalf("leak = %s %q gate %q\n%s", d5.Status, d5.ErrorSummary, d5.GateStatus, logsOf(d5.ID))
	}
	if strings.Contains(d5.ErrorSummary, token) || strings.Contains(logsOf(d5.ID), token) {
		t.Fatal("the secret must not appear in the reason or the logs")
	}
	findings, _, _ := sec.ListFindings(ctx, d5.ID, security.FindingFilter{Category: security.Secret, Limit: 10})
	if len(findings) != 1 || findings[0].Location != "config/prod.env:1" {
		t.Fatalf("findings = %+v", findings)
	}
	if c2, _ := client.AppContainer(ctx, project); c2.ID != c.ID {
		t.Fatal("a blocked image must not be deployed")
	}
}

// scanners adapts the scanner runner to the pipeline port.
type scanners struct{ r *scanner.Runner }

func (s scanners) Run(ctx context.Context, req pipeline.ScanRequest, log func(string)) ([]security.ScanResult, error) {
	return s.r.Run(ctx, scanner.Request{
		SourceDir: req.SourceDir, Dockerfile: req.Dockerfile, ImageID: req.ImageID, WorkDir: req.WorkDir, Scanners: req.Scanners,
	}, log)
}

func get(t *testing.T, url string) string {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}
