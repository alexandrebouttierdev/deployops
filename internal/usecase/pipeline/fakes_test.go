package pipeline

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/application"
	"deployops/internal/domain/deployment"
	"deployops/internal/domain/git"
	"deployops/internal/usecase/gitconn"
)

const (
	headSHA   = "6dcb09b5b57875f334f61aebed695e2e4193db5e"
	imageID   = "sha256:bf90d16ff4787ad01d1b6030b87cf90610c38cf145d33311d2a064be46af88d2"
	gitToken  = "ghp_TOKEN_value"
	secretVal = "db-s3cr3t-value"
)

// memStore is an in-memory Store with the same rules as PostgreSQL.
type memStore struct {
	mu     sync.Mutex
	deps   map[uuid.UUID]*deployment.Deployment
	logs   map[uuid.UUID][]deployment.LogLine
	locks  map[string]*sync.Mutex
	unproc []uuid.UUID
}

func newMemStore() *memStore {
	return &memStore{deps: map[uuid.UUID]*deployment.Deployment{}, logs: map[uuid.UUID][]deployment.LogLine{}, locks: map[string]*sync.Mutex{}}
}

func (m *memStore) Create(_ context.Context, d deployment.Deployment) (deployment.Deployment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if d.WebhookDeliveryID != uuid.Nil {
		for _, o := range m.deps {
			if o.WebhookDeliveryID == d.WebhookDeliveryID && o.Environment == d.Environment {
				return deployment.Deployment{}, deployment.ErrAlreadyCreated
			}
		}
	}
	d.UpdatedAt = d.QueuedAt
	cp := d
	m.deps[d.ID] = &cp
	return cp, nil
}

func (m *memStore) Get(_ context.Context, id uuid.UUID) (deployment.Deployment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.deps[id]
	if !ok {
		return deployment.Deployment{}, deployment.ErrNotFound
	}
	cp := *d
	cp.Steps = append([]deployment.Step(nil), d.Steps...)
	return cp, nil
}

func (m *memStore) List(_ context.Context, f deployment.Filter) (deployment.List, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out deployment.List
	for _, d := range m.deps {
		if d.ApplicationID == f.ApplicationID {
			out.Items = append(out.Items, *d)
		}
	}
	out.Total = len(out.Items)
	return out, nil
}

func (m *memStore) ListRecent(_ context.Context, f deployment.Filter) (deployment.RecentList, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out deployment.RecentList
	for _, d := range m.deps {
		if f.Environment == "" || d.Environment == f.Environment {
			out.Items = append(out.Items, deployment.Recent{Deployment: *d})
		}
	}
	out.Total = len(out.Items)
	return out, nil
}

func (m *memStore) Transition(_ context.Context, id uuid.UUID, from, to deployment.Status, summary string, at time.Time) error {
	if err := deployment.CheckTransition(from, to); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.deps[id]
	if d == nil || d.Status != from {
		return deployment.ErrStaleStatus
	}
	if d.CancelRequestedAt != nil && to != deployment.Cancelled && to != deployment.Failed && to != deployment.Blocked {
		return deployment.ErrStaleStatus
	}
	d.Status, d.UpdatedAt = to, at
	if summary != "" {
		d.ErrorSummary = summary
	}
	if to == deployment.Preparing {
		d.StartedAt = &at
	}
	if to.Terminal() {
		d.FinishedAt = &at
	}
	return nil
}

func (m *memStore) update(id uuid.UUID, f func(*deployment.Deployment)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if d := m.deps[id]; d != nil {
		f(d)
	}
	return nil
}

