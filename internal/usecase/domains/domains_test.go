package domains

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/application"
	"deployops/internal/domain/authz"
	"deployops/internal/domain/dnsprovider"
	"deployops/internal/domain/route"
	"deployops/internal/domain/user"
)

type fakeStore struct {
	mu      sync.Mutex
	domains map[uuid.UUID]route.Domain
	certs   map[uuid.UUID]route.Certificate
	resets  []uuid.UUID
}

func newFakeStore() *fakeStore {
	return &fakeStore{domains: map[uuid.UUID]route.Domain{}, certs: map[uuid.UUID]route.Certificate{}}
}

func (f *fakeStore) CreateDomain(_ context.Context, d route.Domain) (route.Domain, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, e := range f.domains {
		if e.Hostname == d.Hostname {
			return route.Domain{}, route.ErrHostnameTaken
		}
		if d.IsPrimary && e.IsPrimary && e.ApplicationID == d.ApplicationID && e.Environment == d.Environment {
			return route.Domain{}, route.ErrPrimaryTaken
		}
	}
	d.DNSStatus = route.DNSUnknown
	f.domains[d.ID] = d
	return d, nil
}

func (f *fakeStore) GetDomain(_ context.Context, id uuid.UUID) (route.Domain, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d, ok := f.domains[id]
	if !ok {
		return d, route.ErrNotFound
	}
	return d, nil
}

func (f *fakeStore) list(match func(route.Domain) bool) []route.Domain {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []route.Domain
	for _, d := range f.domains {
		if match(d) {
			out = append(out, d)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Hostname < out[j].Hostname })
	return out
}

func (f *fakeStore) ListEnvironmentDomains(_ context.Context, appID uuid.UUID, env application.Environment) ([]route.Domain, error) {
	return f.list(func(d route.Domain) bool { return d.ApplicationID == appID && d.Environment == env }), nil
}

func (f *fakeStore) ListApplicationDomains(_ context.Context, appID uuid.UUID) ([]route.Domain, error) {
	return f.list(func(d route.Domain) bool { return d.ApplicationID == appID }), nil
}

func (f *fakeStore) UpdateDomain(_ context.Context, d route.Domain) (route.Domain, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.domains[d.ID]; !ok {
		return d, route.ErrNotFound
	}
	f.domains[d.ID] = d
	return d, nil
}

func (f *fakeStore) SetPrimary(_ context.Context, id uuid.UUID, _ time.Time) (route.Domain, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d := f.domains[id]
	for k, e := range f.domains {
		if e.ApplicationID == d.ApplicationID && e.Environment == d.Environment {
			e.IsPrimary = false
			f.domains[k] = e
		}
	}
	d.IsPrimary, d.RedirectToPrimary = true, false
	f.domains[id] = d
	return d, nil
}

func (f *fakeStore) DeleteDomain(_ context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.domains[id]; !ok {
		return route.ErrNotFound
	}
	delete(f.domains, id)
	delete(f.certs, id)
	return nil
}

func (f *fakeStore) RecordDNSCheck(_ context.Context, id uuid.UUID, st route.DNSStatus, detail string, at time.Time) (route.Domain, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d := f.domains[id]
	d.DNSStatus, d.DNSDetail, d.DNSCheckedAt = st, detail, &at
	f.domains[id] = d
	return d, nil
}

func (f *fakeStore) EnsureCertificate(_ context.Context, id uuid.UUID, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.certs[id]; !ok {
		f.certs[id] = route.Certificate{DomainID: id, Status: route.CertPending}
	}
	return nil
}

func (f *fakeStore) DeleteCertificate(_ context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.certs, id)
	return nil
}

func (f *fakeStore) ResetCertificateSchedule(_ context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resets = append(f.resets, id)
	return nil
}

func (f *fakeStore) ListCertificates(_ context.Context, ids []uuid.UUID) (map[uuid.UUID]route.Certificate, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[uuid.UUID]route.Certificate{}
	for _, id := range ids {
		if c, ok := f.certs[id]; ok {
			out[id] = c
		}
	}
	return out, nil
}

type fakeApps map[uuid.UUID]application.Application

