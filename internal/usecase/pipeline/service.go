package pipeline

import (
	"log/slog"
	"time"
)

// Options configures the pipeline (ADR-008, ADR-009).
type Options struct {
	// DataDir holds build checkouts and Compose projects.
	DataDir string
	// BuildTimeout bounds one image build.
	BuildTimeout time.Duration
	// ScanTimeout bounds all the security scanners of a deployment.
	ScanTimeout time.Duration
	// BuildConcurrency is the number of simultaneous builds (ADR-008: 1).
	BuildConcurrency int
	// WaitTimeout bounds docker compose up --wait.
	WaitTimeout time.Duration
	// Stabilization is how long the container must stay up.
	Stabilization time.Duration
	// HealthTimeout bounds the HTTP health check.
	HealthTimeout time.Duration
	// ImageRetention is the number of successful deployments whose images
	// are kept per application environment.
	ImageRetention int
	// LogRetention is how long deployment logs are kept.
	LogRetention time.Duration
	// StaleAfter marks an active deployment without progress as interrupted.
	StaleAfter time.Duration
	// Heartbeat is the interval of progress updates while running.
	Heartbeat time.Duration
	// PollInterval is the period of container and health polling.
	PollInterval time.Duration
	Now          func() time.Time
}

func (o Options) withDefaults() Options {
	def := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	def(&o.BuildTimeout, 20*time.Minute)
	def(&o.ScanTimeout, 10*time.Minute)
	def(&o.WaitTimeout, 2*time.Minute)
	def(&o.Stabilization, 15*time.Second)
	def(&o.HealthTimeout, time.Minute)
	def(&o.LogRetention, 90*24*time.Hour)
	def(&o.StaleAfter, 50*time.Minute)
	def(&o.Heartbeat, 30*time.Second)
	def(&o.PollInterval, 2*time.Second)
	if o.BuildConcurrency < 1 {
		o.BuildConcurrency = 1
	}
	if o.ImageRetention < 1 {
		o.ImageRetention = 5
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.DataDir == "" {
		o.DataDir = "var"
	}
	return o
}

// Service is the deployment use case.
type Service struct {
	store    Store
	apps     Applications
	git      GitClients
	vars     Variables
	sources  Sources
	engine   Engine
	prober   Prober
	queue    Queue
	logger   *slog.Logger
	routing  Routing
	scanner  Scanner
	security SecurityStore
	notifier Notifier
	opts     Options
	builds   chan struct{}
}

// Deps groups the collaborators of the service. Sources, Engine and Prober
// are only needed by the Worker.
type Deps struct {
	Store        Store
	Applications Applications
	Git          GitClients
	Variables    Variables
	Sources      Sources
	Engine       Engine
	Prober       Prober
	Queue        Queue
	Logger       *slog.Logger
	// Routing publishes the routes of the environment once deployed
	// (Worker only, optional).
	Routing Routing
	// Scanner and Security run the security analyses (Worker only); the
	// scan step is skipped when either is nil.
	Scanner  Scanner
	Security SecurityStore
	// Notifier publishes the outcome of deployments (Worker only,
	// optional).
	Notifier Notifier
}

// NewService assembles the use case.
func NewService(d Deps, opts Options) *Service {
	opts = opts.withDefaults()
	return &Service{
		store: d.Store, apps: d.Applications, git: d.Git, vars: d.Variables, sources: d.Sources,
		engine: d.Engine, prober: d.Prober, queue: d.Queue, logger: d.Logger, routing: d.Routing, scanner: d.Scanner, security: d.Security, notifier: d.Notifier, opts: opts,
		builds: make(chan struct{}, opts.BuildConcurrency),
	}
}

func (s *Service) now() time.Time { return s.opts.Now().UTC() }
