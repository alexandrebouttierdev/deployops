package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"deployops/internal/domain/application"
	"deployops/internal/domain/deployment"
	"deployops/internal/repository/postgres/sqlcgen"
)

// Deployments persists deployments, their steps and logs.
type Deployments struct {
	pool     *pgxpool.Pool
	lockPool *pgxpool.Pool
	q        *sqlcgen.Queries
}

// NewDeployments returns the deployment repository.
func NewDeployments(pool *pgxpool.Pool) *Deployments {
	return &Deployments{pool: pool, lockPool: pool, q: sqlcgen.New(pool)}
}

// WithLockPool uses a separate pool for the worker's long-lived advisory locks.
func (r Deployments) WithLockPool(pool *pgxpool.Pool) *Deployments {
	if pool != nil {
		r.lockPool = pool
	}
	return &r
}

func nullUUID(id uuid.UUID) uuid.NullUUID { return uuid.NullUUID{UUID: id, Valid: id != uuid.Nil} }

// Create inserts a queued deployment and its planned steps. A second
// deployment for the same webhook delivery and environment is refused with
// deployment.ErrAlreadyCreated.
func (r *Deployments) Create(ctx context.Context, d deployment.Deployment) (deployment.Deployment, error) {
	cfg, err := json.Marshal(d.Config)
	if err != nil {
		return deployment.Deployment{}, fmt.Errorf("encode config: %w", err)
	}
	err = pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		q := r.q.WithTx(tx)
		_, err := q.InsertDeployment(ctx, sqlcgen.InsertDeploymentParams{
			ID: d.ID, ApplicationID: d.ApplicationID, Environment: string(d.Environment), Trigger: string(d.Trigger),
			TriggeredBy: nullUUID(d.TriggeredBy), WebhookDeliveryID: nullUUID(d.WebhookDeliveryID),
			SourceDeploymentID: nullUUID(d.SourceDeploymentID), Branch: d.Branch, CommitSha: d.CommitSHA,
			CommitMessage: d.CommitMessage, ImageRef: d.ImageRef, ImageDigest: d.ImageDigest, Config: cfg, QueuedAt: d.QueuedAt,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return deployment.ErrAlreadyCreated
		}
		if pgErrCode(err) == pgForeignKeyViolation {
			return application.ErrEnvironmentNotFound
		}
		if err != nil {
			return fmt.Errorf("insert deployment: %w", err)
		}
		for i, s := range d.Steps {
			if err := q.InsertDeploymentStep(ctx, sqlcgen.InsertDeploymentStepParams{
				DeploymentID: d.ID, Name: string(s.Name), Position: int16(i), Status: string(s.Status),
			}); err != nil {
				return fmt.Errorf("insert step %s: %w", s.Name, err)
			}
		}
		return nil
	})
	if err != nil {
		return deployment.Deployment{}, err
	}
	return r.Get(ctx, d.ID)
}

// Get returns a deployment with its steps.
func (r *Deployments) Get(ctx context.Context, id uuid.UUID) (deployment.Deployment, error) {
	row, err := r.q.GetDeployment(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return deployment.Deployment{}, deployment.ErrNotFound
	}
	if err != nil {
		return deployment.Deployment{}, fmt.Errorf("get deployment: %w", err)
	}
	out := []deployment.Deployment{toDeployment(row)}
	if err := r.attachSteps(ctx, out); err != nil {
		return deployment.Deployment{}, err
	}
	return out[0], nil
}

// List returns a page of the history of an application.
func (r *Deployments) List(ctx context.Context, f deployment.Filter) (deployment.List, error) {
	total, err := r.q.CountDeployments(ctx, sqlcgen.CountDeploymentsParams{ApplicationID: f.ApplicationID, Environment: string(f.Environment)})
	if err != nil {
		return deployment.List{}, fmt.Errorf("count deployments: %w", err)
	}
	rows, err := r.q.ListDeployments(ctx, sqlcgen.ListDeploymentsParams{
		ApplicationID: f.ApplicationID, Environment: string(f.Environment),
		PageLimit: int32(f.PerPage), PageOffset: int32((f.Page - 1) * f.PerPage),
	})
	if err != nil {
		return deployment.List{}, fmt.Errorf("list deployments: %w", err)
	}
	out := deployment.List{Items: make([]deployment.Deployment, 0, len(rows)), Total: int(total)}
	for _, row := range rows {
		out.Items = append(out.Items, toDeployment(row))
	}
	if err := r.attachSteps(ctx, out.Items); err != nil {
		return deployment.List{}, err
	}
	return out, nil
}