func (f fakeApps) GetApplication(_ context.Context, id uuid.UUID) (application.Application, error) {
	a, ok := f[id]
	if !ok {
		return a, application.ErrNotFound
	}
	return a, nil
}

type fakeProviders map[uuid.UUID]bool

func (f fakeProviders) GetProvider(_ context.Context, id uuid.UUID) (dnsprovider.Provider, []byte, error) {
	if !f[id] {
		return dnsprovider.Provider{}, nil, dnsprovider.ErrNotFound
	}
	return dnsprovider.Provider{ID: id}, []byte{1}, nil
}

// fakeResolver is the simulated DNS.
type fakeResolver struct {
	answers map[string][]netip.Addr
	err     error
	asked   []string
}

func (r *fakeResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	r.asked = append(r.asked, host)
	if r.err != nil {
		return nil, r.err
	}
	a, ok := r.answers[host]
	if !ok {
		return nil, ErrNoSuchHost
	}
	return a, nil
}

type fakeQueue struct {
	mu      sync.Mutex
	syncs   []route.Target
	certs   []uuid.UUID
	records []uuid.UUID
	cleanup int
	err     error
}

func (q *fakeQueue) EnqueueRoutingSync(_ context.Context, t route.Target) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.syncs = append(q.syncs, t)
	return q.err
}

func (q *fakeQueue) EnqueueCertificate(_ context.Context, id uuid.UUID) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.certs = append(q.certs, id)
	return q.err
}

func (q *fakeQueue) EnqueueDNSRecords(_ context.Context, id uuid.UUID) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.records = append(q.records, id)
	return q.err
}

func (q *fakeQueue) EnqueueDNSCleanup(context.Context) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.cleanup++
	return q.err
}

type fixture struct {
	svc      *Service
	store    *fakeStore
	queue    *fakeQueue
	resolver *fakeResolver
	app      application.Application
	provider uuid.UUID
	dev      authz.Principal
	viewer   authz.Principal
}

var public = netip.MustParseAddr("203.0.113.10")

func setup(t *testing.T) fixture {
	t.Helper()
	app := application.Application{
		ID: uuid.New(), Slug: "shop", ContainerPort: 8080,
		Environments: []application.EnvironmentConfig{{Environment: application.Production}, {Environment: application.Staging}},
	}
	provider := uuid.New()
	f := fixture{
		store: newFakeStore(), queue: &fakeQueue{}, app: app, provider: provider,
		resolver: &fakeResolver{answers: map[string][]netip.Addr{
			"shop.example.com": {public},
			"www.example.com":  {netip.MustParseAddr("198.51.100.7")},
		}},
		dev:    authz.Principal{UserID: uuid.New(), Role: user.RoleDeveloper},
		viewer: authz.Principal{UserID: uuid.New(), Role: user.RoleViewer},
	}
	f.svc = NewService(Deps{
		Store: f.store, Applications: fakeApps{app.ID: app}, Providers: fakeProviders{provider: true},
		Resolver: f.resolver, Queue: f.queue,
	}, Options{ExpectedAddrs: []netip.Addr{public}, ReservedHosts: []string{"deploy.example.com"}})
	return f
}

func kind(err error) apperror.Kind {
	var e *apperror.Error
	if errors.As(err, &e) {
		return e.Kind
	}
	return ""
}

func (f fixture) create(t *testing.T, env application.Environment, in Input) View {
	t.Helper()
	v, err := f.svc.Create(context.Background(), f.dev, f.app.ID, string(env), in)
	if err != nil {
		t.Fatalf("create %s: %v", in.Hostname, err)
	}
	return v
}

