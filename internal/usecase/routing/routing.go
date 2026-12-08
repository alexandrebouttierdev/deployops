// Package routing projects the domains stored in the database onto Traefik
// (ADR-010): one dynamic file per application environment, certificate
// files, and Traefik attached to the application networks. The database
// is the source of truth; every operation is idempotent.
package routing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/application"
	"deployops/internal/domain/route"
)

// Store reads domains and certificates.
type Store interface {
	ListEnvironmentDomains(ctx context.Context, appID uuid.UUID, env application.Environment) ([]route.Domain, error)
	ListAllDomains(ctx context.Context) ([]route.Domain, error)
	ListUsableCertificates(ctx context.Context, now time.Time) ([]route.StoredCertificate, error)
}

// Applications reads applications.
type Applications interface {
	GetApplication(ctx context.Context, id uuid.UUID) (application.Application, error)
}

// Cipher decrypts certificate keys.
type Cipher interface {
	Decrypt(ciphertext []byte, context string) ([]byte, error)
}

// Site is the routing of one application environment.
type Site struct {
	Project string
	Routes  []Route
}

// Route is the projection of one domain (see traefik.Route).
type Route struct {
	ID            string
	Hostname      string
	Port          int
	TLS           bool
	RedirectHTTPS bool
	RedirectTo    string
	RedirectToTLS bool
	Certificate   string
}

// Proxy writes Traefik's configuration.
type Proxy interface {
	ApplySite(ctx context.Context, site Site) error
	RemoveSite(project string) error
	// SyncAll replaces every generated file (shared file included) by
	// sites and removes the others.
	SyncAll(ctx context.Context, sites []Site) error
	WriteCertificate(name string, chainPEM, keyPEM []byte) error
	HasCertificate(name string, chainPEM []byte) bool
	PruneCertificates(keep map[string]bool) error
}

// Networks attaches Traefik to application networks. Attaching to a
// network that does not exist yet (never deployed) is a no-op.
type Networks interface {
	Attach(ctx context.Context, network string) error
}

// Service is the routing use case.
type Service struct {
	store    Store
	apps     Applications
	cipher   Cipher
	proxy    Proxy
	networks Networks
	logger   *slog.Logger
	now      func() time.Time
	// externalHTTPS: Cloudflare Tunnel terminates HTTPS (ADR-016).
	externalHTTPS bool
	// plainHTTP: local network only, everything is served over HTTP
	// (ADR-017).
	plainHTTP bool
	// mu serializes projections: they read the database then write files.
	mu sync.Mutex
}

// WithExternalHTTPS projects every route as plain HTTP: HTTPS is
// terminated before Traefik, by Cloudflare Tunnel (ADR-016).
func (s *Service) WithExternalHTTPS() *Service {
	s.externalHTTPS = true
	return s
}

// WithPlainHTTP projects every route as plain HTTP, redirections
// included: DeployOps is only reachable from the local network, without
// any certificate (ADR-017).
func (s *Service) WithPlainHTTP() *Service {
	s.plainHTTP = true
	return s
}

func (s *Service) site(project string, domains []route.Domain, certs map[uuid.UUID]bool) Site {
	site := BuildSite(project, domains, certs)
	switch {
	case s.plainHTTP:
		site = PlainHTTPSite(site)
	case s.externalHTTPS:
		site = ExternalHTTPSSite(site)
	}
	return site
}

// PlainHTTPSite serves site over HTTP only (ADR-017): no TLS router, no
// redirection to HTTPS, and redirections to the primary domain stay in
// HTTP. Domains created with a certificate before a switch to the local
// network mode keep it in base but are served over HTTP.
func PlainHTTPSite(site Site) Site {
	out := Site{Project: site.Project, Routes: make([]Route, len(site.Routes))}
	for i, r := range site.Routes {
		r.TLS, r.RedirectHTTPS, r.Certificate, r.RedirectToTLS = false, false, "", false
		out.Routes[i] = r
	}
	return out
}

// ExternalHTTPSSite adapts site to an HTTPS proxy placed before Traefik
// (ADR-016): requests reach Traefik over plain HTTP, so a Traefik redirect
// to HTTPS would loop; visitors always use HTTPS, so a redirection to the
// primary domain targets https.
func ExternalHTTPSSite(site Site) Site {
	out := Site{Project: site.Project, Routes: make([]Route, len(site.Routes))}
	for i, r := range site.Routes {
		r.TLS, r.RedirectHTTPS, r.Certificate = false, false, ""
		r.RedirectToTLS = r.RedirectTo != ""
		out.Routes[i] = r
	}
	return out
}

// NewService assembles the use case. networks may be nil (no attachment).
func NewService(store Store, apps Applications, cipher Cipher, proxy Proxy, networks Networks, logger *slog.Logger, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{store: store, apps: apps, cipher: cipher, proxy: proxy, networks: networks, logger: logger, now: now}
}

// RemoveProject deletes the Traefik file of a Compose project.
func (s *Service) RemoveProject(_ context.Context, project string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.proxy.RemoveSite(project)
}

