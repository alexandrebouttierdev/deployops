package webhooks

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/application"
	"deployops/internal/domain/authz"
	"deployops/internal/domain/git"
	"deployops/internal/domain/user"
	"deployops/internal/domain/webhook"
	"deployops/internal/infrastructure/encryption"
)

var (
	appID = uuid.New()
	dev   = authz.Principal{UserID: uuid.New(), Role: user.RoleDeveloper}
	view  = authz.Principal{UserID: uuid.New(), Role: user.RoleViewer}
)

type memStore struct {
	target     Target
	deliveries map[string]webhook.Delivery // by provider delivery ID
	failInsert error
}

func (m *memStore) GetTarget(_ context.Context, id uuid.UUID) (Target, error) {
	if id != m.target.ApplicationID {
		return Target{}, application.ErrNotFound
	}
	return m.target, nil
}
func (m *memStore) SetSecret(_ context.Context, _ uuid.UUID, enc []byte, at time.Time) error {
	m.target.EncryptedSecret, m.target.SecretUpdatedAt = enc, &at
	return nil
}
func (m *memStore) RecordDelivery(_ context.Context, d webhook.Delivery) (webhook.Delivery, bool, error) {
	if m.failInsert != nil {
		return webhook.Delivery{}, false, m.failInsert
	}
	if existing, ok := m.deliveries[d.DeliveryID]; ok {
		return existing, false, nil
	}
	d.ID = uuid.New()
	m.deliveries[d.DeliveryID] = d
	return d, true, nil
}
func (m *memStore) GetDelivery(_ context.Context, id uuid.UUID) (webhook.Delivery, error) {
	for _, d := range m.deliveries {
		if d.ID == id {
			return d, nil
		}
	}
	return webhook.Delivery{}, webhook.ErrNotFound
}
func (m *memStore) MarkProcessed(_ context.Context, id uuid.UUID, at time.Time) (bool, error) {
	for k, d := range m.deliveries {
		if d.ID == id && d.ProcessedAt == nil {
			d.ProcessedAt = &at
			m.deliveries[k] = d
			return true, nil
		}
	}
	return false, nil
}
func (m *memStore) ListDeliveries(context.Context, uuid.UUID, int) ([]webhook.Delivery, error) {
	var out []webhook.Delivery
	for _, d := range m.deliveries {
		out = append(out, d)
	}
	return out, nil
}

type fakeQueue struct {
	queued []uuid.UUID
	err    error
}

func (q *fakeQueue) EnqueueDelivery(_ context.Context, id uuid.UUID) error {
	if q.err != nil {
		return q.err
	}
	q.queued = append(q.queued, id)
	return nil
}

type fixture struct {
	svc    *Service
	store  *memStore
	queue  *fakeQueue
	secret string
}

