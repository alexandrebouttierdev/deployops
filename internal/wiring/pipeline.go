package wiring

import (
	"context"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"deployops/internal/config"
	"deployops/internal/domain/security"
	"deployops/internal/infrastructure/cmdexec"
	"deployops/internal/infrastructure/docker"
	"deployops/internal/infrastructure/gitsource"
	"deployops/internal/infrastructure/httpprobe"
	"deployops/internal/infrastructure/scanner"
	"deployops/internal/repository/postgres"
	"deployops/internal/usecase/envvars"
	"deployops/internal/usecase/gitconn"
	"deployops/internal/usecase/pipeline"
)

// Pipeline builds the deployment use case. In the API only triggers,
// cancellation and reads are used (routes is nil); the Worker also runs
// deployments and publishes their routes.
func Pipeline(cfg config.Config, pool, lockPool *pgxpool.Pool, gitConnections *gitconn.Service, vars *envvars.Service, queue pipeline.Queue, routes pipeline.Routing, notifier pipeline.Notifier, logger *slog.Logger) *pipeline.Service {
	d := cfg.Deploy
	client := docker.Client{Bin: d.DockerBin, Builder: d.Builder}
	return pipeline.NewService(pipeline.Deps{
		Store:        postgres.NewDeployments(pool).WithLockPool(lockPool),
		Applications: postgres.NewApplications(pool),
		Git:          gitConnections,
		Variables:    vars,
		Sources:      sources{git: gitsource.Git{Bin: d.GitBin}},
		Engine:       engine{c: client},
		Prober:       httpprobe.New(5 * time.Second),
		Queue:        queue,
		Logger:       logger.With("component", "pipeline"),
		Routing:      routes,
		Scanner: scannerAdapter{r: scanner.New(scanner.Options{
			DockerBin: d.DockerBin, CacheDir: filepath.Join(d.DataDir, "scan-cache"), CAFile: d.ScanCAFile,
			SemgrepConfig: d.SemgrepConfig,
		})},
		Security: postgres.NewSecurity(pool),
		Notifier: notifier,
	}, pipeline.Options{
		DataDir: d.DataDir, BuildTimeout: d.BuildTimeout, ScanTimeout: d.ScanTimeout, BuildConcurrency: d.BuildConcurrency,
		WaitTimeout: d.WaitTimeout, Stabilization: d.Stabilization, HealthTimeout: d.HealthTimeout,
		ImageRetention: d.ImageRetention, LogRetention: d.LogRetention,
	})
}

// scannerAdapter adapts the scanner runner to the pipeline port.
type scannerAdapter struct{ r *scanner.Runner }

func (a scannerAdapter) Run(ctx context.Context, req pipeline.ScanRequest, log func(string)) ([]security.ScanResult, error) {
	return a.r.Run(ctx, scanner.Request{
		SourceDir: req.SourceDir, Dockerfile: req.Dockerfile, ImageID: req.ImageID, WorkDir: req.WorkDir, Scanners: req.Scanners,
	}, log)
}

// sources adapts gitsource to the pipeline port.
type sources struct{ git gitsource.Git }

func (s sources) Fetch(ctx context.Context, r pipeline.FetchRequest, sink pipeline.Sink) error {
	return s.git.Fetch(ctx, gitsource.Request{CloneURL: r.CloneURL, Username: r.Username, Token: r.Token, CommitSHA: r.CommitSHA, Dir: r.Dir}, cmdexec.Sink(sink))
}

// engine adapts the Docker client to the pipeline port.
type engine struct{ c docker.Client }

func (e engine) Build(ctx context.Context, r pipeline.BuildRequest, sink pipeline.Sink) (string, error) {
	return e.c.Build(ctx, docker.BuildRequest{ContextDir: r.ContextDir, Dockerfile: r.Dockerfile, Tag: r.Tag, Labels: r.Labels}, cmdexec.Sink(sink))
}

func (e engine) Deploy(ctx context.Context, r pipeline.DeployRequest, sink pipeline.Sink) (string, error) {
	keys := make([]string, 0, len(r.Values))
	for k := range r.Values {
		keys = append(keys, k)
	}
	compose, err := docker.Render(docker.ComposeSpec{Project: r.Project, Image: r.ImageID, EnvKeys: keys, Labels: r.Labels})
	if err != nil {
		return "", err
	}
	err = e.c.Up(ctx, docker.UpRequest{
		Dir: r.Dir, Project: r.Project, Compose: compose, Env: docker.ComposeEnv(r.Values), WaitTimeout: r.WaitTimeout,
	}, cmdexec.Sink(sink))
	return string(compose), err
}

func (e engine) AppContainer(ctx context.Context, project string) (pipeline.Container, error) {
	c, err := e.c.AppContainer(ctx, project)
	return pipeline.Container{ID: c.ID, State: c.State, Health: c.Health, RestartCount: c.RestartCount, IP: c.IP}, err
}

func (e engine) ContainerLogs(ctx context.Context, id string, tail int, sink pipeline.Sink) error {
	return e.c.Logs(ctx, id, tail, cmdexec.Sink(sink))
}

func (e engine) ImageExists(ctx context.Context, ref string) bool { return e.c.ImageExists(ctx, ref) }

func (e engine) Images(ctx context.Context, pattern string) ([]pipeline.Image, error) {
	images, err := e.c.Images(ctx, pattern)
	out := make([]pipeline.Image, 0, len(images))
	for _, i := range images {
		out = append(out, pipeline.Image{ID: i.ID, Ref: i.Ref, Created: i.Created})
	}
	return out, err
}

func (e engine) RemoveImage(ctx context.Context, ref string) error { return e.c.RemoveImage(ctx, ref) }

// DockerChecker reports whether the Docker daemon answers (Worker readiness).
type DockerChecker struct{ Client docker.Client }

func (DockerChecker) Name() string { return "docker" }

func (c DockerChecker) Check(ctx context.Context) error { return c.Client.Ping(ctx) }

// BuilderChecker reports whether the dedicated BuildKit builder answers.
type BuilderChecker struct{ Client docker.Client }

func (BuilderChecker) Name() string { return "buildkit" }

func (c BuilderChecker) Check(ctx context.Context) error { return c.Client.CheckBuilder(ctx) }
