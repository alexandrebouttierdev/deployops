package certificates

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/application"
	"deployops/internal/domain/notification"
	"deployops/internal/domain/route"
	"deployops/internal/usecase/dnsproviders"
)

var now = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

type fakeStore struct {
	mu         sync.Mutex
	domains    map[uuid.UUID]route.Domain
	issued     map[uuid.UUID]route.IssuedCertificate
	keys       map[uuid.UUID][]byte
	failures   map[uuid.UUID]int
	next       map[uuid.UUID]time.Time
	account    *route.ACMEAccount
	accounts   int
	challenges map[string]string
	purged     int
	due        []uuid.UUID
	expiring   []route.ExpiringCertificate
}

func newStore() *fakeStore {
	return &fakeStore{
		domains: map[uuid.UUID]route.Domain{}, issued: map[uuid.UUID]route.IssuedCertificate{}, keys: map[uuid.UUID][]byte{},
		failures: map[uuid.UUID]int{}, next: map[uuid.UUID]time.Time{}, challenges: map[string]string{},
	}
}

func (f *fakeStore) GetDomain(_ context.Context, id uuid.UUID) (route.Domain, error) {
	d, ok := f.domains[id]
	if !ok {
		return d, route.ErrNotFound
	}
	return d, nil
}
func (f *fakeStore) ListCertificatesToIssue(context.Context, time.Time, time.Duration, int) ([]uuid.UUID, error) {
	return f.due, nil
}
func (f *fakeStore) ListExpiringCertificates(context.Context, time.Time, int) ([]route.ExpiringCertificate, error) {
	return f.expiring, nil
}
func (f *fakeStore) StoreIssuedCertificate(_ context.Context, id uuid.UUID, c route.IssuedCertificate, key []byte, _ time.Time) error {
	f.issued[id], f.keys[id], f.failures[id] = c, key, 0
	return nil
}
func (f *fakeStore) RecordCertificateFailure(_ context.Context, id uuid.UUID, _ string, _ time.Time, next func(int) time.Time) (int, error) {
	f.failures[id]++
	f.next[id] = next(f.failures[id])
	return f.failures[id], nil
}
func (f *fakeStore) GetACMEAccount(context.Context, string) (route.ACMEAccount, error) {
	if f.account == nil {
		return route.ACMEAccount{}, route.ErrNotFound
	}
	return *f.account, nil
}
func (f *fakeStore) CreateACMEAccount(_ context.Context, a route.ACMEAccount, _ time.Time) (route.ACMEAccount, error) {
	f.accounts++
	f.account = &a
	return a, nil
}
func (f *fakeStore) UpdateACMEAccount(_ context.Context, _ uuid.UUID, uri, email string) error {
	f.account.URI, f.account.Email = uri, email
	return nil
}
func (f *fakeStore) PutHTTPChallenge(_ context.Context, token, ka string, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.challenges[token] = ka
	return nil
}
func (f *fakeStore) GetHTTPChallenge(_ context.Context, token string, _ time.Time) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ka, ok := f.challenges[token]
	if !ok {
		return "", route.ErrNotFound
	}
	return ka, nil
}
func (f *fakeStore) DeleteHTTPChallenge(_ context.Context, token string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.challenges, token)
	return nil
}
func (f *fakeStore) PurgeHTTPChallenges(context.Context, time.Time) (int64, error) {
	f.purged++
	return 0, nil
}

// fakeIssuer answers the challenge through the given solver, checking
// what a CA would see, then returns a certificate.
type fakeIssuer struct {
	store   *fakeStore
	err     error
	keys    [][]byte
	sawHTTP string
	sawTXT  string
}