// ListRecent returns a page of the history of the whole instance, across
// applications, with the name of each application. f.ApplicationID is ignored.
func (r *Deployments) ListRecent(ctx context.Context, f deployment.Filter) (deployment.RecentList, error) {
	total, err := r.q.CountRecentDeployments(ctx, string(f.Environment))
	if err != nil {
		return deployment.RecentList{}, fmt.Errorf("count recent deployments: %w", err)
	}
	rows, err := r.q.ListRecentDeployments(ctx, sqlcgen.ListRecentDeploymentsParams{
		Environment: string(f.Environment), PageLimit: int32(f.PerPage), PageOffset: int32((f.Page - 1) * f.PerPage),
	})
	if err != nil {
		return deployment.RecentList{}, fmt.Errorf("list recent deployments: %w", err)
	}
	ds := make([]deployment.Deployment, 0, len(rows))
	for _, row := range rows {
		ds = append(ds, toDeployment(row.Deployment))
	}
	if err := r.attachSteps(ctx, ds); err != nil {
		return deployment.RecentList{}, err
	}
	out := deployment.RecentList{Items: make([]deployment.Recent, 0, len(rows)), Total: int(total)}
	for i, row := range rows {
		out.Items = append(out.Items, deployment.Recent{Deployment: ds[i], ApplicationName: row.ApplicationName, ApplicationSlug: row.ApplicationSlug})
	}
	return out, nil
}

// Transition moves a deployment from → to, only if it is still in from.
func (r *Deployments) Transition(ctx context.Context, id uuid.UUID, from, to deployment.Status, errorSummary string, at time.Time) error {
	if err := deployment.CheckTransition(from, to); err != nil {
		return err
	}
	n, err := r.q.TransitionDeployment(ctx, sqlcgen.TransitionDeploymentParams{
		ID: id, FromStatus: string(from), ToStatus: string(to), ErrorSummary: errorSummary, At: at,
	})
	if err != nil {
		return fmt.Errorf("transition deployment: %w", err)
	}
	if n == 0 {
		return deployment.ErrStaleStatus
	}
	return nil
}

// SetImage records the built image.
func (r *Deployments) SetImage(ctx context.Context, id uuid.UUID, ref, digest string, at time.Time) error {
	return wrap("set image", r.q.SetDeploymentImage(ctx, sqlcgen.SetDeploymentImageParams{ID: id, ImageRef: ref, ImageDigest: digest, At: at}))
}

// SetCommitMessage records the commit message.
func (r *Deployments) SetCommitMessage(ctx context.Context, id uuid.UUID, msg string, at time.Time) error {
	return wrap("set commit", r.q.SetDeploymentCommit(ctx, sqlcgen.SetDeploymentCommitParams{ID: id, CommitMessage: msg, At: at}))
}

// SetCompose records the generated Compose file.
func (r *Deployments) SetCompose(ctx context.Context, id uuid.UUID, compose string, at time.Time) error {
	return wrap("set compose", r.q.SetDeploymentCompose(ctx, sqlcgen.SetDeploymentComposeParams{ID: id, ComposeFile: compose, At: at}))
}

// Touch records progress and reports a persisted cancellation.
func (r *Deployments) Touch(ctx context.Context, id uuid.UUID, at time.Time) (bool, error) {
	requested, err := r.q.TouchDeployment(ctx, sqlcgen.TouchDeploymentParams{ID: id, At: at})
	return requested, wrap("touch deployment", err)
}

// UpdateStep changes the state of a step.
func (r *Deployments) UpdateStep(ctx context.Context, id uuid.UUID, name deployment.StepName, st deployment.StepStatus, errorSummary string, at time.Time) error {
	return wrap("update step", r.q.UpdateDeploymentStep(ctx, sqlcgen.UpdateDeploymentStepParams{
		DeploymentID: id, Name: string(name), Status: string(st), ErrorSummary: errorSummary, At: at,
	}))
}