func TestCreateDefaultsPrimaryAndTasks(t *testing.T) {
	f := setup(t)
	v := f.create(t, application.Production, Input{Hostname: "Shop.Example.com."})
	d := v.Domain
	if d.Hostname != "shop.example.com" || !d.IsPrimary || d.TLS != route.TLSHTTP01 || !d.RedirectHTTPS || d.TargetPort != 8080 {
		t.Fatalf("defaults %+v", d)
	}
	if d.DNSStatus != route.DNSOK || v.Certificate == nil || v.Certificate.Status != route.CertPending {
		t.Fatalf("dns/cert %+v %+v", d, v.Certificate)
	}
	if len(f.queue.syncs) != 1 || f.queue.syncs[0] != (route.Target{ApplicationID: f.app.ID, Environment: application.Production}) ||
		!slices.Equal(f.queue.certs, []uuid.UUID{d.ID}) || len(f.queue.records) != 0 {
		t.Fatalf("queue %+v", f.queue)
	}

	port := 9000
	w := f.create(t, application.Production, Input{Hostname: "www.example.com", TargetPort: &port, RedirectToPrimary: true})
	if w.IsPrimary || !w.RedirectToPrimary || w.TargetPort != 9000 || w.DNSStatus != route.DNSMismatch {
		t.Fatalf("second %+v", w.Domain)
	}
	// Another environment gets its own primary.
	if s := f.create(t, application.Staging, Input{Hostname: "staging.example.com", TLS: route.TLSNone}); !s.IsPrimary || s.RedirectHTTPS || s.Certificate != nil || s.DNSStatus != route.DNSUnresolved {
		t.Fatalf("staging %+v", s.Domain)
	}
}

func TestCreateWildcard(t *testing.T) {
	f := setup(t)
	if _, err := f.svc.Create(context.Background(), f.dev, f.app.ID, "production", Input{Hostname: "*.preview.example.com"}); kind(err) != apperror.KindValidation {
		t.Fatalf("wildcard without provider: %v", err)
	}
	f.resolver.answers["deployops-dns-check.preview.example.com"] = []netip.Addr{public}
	w := f.create(t, application.Production, Input{Hostname: "*.preview.example.com", DNSProviderID: f.provider, ManageDNS: true})
	if w.IsPrimary || w.TLS != route.TLSDNS01 || w.DNSStatus != route.DNSOK {
		t.Fatalf("wildcard %+v", w.Domain)
	}
	if !slices.Contains(f.resolver.asked, "deployops-dns-check.preview.example.com") || !slices.Equal(f.queue.records, []uuid.UUID{w.ID}) {
		t.Fatalf("asked %v records %v", f.resolver.asked, f.queue.records)
	}
	// The wildcard did not take the primary slot.
	if d := f.create(t, application.Production, Input{Hostname: "shop.example.com"}); !d.IsPrimary {
		t.Fatal("exact name not primary")
	}
	if _, err := f.svc.SetPrimary(context.Background(), f.dev, w.ID); kind(err) != apperror.KindValidation {
		t.Fatalf("wildcard primary: %v", err)
	}
}

func TestCreateRejections(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.create(t, application.Production, Input{Hostname: "shop.example.com"})
	cases := []struct {
		name string
		env  string
		in   Input
		want apperror.Kind
	}{
		{"duplicate", "staging", Input{Hostname: "shop.example.com"}, apperror.KindConflict},
		{"reserved", "production", Input{Hostname: "deploy.example.com"}, apperror.KindConflict},
		{"reserved by wildcard", "production", Input{Hostname: "*.example.com", DNSProviderID: f.provider}, apperror.KindConflict},
		{"invalid", "production", Input{Hostname: "not a host"}, apperror.KindValidation},
		{"unknown env", "development", Input{Hostname: "dev.example.com"}, apperror.KindNotFound},
		{"redirect without primary", "staging", Input{Hostname: "*.st.example.com", DNSProviderID: f.provider, RedirectToPrimary: true}, apperror.KindValidation},
		{"https without tls", "production", Input{Hostname: "a.example.com", TLS: route.TLSNone, RedirectHTTPS: ptr(true)}, apperror.KindValidation},
		{"unknown provider", "production", Input{Hostname: "b.example.com", DNSProviderID: uuid.New(), ManageDNS: true}, apperror.KindValidation},
		{"port", "production", Input{Hostname: "c.example.com", TargetPort: ptr(0)}, apperror.KindValidation},
	}
	for _, c := range cases {
		if _, err := f.svc.Create(ctx, f.dev, f.app.ID, c.env, c.in); kind(err) != c.want {
			t.Errorf("%s: got %v, want %s", c.name, err, c.want)
		}
	}
	if _, err := f.svc.Create(ctx, f.viewer, f.app.ID, "production", Input{Hostname: "v.example.com"}); kind(err) != apperror.KindForbidden {
		t.Fatalf("viewer: %v", err)
	}
	if _, err := f.svc.Create(ctx, f.dev, uuid.New(), "production", Input{Hostname: "v.example.com"}); kind(err) != apperror.KindNotFound {
		t.Fatalf("unknown app: %v", err)
	}
}

