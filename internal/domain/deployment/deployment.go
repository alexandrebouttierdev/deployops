// Package deployment models deployments, their steps and the state machine
// that governs them (specification §11.2, ADR-009).
package deployment

import (
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/application"
)

// Status of a deployment.
type Status string

const (
	Queued    Status = "queued"
	Preparing Status = "preparing"
	Building  Status = "building"
	Scanning  Status = "scanning"
	Blocked   Status = "blocked"
	Deploying Status = "deploying"
	Verifying Status = "verifying"
	Succeeded Status = "succeeded"
	Failed    Status = "failed"
	Cancelled Status = "cancelled"
)

// Statuses lists every status, in pipeline order.
var Statuses = []Status{Queued, Preparing, Building, Scanning, Blocked, Deploying, Verifying, Succeeded, Failed, Cancelled}

// Terminal reports whether no further transition is possible.
func (s Status) Terminal() bool {
	return s == Succeeded || s == Failed || s == Cancelled || s == Blocked
}

// Active reports whether a Worker is processing the deployment.
func (s Status) Active() bool {
	return s == Preparing || s == Building || s == Scanning || s == Deploying || s == Verifying
}

// Valid reports whether s is a known status.
func (s Status) Valid() bool {
	for _, v := range Statuses {
		if v == s {
			return true
		}
	}
	return false
}

// forward lists the normal transitions; failed and cancelled are reachable
// from every non-terminal status.
var forward = map[Status][]Status{
	Queued:    {Preparing},
	Preparing: {Building, Deploying}, // Deploying: redeploy without build
	Building:  {Scanning},
	Scanning:  {Deploying, Blocked},
	Deploying: {Verifying},
	Verifying: {Succeeded},
}

// CanTransition reports whether from → to is allowed.
func CanTransition(from, to Status) bool {
	if from.Terminal() || !to.Valid() {
		return false
	}
	if to == Failed || to == Cancelled {
		return true
	}
	for _, next := range forward[from] {
		if next == to {
			return true
		}
	}
	return false
}

// ErrInvalidTransition reports a refused transition.
var ErrInvalidTransition = errors.New("invalid deployment transition")

// CheckTransition returns ErrInvalidTransition unless from → to is allowed.
func CheckTransition(from, to Status) error {
	if !CanTransition(from, to) {
		return fmt.Errorf("%w: %s → %s", ErrInvalidTransition, from, to)
	}
	return nil
}

// Trigger tells what created a deployment.
type Trigger string

const (
	TriggerWebhook  Trigger = "webhook"
	TriggerManual   Trigger = "manual"
	TriggerRedeploy Trigger = "redeploy"
)

// StepName identifies a pipeline step.
type StepName string

const (
	StepPrepare StepName = "prepare"
	StepClone   StepName = "clone"
	StepBuild   StepName = "build"
	StepScan    StepName = "scan"
	StepDeploy  StepName = "deploy"
	StepVerify  StepName = "verify"
)

// Steps lists every step in execution order.
var Steps = []StepName{StepPrepare, StepClone, StepBuild, StepScan, StepDeploy, StepVerify}

// StepStatus is the state of one step.
type StepStatus string

const (
	StepPending   StepStatus = "pending"
	StepRunning   StepStatus = "running"
	StepSucceeded StepStatus = "succeeded"
	StepFailed    StepStatus = "failed"
	StepSkipped   StepStatus = "skipped"
	StepCancelled StepStatus = "cancelled"
)

// Step is one traced stage of a deployment.
type Step struct {
	Name         StepName
	Status       StepStatus
	StartedAt    *time.Time
	EndedAt      *time.Time
	ErrorSummary string
}

// Config is the application configuration frozen with a deployment, so
// that it can be redeployed as it was (§13.4).
type Config struct {
	Slug            string `json:"slug"`
	BuildContext    string `json:"build_context"`
	DockerfilePath  string `json:"dockerfile_path"`
	ContainerPort   int    `json:"container_port"`
	HealthCheckPath string `json:"health_check_path"`
}