func (i *fakeIssuer) Obtain(ctx context.Context, req ObtainRequest) (route.IssuedCertificate, string, error) {
	i.keys = append(i.keys, req.AccountKeyPEM)
	switch {
	case req.HTTP != nil:
		token := "tok_abcdefghijklmnop"
		if err := req.HTTP.Present(ctx, token, token+".thumbprint"); err != nil {
			return route.IssuedCertificate{}, "", err
		}
		i.sawHTTP, _ = i.store.GetHTTPChallenge(ctx, token, now)
		defer func() { _ = req.HTTP.CleanUp(ctx, token) }()
	case req.DNS != nil:
		if err := req.DNS.Present(ctx, "_acme-challenge."+strings.TrimPrefix(req.Hostname, "*.")+".", "digest"); err != nil {
			return route.IssuedCertificate{}, "", err
		}
		i.sawTXT = "digest"
		defer func() {
			_ = req.DNS.CleanUp(ctx, "_acme-challenge."+strings.TrimPrefix(req.Hostname, "*.")+".", "digest")
		}()
	}
	if i.err != nil {
		return route.IssuedCertificate{}, "https://ca.test/acct/1", i.err
	}
	return route.IssuedCertificate{
		ChainPEM: []byte("CHAIN"), KeyPEM: []byte("CERT-KEY"), NotBefore: now, NotAfter: now.Add(90 * 24 * time.Hour), Issuer: "Test CA",
	}, "https://ca.test/acct/1", nil
}

type fakeDNS struct {
	present, cleaned []string
}

func (f *fakeDNS) PresentChallenge(_ context.Context, d route.Domain, name, value string) (dnsproviders.ChallengeRecord, error) {
	if d.DNSProviderID == uuid.Nil {
		return dnsproviders.ChallengeRecord{}, errors.New("no provider")
	}
	f.present = append(f.present, name+"="+value)
	return dnsproviders.ChallengeRecord{}, nil
}
func (f *fakeDNS) CleanUpChallenge(context.Context, dnsproviders.ChallengeRecord) error {
	f.cleaned = append(f.cleaned, "x")
	return nil
}

type fakeRouting struct{ synced []route.Target }

func (r *fakeRouting) SyncEnvironment(_ context.Context, t route.Target) error {
	r.synced = append(r.synced, t)
	return nil
}

type fakeQueue struct{ ids []uuid.UUID }

func (q *fakeQueue) EnqueueCertificate(_ context.Context, id uuid.UUID) error {
	q.ids = append(q.ids, id)
	return nil
}

type cipher struct{}

func (cipher) Encrypt(p []byte, ctx string) ([]byte, error) {
	return append([]byte("enc|"+ctx+"|"), bytes.ToUpper(p)...), nil
}
func (cipher) Decrypt(c []byte, ctx string) ([]byte, error) {
	prefix := []byte("enc|" + ctx + "|")
	if !bytes.HasPrefix(c, prefix) {
		return nil, errors.New("authentication failed")
	}
	return c[len(prefix):], nil
}

type fixture struct {
	svc     *Service
	store   *fakeStore
	issuer  *fakeIssuer
	dns     *fakeDNS
	routing *fakeRouting
	queue   *fakeQueue
}

func setup(http01 bool) fixture {
	f := fixture{store: newStore(), dns: &fakeDNS{}, routing: &fakeRouting{}, queue: &fakeQueue{}}
	f.issuer = &fakeIssuer{store: f.store}
	f.svc = NewService(Deps{
		Store: f.store, Issuer: f.issuer, DNS: f.dns, Routing: f.routing, Queue: f.queue, Cipher: cipher{},
		Now: func() time.Time { return now },
	}, Options{DirectoryURL: "https://ca.test/dir", Email: "ops@example.com", HTTP01Enabled: http01})
	return f
}

func (f fixture) domain(host string, tls route.TLSMode) route.Domain {
	d := route.Domain{ID: uuid.New(), ApplicationID: uuid.New(), Environment: application.Production, Hostname: host, TLS: tls}
	if tls == route.TLSDNS01 {
		d.DNSProviderID = uuid.New()
	}
	f.store.domains[d.ID] = d
	return d
}