// SyncEnvironment projects the domains of one application environment.
func (s *Service) SyncEnvironment(ctx context.Context, t route.Target) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	app, err := s.apps.GetApplication(ctx, t.ApplicationID)
	if errors.Is(err, application.ErrNotFound) {
		return nil // its file is removed by the next reconciliation
	}
	if err != nil {
		return err
	}
	project := application.ComposeProject(app.Slug, t.Environment)
	if !hasEnvironment(app, t.Environment) {
		return s.proxy.RemoveSite(project)
	}
	domains, err := s.store.ListEnvironmentDomains(ctx, t.ApplicationID, t.Environment)
	if err != nil {
		return err
	}
	// A certificate that cannot be written leaves its domain without it;
	// the error is reported once the rest is applied.
	certs, certErr := s.writeCertificates(ctx, domains)
	if certs == nil {
		return certErr
	}
	if len(domains) == 0 {
		return errors.Join(certErr, s.proxy.RemoveSite(project))
	}
	if err := s.proxy.ApplySite(ctx, s.site(project, domains, certs)); err != nil {
		return errors.Join(certErr, err)
	}
	return errors.Join(certErr, s.attach(ctx, project))
}

// Reconcile projects every domain: files are regenerated, orphans removed,
// certificate files rewritten and pruned, networks attached.
func (s *Service) Reconcile(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.store.ListAllDomains(ctx)
	if err != nil {
		return err
	}
	certs, certErr := s.writeCertificates(ctx, all)
	if certs == nil {
		return certErr
	}
	errs := []error{certErr}
	keep := map[string]bool{}
	for id := range certs {
		keep[id.String()] = true
	}

	byTarget := map[route.Target][]route.Domain{}
	for _, d := range all {
		t := route.Target{ApplicationID: d.ApplicationID, Environment: d.Environment}
		byTarget[t] = append(byTarget[t], d)
	}
	var sites []Site
	apps := map[uuid.UUID]application.Application{}
	for t, ds := range byTarget {
		app, ok := apps[t.ApplicationID]
		if !ok {
			if app, err = s.apps.GetApplication(ctx, t.ApplicationID); err != nil {
				errs = append(errs, fmt.Errorf("application %s: %w", t.ApplicationID, err))
				continue
			}
			apps[t.ApplicationID] = app
		}
		if hasEnvironment(app, t.Environment) {
			sites = append(sites, s.site(application.ComposeProject(app.Slug, t.Environment), ds, certs))
		}
	}
	slices.SortFunc(sites, func(a, b Site) int {
		switch {
		case a.Project < b.Project:
			return -1
		case a.Project > b.Project:
			return 1
		}
		return 0
	})
	if err := s.proxy.SyncAll(ctx, sites); err != nil {
		errs = append(errs, err)
	}
	if err := s.proxy.PruneCertificates(keep); err != nil {
		errs = append(errs, err)
	}
	for _, site := range sites {
		if err := s.attach(ctx, site.Project); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// writeCertificates writes the files of the usable certificates of
// domains (when they changed) and returns the domains that have one. The
// map is nil only when nothing could be read; otherwise errors concern
// single certificates.
func (s *Service) writeCertificates(ctx context.Context, domains []route.Domain) (map[uuid.UUID]bool, error) {
	usable, err := s.store.ListUsableCertificates(ctx, s.now())
	if err != nil {
		return nil, err
	}
	wanted := map[uuid.UUID]bool{}
	for _, d := range domains {
		if d.HasTLS() {
			wanted[d.ID] = true
		}
	}
	have := map[uuid.UUID]bool{}
	var errs []error
	for _, c := range usable {
		if !wanted[c.DomainID] {
			continue
		}
		name := c.DomainID.String()
		if !s.proxy.HasCertificate(name, c.ChainPEM) {
			key, err := s.cipher.Decrypt(c.EncryptedKey, route.CertificateKeyContext(c.DomainID))
			if err != nil {
				errs = append(errs, fmt.Errorf("decrypt certificate key of %s: %w", name, err))
				continue
			}
			if err := s.proxy.WriteCertificate(name, c.ChainPEM, key); err != nil {
				errs = append(errs, err)
				continue
			}
		}
		have[c.DomainID] = true
	}
	return have, errors.Join(errs...)
}

func (s *Service) attach(ctx context.Context, project string) error {
	if s.networks == nil {
		return nil
	}
	if err := s.networks.Attach(ctx, project); err != nil {
		return fmt.Errorf("attach traefik to %s: %w", project, err)
	}
	return nil
}

func hasEnvironment(app application.Application, env application.Environment) bool {
	return slices.ContainsFunc(app.Environments, func(e application.EnvironmentConfig) bool { return e.Environment == env })
}

// BuildSite projects the domains of an environment (ADR-010). HTTP is only
// redirected to HTTPS once a certificate is usable: until then Traefik
// would present its untrusted default certificate.
func BuildSite(project string, domains []route.Domain, certs map[uuid.UUID]bool) Site {
	var primary *route.Domain
	for i := range domains {
		if domains[i].IsPrimary {
			primary = &domains[i]
		}
	}
	site := Site{Project: project}
	for _, d := range domains {
		r := Route{
			ID: d.ID.String(), Hostname: d.Hostname, Port: d.TargetPort, TLS: d.HasTLS(),
			RedirectHTTPS: d.RedirectHTTPS && d.HasTLS() && certs[d.ID],
		}
		if certs[d.ID] {
			r.Certificate = d.ID.String()
		}
		if d.RedirectToPrimary && primary != nil && primary.ID != d.ID {
			r.RedirectTo = primary.Hostname
			r.RedirectToTLS = primary.HasTLS() && certs[primary.ID]
		}
		site.Routes = append(site.Routes, r)
	}
	slices.SortFunc(site.Routes, func(a, b Route) int {
		switch {
		case a.Hostname < b.Hostname:
			return -1
		case a.Hostname > b.Hostname:
			return 1
		}
		return 0
	})
	return site
}