// ConfigOf freezes the configuration of an application.
func ConfigOf(app application.Application) Config {
	return Config{
		Slug: app.Slug, BuildContext: app.BuildContext, DockerfilePath: app.DockerfilePath,
		ContainerPort: app.ContainerPort, HealthCheckPath: app.HealthCheckPath,
	}
}

// Deployment is one execution of the pipeline for an application
// environment.
type Deployment struct {
	ID                 uuid.UUID
	ApplicationID      uuid.UUID
	Environment        application.Environment
	Status             Status
	Trigger            Trigger
	TriggeredBy        uuid.UUID // zero for webhooks
	WebhookDeliveryID  uuid.UUID // zero unless Trigger is webhook
	SourceDeploymentID uuid.UUID // zero unless Trigger is redeploy
	Branch             string
	CommitSHA          string
	CommitMessage      string
	ImageRef           string
	ImageDigest        string
	Config             Config
	ComposeFile        string
	ErrorSummary       string
	// GateStatus is empty until the Security Gate ran (ADR-012).
	GateStatus        string
	GateSummary       string
	HasSBOM           bool
	Steps             []Step
	QueuedAt          time.Time
	StartedAt         *time.Time
	FinishedAt        *time.Time
	CancelRequestedAt *time.Time
	UpdatedAt         time.Time
}

// NeedsBuild reports whether the pipeline builds an image.
func (d Deployment) NeedsBuild() bool { return d.Trigger != TriggerRedeploy }

// PlannedSteps returns the initial steps of a deployment: a redeploy skips
// clone, build and scan (its image was already analysed).
func PlannedSteps(t Trigger) []Step {
	out := make([]Step, 0, len(Steps))
	for _, name := range Steps {
		st := StepPending
		switch {
		case t == TriggerRedeploy && (name == StepClone || name == StepBuild || name == StepScan):
			st = StepSkipped
		}
		out = append(out, Step{Name: name, Status: st})
	}
	return out
}

// ImageRepository is the local image name of an application.
func ImageRepository(slug string) string { return "deployops/" + slug }

// ImageTag is the tag of an image built for a commit by a deployment.
func ImageTag(slug, commitSHA string, id uuid.UUID) string {
	short := commitSHA
	if len(short) > 12 {
		short = short[:12]
	}
	return ImageRepository(slug) + ":" + short + "-" + id.String()[:8]
}

// PinnedImage is the immutable reference deployed by Compose: the local
// image ID (equal to the OCI manifest digest with the containerd image
// store), which works with both Docker image stores (ADR-008).
func PinnedImage(digest string) string { return digest }

// Errors reported by stores.
var (
	ErrNotFound       = errors.New("deployment not found")
	ErrStaleStatus    = errors.New("deployment status changed concurrently")
	ErrAlreadyCreated = errors.New("deployment already created for this delivery")
)

// Filter selects deployments in a history.
type Filter struct {
	ApplicationID uuid.UUID
	Environment   application.Environment // empty: all
	Page          int
	PerPage       int
}

// Page sizes of histories.
const (
	DefaultPerPage = 20
	MaxPerPage     = 100
)

// Normalize applies defaults and bounds.
func (f Filter) Normalize() Filter {
	if f.Page < 1 {
		f.Page = 1
	}
	if f.PerPage < 1 {
		f.PerPage = DefaultPerPage
	}
	if f.PerPage > MaxPerPage {
		f.PerPage = MaxPerPage
	}
	return f
}

// List is one page of a history.
type List struct {
	Items []Deployment
	Total int
}

// Recent is a deployment with the name of its application: the history of
// the whole instance, across applications (dashboard).
type Recent struct {
	Deployment
	ApplicationName string
	ApplicationSlug string
}

// RecentList is one page of the history of the whole instance.
type RecentList struct {
	Items []Recent
	Total int
}

// LogLine is one line of deployment output.
type LogLine struct {
	Seq       int64
	Step      StepName
	Stream    string // "stdout", "stderr" or "system"
	Line      string
	CreatedAt time.Time
}

// Log limits (ADR-009).
const (
	MaxLogLines     = 20000
	MaxLogLineBytes = 4096
)