func newFixture(t *testing.T, provider git.ProviderKind) *fixture {
	t.Helper()
	k, _ := encryption.GenerateKey(nil)
	raw, _ := encryption.ParseKey(k)
	keys, _ := encryption.NewKeyring(raw)
	f := &fixture{
		store: &memStore{
			target: Target{ApplicationID: appID, Provider: provider, RepositoryExternalID: "1296269", Environments: []application.EnvironmentConfig{
				{Environment: application.Staging, Branch: "develop", AutoDeploy: true},
				{Environment: application.Production, Branch: "main", AutoDeploy: true},
				{Environment: application.Development, Branch: "main", AutoDeploy: false},
			}},
			deliveries: map[string]webhook.Delivery{},
		},
		queue: &fakeQueue{},
	}
	f.svc = NewService(f.store, f.queue, keys, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	s, err := f.svc.RotateSecret(context.Background(), dev, appID)
	if err != nil {
		t.Fatal(err)
	}
	f.secret = s.Value
	return f
}

func (f *fixture) githubPush(delivery, ref string) ReceiveInput {
	body := []byte(`{"ref":"` + ref + `","after":"6dcb09b5","repository":{"id":1296269}}`)
	mac := hmac.New(sha256.New, []byte(f.secret))
	mac.Write(body)
	h := http.Header{}
	h.Set("X-GitHub-Event", "push")
	h.Set("X-GitHub-Delivery", delivery)
	h.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	return ReceiveInput{Provider: "github", ApplicationID: appID, Headers: h, Body: body}
}

func kind(err error) apperror.Kind {
	if e, ok := apperror.As(err); ok {
		return e.Kind
	}
	return ""
}

func TestAcceptedPushIsRecordedThenQueued(t *testing.T) {
	f := newFixture(t, git.GitHub)
	res, err := f.svc.Receive(context.Background(), f.githubPush("d-1", "refs/heads/main"))
	if err != nil || res.Outcome != OutcomeAccepted {
		t.Fatalf("Receive = %+v, %v", res, err)
	}
	d := f.store.deliveries["d-1"]
	if d.Status != webhook.StatusAccepted || len(d.Environments) != 1 || d.Environments[0] != "production" || d.CommitSHA != "6dcb09b5" {
		t.Fatalf("delivery = %+v (only auto-deploy environments on main)", d)
	}
	if len(f.queue.queued) != 1 || f.queue.queued[0] != d.ID {
		t.Fatalf("queued = %v", f.queue.queued)
	}

	// Processing is idempotent.
	for range 2 {
		if err := f.svc.Process(context.Background(), d.ID); err != nil {
			t.Fatal(err)
		}
	}
	if f.store.deliveries["d-1"].ProcessedAt == nil {
		t.Fatal("delivery must be marked processed")
	}
}

func TestDuplicateDelivery(t *testing.T) {
	f := newFixture(t, git.GitHub)
	in := f.githubPush("d-1", "refs/heads/main")
	_, _ = f.svc.Receive(context.Background(), in)
	res, err := f.svc.Receive(context.Background(), in)
	if err != nil || res.Outcome != OutcomeDuplicate {
		t.Fatalf("replay = %+v, %v", res, err)
	}
	// Not processed yet: the replay re-queues it (recovery after a failed enqueue).
	if len(f.queue.queued) != 2 {
		t.Fatalf("queued = %d", len(f.queue.queued))
	}
	_ = f.svc.Process(context.Background(), res.DeliveryID)
	_, _ = f.svc.Receive(context.Background(), in)
	if len(f.queue.queued) != 2 {
		t.Fatal("a processed delivery must not be queued again")
	}
}

func TestEnqueueFailureAsksProviderToRetry(t *testing.T) {
	f := newFixture(t, git.GitHub)
	f.queue.err = errors.New("redis down")
	_, err := f.svc.Receive(context.Background(), f.githubPush("d-1", "refs/heads/main"))
	if kind(err) != apperror.KindUnavailable {
		t.Fatalf("error = %v, want unavailable (503 → provider retries)", err)
	}
	if _, ok := f.store.deliveries["d-1"]; !ok {
		t.Fatal("the delivery must be persisted before queuing")
	}
	f.queue.err = nil
	res, err := f.svc.Receive(context.Background(), f.githubPush("d-1", "refs/heads/main"))
	if err != nil || res.Outcome != OutcomeDuplicate || len(f.queue.queued) != 1 {
		t.Fatalf("retry = %+v, %v, queued %d", res, err, len(f.queue.queued))
	}
}

func TestIgnoredDeliveries(t *testing.T) {
	f := newFixture(t, git.GitHub)
	cases := map[string]func() ReceiveInput{
		"branch without auto deploy": func() ReceiveInput { return f.githubPush("i-1", "refs/heads/feature") },
		"tag":                        func() ReceiveInput { return f.githubPush("i-2", "refs/tags/v1") },
		"ping": func() ReceiveInput {
			in := f.githubPush("i-3", "refs/heads/main")
			in.Headers.(http.Header).Set("X-GitHub-Event", "ping")
			return in
		},
	}
	for name, build := range cases {
		res, err := f.svc.Receive(context.Background(), build())
		if err != nil || res.Outcome != OutcomeIgnored || res.Reason == "" {
			t.Errorf("%s = %+v, %v", name, res, err)
		}
	}
	other := f.githubPush("i-4", "refs/heads/main")
	f.store.target.RepositoryExternalID = "999"
	if res, _ := f.svc.Receive(context.Background(), other); res.Outcome != OutcomeIgnored {
		t.Errorf("other repository = %+v", res)
	}
	if len(f.queue.queued) != 0 {
		t.Fatal("ignored deliveries must not be queued")
	}
}

func TestRejectedDeliveries(t *testing.T) {
	f := newFixture(t, git.GitHub)
	ctx := context.Background()

	bad := f.githubPush("r-1", "refs/heads/main")
	bad.Body = append(bad.Body, ' ')
	if _, err := f.svc.Receive(ctx, bad); kind(err) != apperror.KindUnauthorized {
		t.Fatalf("altered body = %v", err)
	}
	wrongProvider := f.githubPush("r-2", "refs/heads/main")
	wrongProvider.Provider = "gitlab"
	if _, err := f.svc.Receive(ctx, wrongProvider); kind(err) != apperror.KindNotFound {
		t.Fatalf("wrong provider = %v", err)
	}
	unknown := f.githubPush("r-3", "refs/heads/main")
	unknown.ApplicationID = uuid.New()
	if _, err := f.svc.Receive(ctx, unknown); kind(err) != apperror.KindNotFound {
		t.Fatalf("unknown application = %v", err)
	}
	noDelivery := f.githubPush("", "refs/heads/main")
	if _, err := f.svc.Receive(ctx, noDelivery); kind(err) != apperror.KindValidation {
		t.Fatalf("missing delivery id = %v", err)
	}
	if len(f.store.deliveries) != 0 {
		t.Fatal("rejected deliveries must not be recorded")
	}

	f.store.target.EncryptedSecret = nil
	if _, err := f.svc.Receive(ctx, f.githubPush("r-4", "refs/heads/main")); kind(err) != apperror.KindNotFound {
		t.Fatalf("no secret configured = %v", err)
	}
}

func TestGitLabDelivery(t *testing.T) {
	f := newFixture(t, git.GitLab)
	h := http.Header{}
	h.Set("X-Gitlab-Event", "Push Hook")
	h.Set("X-Gitlab-Event-UUID", "g-1")
	h.Set("X-Gitlab-Token", f.secret)
	res, err := f.svc.Receive(context.Background(), ReceiveInput{
		Provider: "gitlab", ApplicationID: appID, Headers: h,
		Body: []byte(`{"ref":"refs/heads/develop","after":"abc","project_id":1296269}`),
	})
	if err != nil || res.Outcome != OutcomeAccepted || f.store.deliveries["g-1"].Environments[0] != "staging" {
		t.Fatalf("gitlab = %+v, %v", res, err)
	}
}

func TestSecretRotationInvalidatesOldSecret(t *testing.T) {
	f := newFixture(t, git.GitHub)
	old := f.githubPush("s-1", "refs/heads/main")
	if _, err := f.svc.RotateSecret(context.Background(), dev, appID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Receive(context.Background(), old); kind(err) != apperror.KindUnauthorized {
		t.Fatalf("old secret = %v", err)
	}
	if _, err := f.svc.RotateSecret(context.Background(), view, appID); kind(err) != apperror.KindForbidden {
		t.Fatalf("viewer rotation = %v", err)
	}
	info, err := f.svc.GetInfo(context.Background(), view, appID)
	if err != nil || !info.Configured || info.Provider != git.GitHub {
		t.Fatalf("info = %+v, %v", info, err)
	}
}

type recordingDeployer struct{ got []webhook.Delivery }

func (r *recordingDeployer) FromDelivery(_ context.Context, d webhook.Delivery) error {
	r.got = append(r.got, d)
	return nil
}

func TestProcessCreatesDeployments(t *testing.T) {
	f := newFixture(t, git.GitHub)
	dep := &recordingDeployer{}
	f.svc.WithDeployer(dep)
	res, err := f.svc.Receive(context.Background(), f.githubPush("p-1", "refs/heads/main"))
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := f.svc.Process(context.Background(), res.DeliveryID); err != nil {
			t.Fatal(err)
		}
	}
	if len(dep.got) != 1 || dep.got[0].Environments[0] != "production" || dep.got[0].CommitSHA != "6dcb09b5" {
		t.Fatalf("deployer calls = %+v (a processed delivery is not processed again)", dep.got)
	}
}
