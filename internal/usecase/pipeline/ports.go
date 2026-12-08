// Package pipeline creates and runs deployments (specification §11,
// ADR-009): triggers (webhook, manual, redeploy), the Worker pipeline
// (clone, build, deploy, verify), cancellation, reconciliation and
// retention.
package pipeline

import (
	"context"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/application"
	"deployops/internal/domain/deployment"
	"deployops/internal/domain/git"
	"deployops/internal/domain/route"
	"deployops/internal/usecase/gitconn"
)

// Store persists deployments.
type Store interface {
	Create(ctx context.Context, d deployment.Deployment) (deployment.Deployment, error)
	Get(ctx context.Context, id uuid.UUID) (deployment.Deployment, error)
	List(ctx context.Context, f deployment.Filter) (deployment.List, error)
	ListRecent(ctx context.Context, f deployment.Filter) (deployment.RecentList, error)
	Transition(ctx context.Context, id uuid.UUID, from, to deployment.Status, errorSummary string, at time.Time) error
	SetImage(ctx context.Context, id uuid.UUID, ref, digest string, at time.Time) error
	SetCommitMessage(ctx context.Context, id uuid.UUID, msg string, at time.Time) error
	SetCompose(ctx context.Context, id uuid.UUID, compose string, at time.Time) error
	Touch(ctx context.Context, id uuid.UUID, at time.Time) (cancelRequested bool, err error)
	UpdateStep(ctx context.Context, id uuid.UUID, name deployment.StepName, st deployment.StepStatus, errorSummary string, at time.Time) error
	CloseOpenSteps(ctx context.Context, id uuid.UUID, st deployment.StepStatus, at time.Time) error
	RequestCancel(ctx context.Context, id uuid.UUID, at time.Time) (deployment.Status, error)
	ListQueuedBefore(ctx context.Context, before time.Time) ([]uuid.UUID, error)
	ListStaleActive(ctx context.Context, before time.Time) (map[uuid.UUID]deployment.Status, error)
	ListUnprocessedDeliveries(ctx context.Context, before time.Time) ([]uuid.UUID, error)
	RetainedDigests(ctx context.Context, keep int) (map[string]bool, error)
	Lock(ctx context.Context, appID uuid.UUID, env application.Environment) (func(), error)
	NextLogSeq(ctx context.Context, id uuid.UUID) (int64, error)
	AppendLogs(ctx context.Context, id uuid.UUID, lines []deployment.LogLine) error
	ListLogs(ctx context.Context, id uuid.UUID, after int64, limit int) ([]deployment.LogLine, error)
	DeleteLogsBefore(ctx context.Context, before time.Time) (int64, error)
}

// Applications reads applications.
type Applications interface {
	GetApplication(ctx context.Context, id uuid.UUID) (application.Application, error)
}

// GitClients gives the provider client of a Git connection.
type GitClients interface {
	Client(ctx context.Context, connectionID uuid.UUID) (git.Connection, gitconn.Provider, error)
}

// Variables resolves the variables of an environment, secrets decrypted.
type Variables interface {
	ResolveWithSecrets(ctx context.Context, appID uuid.UUID, env application.Environment) (map[string]string, []string, error)
}

// Sink receives output lines of external tools.
type Sink func(stream, line string)

// FetchRequest describes the sources to check out.
type FetchRequest struct {
	CloneURL  string
	Username  string
	Token     string
	CommitSHA string
	Dir       string
}

// Sources checks out a commit.
type Sources interface {
	Fetch(ctx context.Context, req FetchRequest, sink Sink) error
}

// BuildRequest describes an image build.
type BuildRequest struct {
	ContextDir string
	Dockerfile string
	Tag        string
	Labels     map[string]string
}

// DeployRequest describes a Compose deployment.
type DeployRequest struct {
	Project     string
	Dir         string
	ImageID     string
	Values      map[string]string
	Labels      map[string]string
	WaitTimeout time.Duration
}

// Container is the state of the application container.
type Container struct {
	ID           string
	State        string
	Health       string
	RestartCount int
	IP           string
}

// Image is a local tagged image.
type Image struct {
	ID string
	// Ref is "repository:tag".
	Ref     string
	Created time.Time
}

// Engine builds images and runs Compose projects (Docker).
type Engine interface {
	Build(ctx context.Context, req BuildRequest, sink Sink) (imageID string, err error)
	// Deploy renders the Compose file, starts the project and returns the
	// rendered file (without variable values).
	Deploy(ctx context.Context, req DeployRequest, sink Sink) (compose string, err error)
	AppContainer(ctx context.Context, project string) (Container, error)
	ContainerLogs(ctx context.Context, containerID string, tail int, sink Sink) error
	ImageExists(ctx context.Context, ref string) bool
	// Images lists local images matching a pattern such as deployops/*.
	Images(ctx context.Context, pattern string) ([]Image, error)
	RemoveImage(ctx context.Context, ref string) error
}

// Prober checks an HTTP endpoint (2xx or 3xx).
type Prober interface {
	Probe(ctx context.Context, url string) error
}

// Routing publishes the Traefik routes of an environment and attaches
// Traefik to its network (ADR-010).
type Routing interface {
	SyncEnvironment(ctx context.Context, t route.Target) error
}

// Queue enqueues and cancels Worker tasks.
type Queue interface {
	EnqueueDeployment(ctx context.Context, id uuid.UUID) error
	RequeueDeployment(ctx context.Context, id uuid.UUID) (bool, error)
	CancelDeployment(ctx context.Context, id uuid.UUID) error
	EnqueueDelivery(ctx context.Context, id uuid.UUID) error
}