func ptr[T any](v T) *T { return &v }

func TestUpdateCertificateLifecycle(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	d := f.create(t, application.Production, Input{Hostname: "shop.example.com"})
	f.queue.certs = nil

	off, err := f.svc.Update(ctx, f.dev, d.ID, Input{TLS: route.TLSNone})
	if err != nil {
		t.Fatal(err)
	}
	if off.RedirectHTTPS || off.Certificate != nil || len(f.store.certs) != 0 {
		t.Fatalf("tls off %+v", off)
	}
	on, err := f.svc.Update(ctx, f.dev, d.ID, Input{TLS: route.TLSDNS01, DNSProviderID: f.provider})
	if err != nil {
		t.Fatal(err)
	}
	if on.Certificate == nil || !slices.Equal(f.queue.certs, []uuid.UUID{d.ID}) || !slices.Contains(f.store.resets, d.ID) {
		t.Fatalf("tls on %+v, queue %v", on, f.queue.certs)
	}
	if !slices.Equal(f.queue.records, []uuid.UUID{d.ID}) {
		t.Fatalf("provider change must sync records: %v", f.queue.records)
	}
	if _, err := f.svc.Update(ctx, f.dev, d.ID, Input{RedirectToPrimary: true}); kind(err) != apperror.KindValidation {
		t.Fatalf("primary redirecting to itself: %v", err)
	}
	if _, err := f.svc.Update(ctx, f.dev, uuid.New(), Input{}); kind(err) != apperror.KindNotFound {
		t.Fatalf("unknown: %v", err)
	}
}

