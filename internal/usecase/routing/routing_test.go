package routing

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/application"
	"deployops/internal/domain/route"
)

type fakeStore struct {
	domains []route.Domain
	certs   []route.StoredCertificate
}

func (f *fakeStore) ListEnvironmentDomains(_ context.Context, appID uuid.UUID, env application.Environment) ([]route.Domain, error) {
	var out []route.Domain
	for _, d := range f.domains {
		if d.ApplicationID == appID && d.Environment == env {
			out = append(out, d)
		}
	}
	return out, nil
}

func (f *fakeStore) ListAllDomains(context.Context) ([]route.Domain, error) { return f.domains, nil }

func (f *fakeStore) ListUsableCertificates(context.Context, time.Time) ([]route.StoredCertificate, error) {
	return f.certs, nil
}

type fakeApps map[uuid.UUID]application.Application

func (f fakeApps) GetApplication(_ context.Context, id uuid.UUID) (application.Application, error) {
	a, ok := f[id]
	if !ok {
		return a, application.ErrNotFound
	}
	return a, nil
}

type fakeCipher struct{}

func (fakeCipher) Decrypt(c []byte, ctx string) ([]byte, error) {
	if string(c) != "enc:"+ctx {
		return nil, errors.New("authentication failed")
	}
	return []byte("KEY"), nil
}

type fakeProxy struct {
	sites    map[string]Site
	synced   []Site
	certs    map[string]string
	writes   int
	pruned   map[string]bool
	applyErr error
}

func newProxy() *fakeProxy { return &fakeProxy{sites: map[string]Site{}, certs: map[string]string{}} }

func (p *fakeProxy) ApplySite(_ context.Context, s Site) error {
	if p.applyErr != nil {
		return p.applyErr
	}
	p.sites[s.Project] = s
	return nil
}
func (p *fakeProxy) RemoveSite(project string) error { delete(p.sites, project); return nil }
func (p *fakeProxy) SyncAll(_ context.Context, sites []Site) error {
	p.synced = sites
	return nil
}
func (p *fakeProxy) WriteCertificate(name string, chain, key []byte) error {
	p.writes++
	p.certs[name] = string(chain) + "|" + string(key)
	return nil
}
func (p *fakeProxy) HasCertificate(name string, chain []byte) bool {
	c, ok := p.certs[name]
	return ok && c == string(chain)+"|KEY"
}
func (p *fakeProxy) PruneCertificates(keep map[string]bool) error { p.pruned = keep; return nil }

type fakeNetworks struct{ attached []string }

func (n *fakeNetworks) Attach(_ context.Context, network string) error {
	n.attached = append(n.attached, network)
	return nil
}

func dom(app uuid.UUID, env application.Environment, host string, tls route.TLSMode) route.Domain {
	return route.Domain{ID: uuid.New(), ApplicationID: app, Environment: env, Hostname: host, TargetPort: 8080, TLS: tls, RedirectHTTPS: tls != route.TLSNone}
}

func cert(d route.Domain) route.StoredCertificate {
	return route.StoredCertificate{DomainID: d.ID, ChainPEM: []byte("CHAIN-" + d.Hostname), EncryptedKey: []byte("enc:" + route.CertificateKeyContext(d.ID))}
}

func TestBuildSite(t *testing.T) {
	app := uuid.New()
	primary := dom(app, application.Production, "shop.example.com", route.TLSHTTP01)
	primary.IsPrimary = true
	www := dom(app, application.Production, "www.example.com", route.TLSHTTP01)
	www.RedirectToPrimary = true
	plain := dom(app, application.Production, "plain.example.com", route.TLSNone)
	pending := dom(app, application.Production, "new.example.com", route.TLSHTTP01)

	site := BuildSite("dop-shop-production", []route.Domain{primary, www, plain, pending}, map[uuid.UUID]bool{primary.ID: true})
	byHost := map[string]Route{}
	for _, r := range site.Routes {
		byHost[r.Hostname] = r
	}
	if r := byHost["shop.example.com"]; !r.TLS || !r.RedirectHTTPS || r.Certificate != primary.ID.String() || r.RedirectTo != "" {
		t.Fatalf("primary %+v", r)
	}
	if r := byHost["www.example.com"]; r.RedirectTo != "shop.example.com" || !r.RedirectToTLS || r.RedirectHTTPS || r.Certificate != "" {
		t.Fatalf("www %+v", r)
	}
	if r := byHost["plain.example.com"]; r.TLS || r.RedirectHTTPS {
		t.Fatalf("plain %+v", r)
	}
	// No certificate yet: no redirection to an untrusted HTTPS.
	if r := byHost["new.example.com"]; !r.TLS || r.RedirectHTTPS {
		t.Fatalf("pending %+v", r)
	}
	if site.Routes[0].Hostname != "new.example.com" {
		t.Fatal("routes not sorted")
	}
	// Redirection target without certificate: plain HTTP.
	site = BuildSite("p", []route.Domain{primary, www}, nil)
	if r := site.Routes[1]; r.Hostname != "www.example.com" || r.RedirectToTLS {
		t.Fatalf("redirect without cert %+v", r)
	}
}