// CloseOpenSteps gives every pending or running step the status st.
func (r *Deployments) CloseOpenSteps(ctx context.Context, id uuid.UUID, st deployment.StepStatus, at time.Time) error {
	return wrap("close steps", r.q.CancelPendingSteps(ctx, sqlcgen.CancelPendingStepsParams{DeploymentID: id, Status: string(st), At: at}))
}

// RequestCancel records a cancellation request and returns the status.
func (r *Deployments) RequestCancel(ctx context.Context, id uuid.UUID, at time.Time) (deployment.Status, error) {
	st, err := r.q.RequestDeploymentCancel(ctx, sqlcgen.RequestDeploymentCancelParams{ID: id, At: at})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", deployment.ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("request cancel: %w", err)
	}
	return deployment.Status(st), nil
}

// ListQueuedBefore returns deployments queued and untouched since before.
func (r *Deployments) ListQueuedBefore(ctx context.Context, before time.Time) ([]uuid.UUID, error) {
	ids, err := r.q.ListQueuedDeploymentsBefore(ctx, before)
	return ids, wrap("list queued deployments", err)
}

// ListStaleActive returns active deployments untouched since before.
func (r *Deployments) ListStaleActive(ctx context.Context, before time.Time) (map[uuid.UUID]deployment.Status, error) {
	rows, err := r.q.ListStaleActiveDeployments(ctx, before)
	if err != nil {
		return nil, fmt.Errorf("list stale deployments: %w", err)
	}
	out := make(map[uuid.UUID]deployment.Status, len(rows))
	for _, row := range rows {
		out[row.ID] = deployment.Status(row.Status)
	}
	return out, nil
}

// ListUnprocessedDeliveries returns accepted webhook deliveries not yet
// processed since before.
func (r *Deployments) ListUnprocessedDeliveries(ctx context.Context, before time.Time) ([]uuid.UUID, error) {
	ids, err := r.q.ListAcceptedUnprocessedDeliveries(ctx, before)
	return ids, wrap("list unprocessed deliveries", err)
}

// LastSucceeded returns the latest successful deployment of an environment.
func (r *Deployments) LastSucceeded(ctx context.Context, appID uuid.UUID, env application.Environment) (deployment.Deployment, error) {
	row, err := r.q.LastSucceededDeployment(ctx, sqlcgen.LastSucceededDeploymentParams{ApplicationID: appID, Environment: string(env)})
	if errors.Is(err, pgx.ErrNoRows) {
		return deployment.Deployment{}, deployment.ErrNotFound
	}
	if err != nil {
		return deployment.Deployment{}, fmt.Errorf("last succeeded deployment: %w", err)
	}
	return toDeployment(row), nil
}

// RetainedDigests returns the image digests of the keep latest successful
// deployments of each application environment, and of deployments in
// progress.
func (r *Deployments) RetainedDigests(ctx context.Context, keep int) (map[string]bool, error) {
	rows, err := r.q.ListRetainedImages(ctx, int32(keep))
	if err != nil {
		return nil, fmt.Errorf("list retained images: %w", err)
	}
	out := make(map[string]bool, len(rows))
	for _, digest := range rows {
		out[digest] = true
	}
	return out, nil
}

// Lock takes the exclusive lock of an application environment for the
// whole pipeline, waiting if another deployment holds it. The returned
// function releases it.
func (r *Deployments) Lock(ctx context.Context, appID uuid.UUID, env application.Environment) (func(), error) {
	conn, err := r.lockPool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("acquire connection: %w", err)
	}
	params := sqlcgen.LockDeploymentTargetParams{ApplicationID: appID.String(), Environment: string(env)}
	if err := sqlcgen.New(conn).LockDeploymentTarget(ctx, params); err != nil {
		// If cancellation raced with acquisition, the session may hold the lock.
		discardLockConnection(conn)
		return nil, fmt.Errorf("lock deployment target: %w", err)
	}
	return func() {
		// Unlock with a fresh context: the pipeline context may be done.
		uctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := sqlcgen.New(conn).UnlockDeploymentTarget(uctx, sqlcgen.UnlockDeploymentTargetParams(params)); err != nil {
			discardLockConnection(conn)
			return
		}
		conn.Release()
	}, nil
}