func TestIssueHTTP01(t *testing.T) {
	f := setup(true)
	ctx := context.Background()
	d := f.domain("shop.example.com", route.TLSHTTP01)
	if err := f.svc.Issue(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if f.issuer.sawHTTP != "tok_abcdefghijklmnop.thumbprint" || len(f.store.challenges) != 0 {
		t.Fatalf("challenge served %q, left %v", f.issuer.sawHTTP, f.store.challenges)
	}
	if c := f.store.issued[d.ID]; c.Issuer != "Test CA" || string(c.ChainPEM) != "CHAIN" {
		t.Fatalf("issued %+v", c)
	}
	if key := f.store.keys[d.ID]; !bytes.HasPrefix(key, []byte("enc|"+route.CertificateKeyContext(d.ID)+"|")) {
		t.Fatalf("key not encrypted with its context: %q", key)
	}
	if len(f.routing.synced) != 1 || f.routing.synced[0].ApplicationID != d.ApplicationID {
		t.Fatalf("routing %v", f.routing.synced)
	}
	if f.store.account == nil || f.store.account.URI != "https://ca.test/acct/1" || f.store.account.Email != "ops@example.com" {
		t.Fatalf("account %+v", f.store.account)
	}
	if !bytes.HasPrefix(f.store.account.EncryptedKey, []byte("enc|"+route.ACMEAccountKeyContext(f.store.account.ID)+"|")) {
		t.Fatal("account key not encrypted with its context")
	}
	// The account key is reused.
	if err := f.svc.Issue(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if f.store.accounts != 1 || !bytes.Equal(f.issuer.keys[0], f.issuer.keys[1]) || !bytes.HasPrefix(f.issuer.keys[0], []byte("-----BEGIN PRIVATE KEY-----")) {
		t.Fatalf("account reuse: %d accounts", f.store.accounts)
	}
}

func TestIssueDNS01AndWildcard(t *testing.T) {
	f := setup(false)
	d := f.domain("*.preview.example.com", route.TLSDNS01)
	if err := f.svc.Issue(context.Background(), d.ID); err != nil {
		t.Fatal(err)
	}
	if len(f.dns.present) != 1 || f.dns.present[0] != "_acme-challenge.preview.example.com=digest" || len(f.dns.cleaned) != 1 {
		t.Fatalf("dns challenge %v %v", f.dns.present, f.dns.cleaned)
	}
}

func TestIssueFailures(t *testing.T) {
	f := setup(false)
	ctx := context.Background()
	d := f.domain("shop.example.com", route.TLSHTTP01)
	err := f.svc.Issue(ctx, d.ID)
	if err == nil || f.store.failures[d.ID] != 1 || !f.store.next[d.ID].Equal(now.Add(time.Hour)) {
		t.Fatalf("http01 disabled: %v, failures %d", err, f.store.failures[d.ID])
	}

	f = setup(true)
	d = f.domain("shop.example.com", route.TLSHTTP01)
	f.issuer.err = errors.New("acme: error: 403 :: urn:ietf:params:acme:error:unauthorized :: Invalid response from http://shop.example.com/.well-known/acme-challenge/x:\n 404")
	for range 3 {
		_ = f.svc.Issue(ctx, d.ID)
	}
	if f.store.failures[d.ID] != 3 || !f.store.next[d.ID].Equal(now.Add(24*time.Hour)) || len(f.routing.synced) != 0 {
		t.Fatalf("back-off: %d %v", f.store.failures[d.ID], f.store.next[d.ID])
	}
	// Domains gone or without TLS: nothing to do.
	if err := f.svc.Issue(ctx, uuid.New()); err != nil {
		t.Fatal(err)
	}
	plain := f.domain("plain.example.com", route.TLSNone)
	if err := f.svc.Issue(ctx, plain.ID); err != nil || len(f.issuer.keys) != 3 {
		t.Fatalf("plain: %v", err)
	}
}

func TestRenewDueAndChallengeAnswers(t *testing.T) {
	f := setup(true)
	ctx := context.Background()
	f.store.due = []uuid.UUID{uuid.New(), uuid.New()}
	if n, err := f.svc.RenewDue(ctx); err != nil || n != 2 || len(f.queue.ids) != 2 || f.store.purged != 1 {
		t.Fatalf("renew %d %v", n, err)
	}
	f.store.challenges["tok_abcdefghijklmnop"] = "tok_abcdefghijklmnop.x"
	if ka, err := f.svc.HTTPChallengeAnswer(ctx, "tok_abcdefghijklmnop"); err != nil || ka != "tok_abcdefghijklmnop.x" {
		t.Fatalf("answer %q %v", ka, err)
	}
	for _, bad := range []string{"short", "../../etc/passwd/xxxxxxxxx", "tok_unknown_zzzzzzzzzz"} {
		if _, err := f.svc.HTTPChallengeAnswer(ctx, bad); !errors.Is(err, ErrUnknownChallenge) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

// On the local network (ADR-017), no public CA can reach the server: no
// issuance, no renewal, no failure recorded nor notified.
func TestDisabled(t *testing.T) {
	f := setup(true)
	f.svc.opts.Disabled = true
	ctx := context.Background()
	d := f.domain("old.example.com", route.TLSHTTP01)
	if err := f.svc.Issue(ctx, d.ID); err != nil || len(f.issuer.keys) != 0 || f.store.failures[d.ID] != 0 || len(f.routing.synced) != 0 {
		t.Fatalf("issue: %v, %d attempts", err, len(f.issuer.keys))
	}
	f.store.due = []uuid.UUID{d.ID}
	if n, err := f.svc.RenewDue(ctx); err != nil || n != 0 || len(f.queue.ids) != 0 {
		t.Fatalf("renew %d %v", n, err)
	}
}

func TestSummarize(t *testing.T) {
	s := Summarize(errors.New("a\n  b\tc " + strings.Repeat("é", 400)))
	if strings.ContainsAny(s, "\n\t") || len(s) > maxErrorLength+len("…") || !strings.HasPrefix(s, "a b c ") {
		t.Fatalf("%q", s)
	}
}

type fakeNotifier struct{ events []notification.Event }

func (n *fakeNotifier) Publish(_ context.Context, e notification.Event) {
	n.events = append(n.events, e)
}

func TestNotifications(t *testing.T) {
	f := setup(true)
	n := &fakeNotifier{}
	f.svc.Notifier = n
	ctx := context.Background()
	d := f.domain("shop.example.com", route.TLSHTTP01)
	f.issuer.err = errors.New("acme: error: 429 :: rate limited")
	_ = f.svc.Issue(ctx, d.ID)
	_ = f.svc.Issue(ctx, d.ID)
	if len(n.events) != 2 || n.events[0].Type != notification.CertificateFailed ||
		n.events[0].DedupKey != n.events[1].DedupKey || !strings.Contains(n.events[0].Text, "shop.example.com") {
		t.Fatalf("failure events %+v", n.events)
	}

	n.events = nil
	f.store.expiring = []route.ExpiringCertificate{
		{DomainID: uuid.New(), Hostname: "soon.example.com", NotAfter: now.Add(5 * 24 * time.Hour)},
		{DomainID: uuid.New(), Hostname: "gone.example.com", NotAfter: now.Add(-time.Hour)},
	}
	if _, err := f.svc.RenewDue(ctx); err != nil {
		t.Fatal(err)
	}
	if len(n.events) != 2 || n.events[0].Type != notification.CertificateExpiring || !strings.Contains(n.events[0].Text, "expire le") ||
		!strings.Contains(n.events[1].Text, "a expiré") || !strings.HasSuffix(n.events[0].DedupKey, now.UTC().Format(time.DateOnly)) {
		t.Fatalf("expiry events %+v", n.events)
	}
}