func (m *memStore) SetImage(_ context.Context, id uuid.UUID, ref, digest string, _ time.Time) error {
	return m.update(id, func(d *deployment.Deployment) { d.ImageRef, d.ImageDigest = ref, digest })
}
func (m *memStore) SetCommitMessage(_ context.Context, id uuid.UUID, msg string, _ time.Time) error {
	return m.update(id, func(d *deployment.Deployment) { d.CommitMessage = msg })
}
func (m *memStore) SetCompose(_ context.Context, id uuid.UUID, c string, _ time.Time) error {
	return m.update(id, func(d *deployment.Deployment) { d.ComposeFile = c })
}
func (m *memStore) Touch(_ context.Context, id uuid.UUID, at time.Time) (bool, error) {
	var requested bool
	err := m.update(id, func(d *deployment.Deployment) {
		d.UpdatedAt = at
		requested = d.CancelRequestedAt != nil
	})
	return requested, err
}
func (m *memStore) UpdateStep(_ context.Context, id uuid.UUID, name deployment.StepName, st deployment.StepStatus, summary string, _ time.Time) error {
	return m.update(id, func(d *deployment.Deployment) {
		for i := range d.Steps {
			if d.Steps[i].Name == name {
				d.Steps[i].Status, d.Steps[i].ErrorSummary = st, summary
			}
		}
	})
}
func (m *memStore) CloseOpenSteps(_ context.Context, id uuid.UUID, st deployment.StepStatus, _ time.Time) error {
	return m.update(id, func(d *deployment.Deployment) {
		for i := range d.Steps {
			if d.Steps[i].Status == deployment.StepPending || d.Steps[i].Status == deployment.StepRunning {
				d.Steps[i].Status = st
			}
		}
	})
}
func (m *memStore) RequestCancel(_ context.Context, id uuid.UUID, at time.Time) (deployment.Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.deps[id]
	if d == nil {
		return "", deployment.ErrNotFound
	}
	if d.CancelRequestedAt == nil {
		d.CancelRequestedAt = &at
	}
	return d.Status, nil
}
func (m *memStore) ListQueuedBefore(_ context.Context, before time.Time) ([]uuid.UUID, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []uuid.UUID
	for id, d := range m.deps {
		if d.Status == deployment.Queued && d.UpdatedAt.Before(before) {
			out = append(out, id)
		}
	}
	return out, nil
}
func (m *memStore) ListStaleActive(_ context.Context, before time.Time) (map[uuid.UUID]deployment.Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[uuid.UUID]deployment.Status{}
	for id, d := range m.deps {
		if d.Status.Active() && d.UpdatedAt.Before(before) {
			out[id] = d.Status
		}
	}
	return out, nil
}
func (m *memStore) ListUnprocessedDeliveries(context.Context, time.Time) ([]uuid.UUID, error) {
	return m.unproc, nil
}
func (m *memStore) RetainedDigests(context.Context, int) (map[string]bool, error) {
	return map[string]bool{imageID: true}, nil
}
func (m *memStore) Lock(_ context.Context, appID uuid.UUID, env application.Environment) (func(), error) {
	m.mu.Lock()
	l, ok := m.locks[appID.String()+string(env)]
	if !ok {
		l = &sync.Mutex{}
		m.locks[appID.String()+string(env)] = l
	}
	m.mu.Unlock()
	l.Lock()
	return l.Unlock, nil
}
func (m *memStore) NextLogSeq(_ context.Context, id uuid.UUID) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return int64(len(m.logs[id])), nil
}
func (m *memStore) AppendLogs(_ context.Context, id uuid.UUID, lines []deployment.LogLine) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.logs[id] = append(m.logs[id], lines...)
	return nil
}
func (m *memStore) ListLogs(_ context.Context, id uuid.UUID, after int64, limit int) ([]deployment.LogLine, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []deployment.LogLine
	for _, l := range m.logs[id] {
		if l.Seq > after && len(out) < limit {
			out = append(out, l)
		}
	}
	return out, nil
}
func (m *memStore) DeleteLogsBefore(context.Context, time.Time) (int64, error) { return 0, nil }

func (m *memStore) logText(id uuid.UUID) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var b bytes.Buffer
	for _, l := range m.logs[id] {
		b.WriteString(string(l.Step) + "|" + l.Stream + "|" + l.Line + "\n")
	}
	return b.String()
}

type fakeApps struct{ app application.Application }

func (f *fakeApps) GetApplication(_ context.Context, id uuid.UUID) (application.Application, error) {
	if id != f.app.ID {
		return application.Application{}, application.ErrNotFound
	}
	return f.app, nil
}

type fakeProvider struct{}

func (fakeProvider) Verify(context.Context) (git.Account, error) { return git.Account{}, nil }
func (fakeProvider) ListRepositories(context.Context, git.PageRequest) (git.Page[git.Repository], error) {
	return git.Page[git.Repository]{}, nil
}
func (fakeProvider) GetRepository(context.Context, string) (git.Repository, error) {
	return git.Repository{}, nil
}
func (fakeProvider) ListBranches(context.Context, string, git.PageRequest) (git.Page[git.Branch], error) {
	return git.Page[git.Branch]{}, nil
}
func (fakeProvider) GetCommit(_ context.Context, _ string, ref string) (git.Commit, error) {
	if ref == "short" {
		return git.Commit{SHA: "6dcb09b5"}, nil
	}
	if ref == "main" || ref == headSHA {
		return git.Commit{SHA: headSHA, Message: "Fix login\n\nDetails"}, nil
	}
	return git.Commit{}, git.ErrNotFound
}
func (fakeProvider) CloneCredentials() (string, git.Token) { return "x-access-token", gitToken }