func setup() (*Service, *fakeStore, *fakeProxy, *fakeNetworks, application.Application) {
	app := application.Application{ID: uuid.New(), Slug: "shop", Environments: []application.EnvironmentConfig{{Environment: application.Production}}}
	store := &fakeStore{}
	proxy := newProxy()
	nets := &fakeNetworks{}
	return NewService(store, fakeApps{app.ID: app}, fakeCipher{}, proxy, nets, nil, nil), store, proxy, nets, app
}

func TestSyncEnvironment(t *testing.T) {
	svc, store, proxy, nets, app := setup()
	ctx := context.Background()
	target := route.Target{ApplicationID: app.ID, Environment: application.Production}
	d := dom(app.ID, application.Production, "shop.example.com", route.TLSHTTP01)
	d.IsPrimary = true
	store.domains = []route.Domain{d}
	store.certs = []route.StoredCertificate{cert(d)}

	if err := svc.SyncEnvironment(ctx, target); err != nil {
		t.Fatal(err)
	}
	site, ok := proxy.sites["dop-shop-production"]
	if !ok || len(site.Routes) != 1 || site.Routes[0].Certificate == "" {
		t.Fatalf("site %+v", proxy.sites)
	}
	if proxy.certs[d.ID.String()] != "CHAIN-shop.example.com|KEY" || !slices.Equal(nets.attached, []string{"dop-shop-production"}) {
		t.Fatalf("certs %v nets %v", proxy.certs, nets.attached)
	}
	// Unchanged certificate: not rewritten.
	if err := svc.SyncEnvironment(ctx, target); err != nil || proxy.writes != 1 {
		t.Fatalf("rewrite %d %v", proxy.writes, err)
	}
	// No domain left: the file goes.
	store.domains = nil
	if err := svc.SyncEnvironment(ctx, target); err != nil || len(proxy.sites) != 0 {
		t.Fatalf("remove %v %v", proxy.sites, err)
	}
	// Unknown application: nothing to do.
	if err := svc.SyncEnvironment(ctx, route.Target{ApplicationID: uuid.New(), Environment: application.Production}); err != nil {
		t.Fatal(err)
	}
	// Removed environment: the file goes.
	proxy.sites["dop-shop-staging"] = Site{}
	if err := svc.SyncEnvironment(ctx, route.Target{ApplicationID: app.ID, Environment: application.Staging}); err != nil || len(proxy.sites) != 0 {
		t.Fatalf("removed env %v %v", proxy.sites, err)
	}
	proxy.applyErr = errors.New("rejected")
	store.domains = []route.Domain{d}
	if err := svc.SyncEnvironment(ctx, target); err == nil {
		t.Fatal("apply error swallowed")
	}
}