func TestPrimarySwitchAndDelete(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	a := f.create(t, application.Production, Input{Hostname: "shop.example.com"})
	b := f.create(t, application.Production, Input{Hostname: "www.example.com", RedirectToPrimary: true})

	if err := f.svc.Delete(ctx, f.dev, a.ID); kind(err) != apperror.KindConflict {
		t.Fatalf("delete primary with siblings: %v", err)
	}
	nb, err := f.svc.SetPrimary(ctx, f.dev, b.ID)
	if err != nil || !nb.IsPrimary || nb.RedirectToPrimary {
		t.Fatalf("set primary %+v %v", nb, err)
	}
	if err := f.svc.Delete(ctx, f.dev, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Delete(ctx, f.dev, b.ID); err != nil {
		t.Fatal("last primary must be deletable:", err)
	}
	if err := f.svc.Delete(ctx, f.dev, b.ID); kind(err) != apperror.KindNotFound {
		t.Fatalf("second delete: %v", err)
	}
}

func TestCheckDNSAndEnqueueFailures(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.queue.err = errors.New("redis down")
	d := f.create(t, application.Production, Input{Hostname: "shop.example.com"}) // enqueue failures are not fatal

	f.resolver.err = errors.New("i/o timeout")
	v, err := f.svc.CheckDNS(ctx, f.viewer, d.ID)
	if err != nil || v.DNSStatus != route.DNSError || v.DNSCheckedAt == nil {
		t.Fatalf("resolver error %+v %v", v.Domain, err)
	}
	f.resolver.err = nil
	if v, _ = f.svc.CheckDNS(ctx, f.viewer, d.ID); v.DNSStatus != route.DNSOK {
		t.Fatalf("ok %+v", v.Domain)
	}
	list, err := f.svc.List(ctx, f.viewer, f.app.ID)
	if err != nil || len(list) != 1 {
		t.Fatalf("list %v %v", list, err)
	}
	if _, err := f.svc.RequestCertificate(ctx, f.dev, d.ID); kind(err) != apperror.KindUnavailable {
		t.Fatalf("request with queue down: %v", err)
	}
}

// On the local network (ADR-017), domains are plain HTTP resolved by the
// local DNS: no certificate, no Cloudflare, wildcards included.
func TestLAN(t *testing.T) {
	f := setup(t)
	f.svc.opts.LAN = true
	f.svc.opts.ExpectedAddrs = nil
	ctx := context.Background()

	d := f.create(t, application.Production, Input{Hostname: "shop.lan"})
	if d.TLS != route.TLSNone || d.RedirectHTTPS || d.Certificate != nil || !d.IsPrimary || d.ManageDNS {
		t.Fatalf("defaults %+v %+v", d.Domain, d.Certificate)
	}
	if len(f.queue.certs) != 0 || len(f.queue.records) != 0 {
		t.Fatalf("no certificate nor record task expected: %+v", f.queue)
	}
	w := f.create(t, application.Production, Input{Hostname: "*.preview.lan"})
	if w.TLS != route.TLSNone || w.IsPrimary {
		t.Fatalf("wildcard %+v", w.Domain)
	}

	yes := true
	for name, in := range map[string]Input{
		"tls":            {Hostname: "a.lan", TLS: route.TLSHTTP01},
		"redirect_https": {Hostname: "b.lan", RedirectHTTPS: &yes},
		"manage_dns":     {Hostname: "c.lan", DNSProviderID: f.provider, ManageDNS: true},
	} {
		_, err := f.svc.Create(ctx, f.dev, f.app.ID, "production", in)
		var e *apperror.Error
		if !errors.As(err, &e) || e.Kind != apperror.KindValidation || len(e.Details) != 1 || e.Details[0].Field != name ||
			!strings.Contains(e.Details[0].Message, "réseau local") {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := f.svc.Update(ctx, f.dev, d.ID, Input{TLS: route.TLSDNS01, DNSProviderID: f.provider}); kind(err) != apperror.KindValidation {
		t.Fatalf("update to TLS: %v", err)
	}
}

// Behind Cloudflare Tunnel (ADR-016), Cloudflare serves HTTPS: domains are
// plain HTTP, wildcards included, and any certificate setting is refused.
func TestExternalHTTPS(t *testing.T) {
	f := setup(t)
	f.svc.opts.ExternalHTTPS = true
	f.svc.opts.ExpectedAddrs = nil
	ctx := context.Background()

	d := f.create(t, application.Production, Input{Hostname: "shop.example.com"})
	if d.TLS != route.TLSNone || d.RedirectHTTPS || d.Certificate != nil || !d.IsPrimary || d.DNSStatus != route.DNSOK {
		t.Fatalf("defaults %+v %+v", d.Domain, d.Certificate)
	}
	if len(f.queue.certs) != 0 || len(f.queue.records) != 0 {
		t.Fatalf("no certificate nor record task expected: %+v", f.queue)
	}
	w := f.create(t, application.Production, Input{Hostname: "*.preview.example.com"})
	if w.TLS != route.TLSNone || w.IsPrimary {
		t.Fatalf("wildcard %+v", w.Domain)
	}

	yes := true
	for name, in := range map[string]Input{
		"tls":            {Hostname: "a.example.com", TLS: route.TLSHTTP01},
		"redirect_https": {Hostname: "b.example.com", RedirectHTTPS: &yes},
		"manage_dns":     {Hostname: "c.example.com", DNSProviderID: f.provider, ManageDNS: true},
	} {
		_, err := f.svc.Create(ctx, f.dev, f.app.ID, "production", in)
		var e *apperror.Error
		if !errors.As(err, &e) || e.Kind != apperror.KindValidation || len(e.Details) != 1 || e.Details[0].Field != name ||
			!strings.Contains(e.Details[0].Message, "Cloudflare") {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := f.svc.Update(ctx, f.dev, d.ID, Input{TLS: route.TLSDNS01, DNSProviderID: f.provider}); kind(err) != apperror.KindValidation {
		t.Fatalf("update to TLS: %v", err)
	}
}