type fakeGit struct{}

func (fakeGit) Client(context.Context, uuid.UUID) (git.Connection, gitconn.Provider, error) {
	return git.Connection{Provider: git.GitHub}, fakeProvider{}, nil
}

type fakeVars struct{}

func (fakeVars) ResolveWithSecrets(context.Context, uuid.UUID, application.Environment) (map[string]string, []string, error) {
	return map[string]string{"PORT": "8080", "DB_PASSWORD": secretVal}, []string{secretVal}, nil
}

// fakeSources writes a Dockerfile and echoes the credentials it got.
type fakeSources struct {
	mu   sync.Mutex
	reqs []FetchRequest
	err  error
}

func (f *fakeSources) Fetch(_ context.Context, req FetchRequest, sink Sink) error {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	f.mu.Unlock()
	sink("stderr", "Authorization with token "+req.Token)
	if f.err != nil {
		return f.err
	}
	return os.WriteFile(filepath.Join(req.Dir, "Dockerfile"), []byte("FROM scratch\n"), 0o644)
}

// fakeEngine scripts Docker.
type fakeEngine struct {
	mu          sync.Mutex
	builds      int
	deploys     []DeployRequest
	buildErr    error
	deployErr   error
	buildBlock  chan struct{}
	container   Container
	containerFn func(call int) Container
	calls       int
	images      map[string]bool
	listed      []Image
	removed     []string
}

func (f *fakeEngine) Build(ctx context.Context, _ BuildRequest, sink Sink) (string, error) {
	f.mu.Lock()
	f.builds++
	block := f.buildBlock
	f.mu.Unlock()
	sink("stdout", "#5 RUN echo "+secretVal)
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	if f.buildErr != nil {
		return "", f.buildErr
	}
	return imageID, nil
}

func (f *fakeEngine) Deploy(_ context.Context, req DeployRequest, _ Sink) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deploys = append(f.deploys, req)
	return "name: \"" + req.Project + "\"\n", f.deployErr
}

func (f *fakeEngine) AppContainer(context.Context, string) (Container, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.containerFn != nil {
		return f.containerFn(f.calls), nil
	}
	return f.container, nil
}

func (f *fakeEngine) ContainerLogs(_ context.Context, _ string, _ int, sink Sink) error {
	sink("stdout", "panic: cannot connect to database")
	return nil
}

func (f *fakeEngine) ImageExists(_ context.Context, ref string) bool { return f.images[ref] }

func (f *fakeEngine) Images(context.Context, string) ([]Image, error) { return f.listed, nil }

func (f *fakeEngine) RemoveImage(_ context.Context, ref string) error {
	f.removed = append(f.removed, ref)
	if ref == "deployops/api:in-use" {
		return errors.New("image is being used by running container")
	}
	return nil
}

type fakeProber struct {
	failures int
	calls    int
	urls     []string
}

func (p *fakeProber) Probe(_ context.Context, url string) error {
	p.calls++
	p.urls = append(p.urls, url)
	if p.calls <= p.failures {
		return errors.New("connection refused")
	}
	return nil
}

type fakeQueue struct {
	mu         sync.Mutex
	cancelErr  error
	deploys    []uuid.UUID
	cancels    []uuid.UUID
	deliveries []uuid.UUID
}

func (q *fakeQueue) EnqueueDeployment(_ context.Context, id uuid.UUID) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.deploys = append(q.deploys, id)
	return nil
}
func (q *fakeQueue) RequeueDeployment(ctx context.Context, id uuid.UUID) (bool, error) {
	return true, q.EnqueueDeployment(ctx, id)
}
func (q *fakeQueue) CancelDeployment(_ context.Context, id uuid.UUID) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.cancels = append(q.cancels, id)
	return q.cancelErr
}
func (q *fakeQueue) EnqueueDelivery(_ context.Context, id uuid.UUID) error {
	q.deliveries = append(q.deliveries, id)
	return nil
}

func discard() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func stepStatuses(d deployment.Deployment) map[deployment.StepName]deployment.StepStatus {
	out := map[deployment.StepName]deployment.StepStatus{}
	for _, s := range d.Steps {
		out[s.Name] = s.Status
	}
	return out
}

func sortedIDs(ids []uuid.UUID) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id.String()
	}
	sort.Strings(out)
	return out
}

func (f *fakeEngine) buildCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.builds
}