func discardLockConnection(conn *pgxpool.Conn) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = conn.Hijack().Close(ctx)
}

// NextLogSeq returns the last sequence number used by a deployment.
func (r *Deployments) NextLogSeq(ctx context.Context, id uuid.UUID) (int64, error) {
	n, err := r.q.NextLogSeq(ctx, id)
	return int64(n), wrap("next log seq", err)
}

// AppendLogs stores log lines (their Seq is set by the caller).
func (r *Deployments) AppendLogs(ctx context.Context, id uuid.UUID, lines []deployment.LogLine) error {
	rows := make([]sqlcgen.InsertDeploymentLogsParams, 0, len(lines))
	for _, l := range lines {
		rows = append(rows, sqlcgen.InsertDeploymentLogsParams{
			DeploymentID: id, Seq: int32(l.Seq), Step: string(l.Step), Stream: l.Stream, Line: l.Line, CreatedAt: l.CreatedAt,
		})
	}
	_, err := r.q.InsertDeploymentLogs(ctx, rows)
	return wrap("append logs", err)
}

// ListLogs returns log lines after the given sequence number.
func (r *Deployments) ListLogs(ctx context.Context, id uuid.UUID, after int64, limit int) ([]deployment.LogLine, error) {
	rows, err := r.q.ListDeploymentLogs(ctx, sqlcgen.ListDeploymentLogsParams{DeploymentID: id, After: int32(after), PageLimit: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("list logs: %w", err)
	}
	out := make([]deployment.LogLine, 0, len(rows))
	for _, row := range rows {
		out = append(out, deployment.LogLine{Seq: int64(row.Seq), Step: deployment.StepName(row.Step), Stream: row.Stream, Line: row.Line, CreatedAt: row.CreatedAt})
	}
	return out, nil
}

// DeleteLogsBefore removes log lines older than before.
func (r *Deployments) DeleteLogsBefore(ctx context.Context, before time.Time) (int64, error) {
	n, err := r.q.DeleteLogsBefore(ctx, before)
	return n, wrap("delete logs", err)
}

func (r *Deployments) attachSteps(ctx context.Context, ds []deployment.Deployment) error {
	if len(ds) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(ds))
	index := make(map[uuid.UUID]int, len(ds))
	for i, d := range ds {
		ids[i], index[d.ID] = d.ID, i
	}
	rows, err := r.q.ListDeploymentSteps(ctx, ids)
	if err != nil {
		return fmt.Errorf("list steps: %w", err)
	}
	for _, row := range rows {
		i := index[row.DeploymentID]
		ds[i].Steps = append(ds[i].Steps, deployment.Step{
			Name: deployment.StepName(row.Name), Status: deployment.StepStatus(row.Status),
			StartedAt: row.StartedAt, EndedAt: row.EndedAt, ErrorSummary: row.ErrorSummary,
		})
	}
	return nil
}

func toDeployment(row sqlcgen.Deployment) deployment.Deployment {
	var cfg deployment.Config
	_ = json.Unmarshal(row.Config, &cfg) // written by Create; an old shape leaves zero values
	return deployment.Deployment{
		ID: row.ID, ApplicationID: row.ApplicationID, Environment: application.Environment(row.Environment),
		Status: deployment.Status(row.Status), Trigger: deployment.Trigger(row.Trigger),
		TriggeredBy: row.TriggeredBy.UUID, WebhookDeliveryID: row.WebhookDeliveryID.UUID,
		SourceDeploymentID: row.SourceDeploymentID.UUID, Branch: row.Branch, CommitSHA: row.CommitSha,
		CommitMessage: row.CommitMessage, ImageRef: row.ImageRef, ImageDigest: row.ImageDigest, Config: cfg,
		ComposeFile: row.ComposeFile, ErrorSummary: row.ErrorSummary, QueuedAt: row.QueuedAt,
		GateStatus: row.GateStatus, GateSummary: row.GateSummary, HasSBOM: row.SbomPath != "",
		StartedAt: row.StartedAt, FinishedAt: row.FinishedAt, CancelRequestedAt: row.CancelRequestedAt,
		UpdatedAt: row.UpdatedAt, Steps: []deployment.Step{},
	}
}

func wrap(op string, err error) error {
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	return nil
}