func TestReconcile(t *testing.T) {
	svc, store, proxy, nets, app := setup()
	other := application.Application{ID: uuid.New(), Slug: "blog", Environments: []application.EnvironmentConfig{{Environment: application.Staging}}}
	svc.apps = fakeApps{app.ID: app, other.ID: other}
	a := dom(app.ID, application.Production, "shop.example.com", route.TLSHTTP01)
	b := dom(other.ID, application.Staging, "blog.example.com", route.TLSHTTP01)
	bad := cert(b)
	bad.EncryptedKey = []byte("tampered")
	gone := route.StoredCertificate{DomainID: uuid.New(), ChainPEM: []byte("x")}
	store.domains = []route.Domain{a, b}
	store.certs = []route.StoredCertificate{cert(a), bad, gone}

	err := svc.Reconcile(context.Background())
	if err == nil {
		t.Fatal("undecryptable key not reported")
	}
	if len(proxy.synced) != 2 || proxy.synced[0].Project != "dop-blog-staging" || proxy.synced[1].Project != "dop-shop-production" {
		t.Fatalf("synced %+v", proxy.synced)
	}
	if proxy.synced[0].Routes[0].Certificate != "" || proxy.synced[1].Routes[0].Certificate == "" {
		t.Fatal("certificates not projected")
	}
	if !slices.Equal(slices.Sorted(maps.Keys(proxy.pruned)), []string{a.ID.String()}) {
		t.Fatalf("keep %v", proxy.pruned)
	}
	if len(nets.attached) != 2 {
		t.Fatalf("attached %v", nets.attached)
	}
}

func TestExternalHTTPS(t *testing.T) {
	svc, store, proxy, _, app := setup()
	svc.WithExternalHTTPS()
	primary := dom(app.ID, application.Production, "shop.example.com", route.TLSNone)
	primary.IsPrimary = true
	www := dom(app.ID, application.Production, "www.example.com", route.TLSNone)
	www.RedirectToPrimary = true
	// A domain created before the switch to the tunnel keeps its TLS mode in
	// base: it is still served over plain HTTP, without redirection.
	legacy := dom(app.ID, application.Production, "old.example.com", route.TLSHTTP01)
	store.domains = []route.Domain{primary, www, legacy}
	store.certs = []route.StoredCertificate{cert(legacy)}

	if err := svc.SyncEnvironment(context.Background(), route.Target{ApplicationID: app.ID, Environment: application.Production}); err != nil {
		t.Fatal(err)
	}
	for _, r := range proxy.sites["dop-shop-production"].Routes {
		if r.TLS || r.RedirectHTTPS || r.Certificate != "" {
			t.Fatalf("route served over HTTPS behind the tunnel: %+v", r)
		}
		if r.Hostname == "www.example.com" && (r.RedirectTo != "shop.example.com" || !r.RedirectToTLS) {
			t.Fatalf("redirect must target https: %+v", r)
		}
	}
	if err := svc.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, r := range proxy.synced[0].Routes {
		if r.TLS || r.RedirectHTTPS || r.Certificate != "" {
			t.Fatalf("reconciled route %+v", r)
		}
	}
}

// On the local network (ADR-017), every route is plain HTTP, and so is the
// redirection to the primary domain.
func TestPlainHTTP(t *testing.T) {
	svc, store, proxy, _, app := setup()
	svc.WithPlainHTTP()
	primary := dom(app.ID, application.Production, "shop.lan", route.TLSNone)
	primary.IsPrimary = true
	www := dom(app.ID, application.Production, "www.shop.lan", route.TLSNone)
	www.RedirectToPrimary = true
	// A domain created in direct mode, before the switch to the local
	// network, keeps its certificate in base but is served over HTTP.
	legacy := dom(app.ID, application.Production, "old.example.com", route.TLSHTTP01)
	legacy.RedirectHTTPS = true
	store.domains = []route.Domain{primary, www, legacy}
	store.certs = []route.StoredCertificate{cert(legacy)}

	if err := svc.SyncEnvironment(context.Background(), route.Target{ApplicationID: app.ID, Environment: application.Production}); err != nil {
		t.Fatal(err)
	}
	routes := proxy.sites["dop-shop-production"].Routes
	if len(routes) != 3 {
		t.Fatalf("routes %+v", routes)
	}
	for _, r := range routes {
		if r.TLS || r.RedirectHTTPS || r.Certificate != "" || r.RedirectToTLS {
			t.Fatalf("route not in plain HTTP: %+v", r)
		}
		if r.Hostname == "www.shop.lan" && r.RedirectTo != "shop.lan" {
			t.Fatalf("redirect to primary lost: %+v", r)
		}
	}
	if err := svc.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, r := range proxy.synced[0].Routes {
		if r.TLS || r.RedirectHTTPS || r.Certificate != "" || r.RedirectToTLS {
			t.Fatalf("reconciled route %+v", r)
		}
	}
}
