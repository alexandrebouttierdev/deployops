// Package domains manages the custom domains of application environments
// (specification §14.3, ADR-011): validation, primary domain, conflicts
// and DNS verification. Routing, records and certificates are applied by
// Worker tasks this package enqueues.
package domains

import (
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/application"
	"deployops/internal/domain/authz"
	"deployops/internal/domain/dnsprovider"
	"deployops/internal/domain/route"
)

// Store persists domains and certificate states.
type Store interface {
	CreateDomain(ctx context.Context, d route.Domain) (route.Domain, error)
	GetDomain(ctx context.Context, id uuid.UUID) (route.Domain, error)
	ListEnvironmentDomains(ctx context.Context, appID uuid.UUID, env application.Environment) ([]route.Domain, error)
	ListApplicationDomains(ctx context.Context, appID uuid.UUID) ([]route.Domain, error)
	UpdateDomain(ctx context.Context, d route.Domain) (route.Domain, error)
	SetPrimary(ctx context.Context, id uuid.UUID, at time.Time) (route.Domain, error)
	DeleteDomain(ctx context.Context, id uuid.UUID) error
	RecordDNSCheck(ctx context.Context, id uuid.UUID, status route.DNSStatus, detail string, at time.Time) (route.Domain, error)
	EnsureCertificate(ctx context.Context, domainID uuid.UUID, at time.Time) error
	DeleteCertificate(ctx context.Context, domainID uuid.UUID) error
	ResetCertificateSchedule(ctx context.Context, domainID uuid.UUID) error
	ListCertificates(ctx context.Context, domainIDs []uuid.UUID) (map[uuid.UUID]route.Certificate, error)
}

// Applications reads applications.
type Applications interface {
	GetApplication(ctx context.Context, id uuid.UUID) (application.Application, error)
}

// Providers reads DNS providers.
type Providers interface {
	GetProvider(ctx context.Context, id uuid.UUID) (dnsprovider.Provider, []byte, error)
}

// Resolver resolves A/AAAA records (net.Resolver satisfies it).
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// Queue enqueues the Worker tasks applying a change.
type Queue interface {
	EnqueueRoutingSync(ctx context.Context, t route.Target) error
	EnqueueCertificate(ctx context.Context, domainID uuid.UUID) error
	EnqueueDNSRecords(ctx context.Context, domainID uuid.UUID) error
	EnqueueDNSCleanup(ctx context.Context) error
}

// Options configures the use case.
type Options struct {
	// ExpectedAddrs are the public addresses domains must resolve to.
	ExpectedAddrs []netip.Addr
	// ReservedHosts cannot be routed to applications (DeployOps itself).
	ReservedHosts []string
	// DNSTimeout bounds one verification.
	DNSTimeout time.Duration
	// ExternalHTTPS: HTTPS is terminated before Traefik, by Cloudflare
	// Tunnel (ADR-016). Domains are plain HTTP, without certificate nor
	// managed DNS records.
	ExternalHTTPS bool
	// LAN: DeployOps is only reachable from the local network (ADR-017).
	// Domains are plain HTTP, without public certificate nor managed DNS
	// records; they resolve through the local DNS.
	LAN bool
}

// Deps are the collaborators of the use case.
type Deps struct {
	Store        Store
	Applications Applications
	Providers    Providers
	Resolver     Resolver
	Queue        Queue
	Logger       *slog.Logger
	Now          func() time.Time
}

// Service is the domain use case.
type Service struct {
	Deps
	opts Options
}

// NewService assembles the use case.
func NewService(d Deps, o Options) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	if o.DNSTimeout == 0 {
		o.DNSTimeout = 5 * time.Second
	}
	return &Service{Deps: d, opts: o}
}

// View is a domain with the state of its certificate, if any.
type View struct {
	route.Domain
	Certificate *route.Certificate
}

// Input are the settings given by a user. Nil pointers take defaults on
// creation and keep the current value on update.
type Input struct {
	Hostname          string // creation only
	TargetPort        *int
	TLS               route.TLSMode
	RedirectHTTPS     *bool
	RedirectToPrimary bool
	DNSProviderID     uuid.UUID
	ManageDNS         bool
}

var (
	errNotFound    = apperror.New(apperror.KindNotFound, "Domaine introuvable.")
	errAppNotFound = apperror.New(apperror.KindNotFound, "Application ou environnement introuvable.")
)

// List returns the domains of an application, every environment.
func (s *Service) List(ctx context.Context, p authz.Principal, appID uuid.UUID) ([]View, error) {
	if err := authz.Require(p, authz.ApplicationsRead); err != nil {
		return nil, err
	}
	if _, err := s.application(ctx, appID); err != nil {
		return nil, err
	}
	ds, err := s.Store.ListApplicationDomains(ctx, appID)
	if err != nil {
		return nil, err
	}
	return s.views(ctx, ds)
}

func (s *Service) views(ctx context.Context, ds []route.Domain) ([]View, error) {
	ids := make([]uuid.UUID, len(ds))
	for i, d := range ds {
		ids[i] = d.ID
	}
	certs, err := s.Store.ListCertificates(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]View, len(ds))
	for i, d := range ds {
		out[i] = View{Domain: d}
		if c, ok := certs[d.ID]; ok && d.HasTLS() {
			out[i].Certificate = &c
		}
	}
	return out, nil
}

func (s *Service) view(ctx context.Context, d route.Domain) (View, error) {
	v, err := s.views(ctx, []route.Domain{d})
	if err != nil {
		return View{}, err
	}
	return v[0], nil
}

func (s *Service) application(ctx context.Context, appID uuid.UUID) (application.Application, error) {
	app, err := s.Applications.GetApplication(ctx, appID)
	if errors.Is(err, application.ErrNotFound) {
		return app, errAppNotFound
	}
	return app, err
}

func (s *Service) domain(ctx context.Context, id uuid.UUID) (route.Domain, error) {
	d, err := s.Store.GetDomain(ctx, id)
	if errors.Is(err, route.ErrNotFound) {
		return d, errNotFound
	}
	return d, err
}

// Create adds a domain to an application environment.
func (s *Service) Create(ctx context.Context, p authz.Principal, appID uuid.UUID, rawEnv string, in Input) (View, error) {
	if err := authz.Require(p, authz.DomainsWrite); err != nil {
		return View{}, err
	}
	app, err := s.application(ctx, appID)
	if err != nil {
		return View{}, err
	}
	env, err := application.ParseEnvironment(rawEnv)
	if err != nil || !slices.ContainsFunc(app.Environments, func(e application.EnvironmentConfig) bool { return e.Environment == env }) {
		return View{}, errAppNotFound
	}
	host, err := route.NormalizeHostname(in.Hostname)
	if err != nil {
		return View{}, err
	}
	if s.reserved(host) {
		return View{}, apperror.New(apperror.KindConflict, "Ce nom est celui de DeployOps : il ne peut pas être routé vers une application.")
	}
	existing, err := s.Store.ListEnvironmentDomains(ctx, appID, env)
	if err != nil {
		return View{}, err
	}
	now := s.Now()
	d := route.Domain{
		ID: uuid.New(), ApplicationID: appID, Environment: env, Hostname: host,
		TargetPort: app.ContainerPort, CreatedBy: p.UserID, CreatedAt: now, UpdatedAt: now,
	}
	d.TLS = in.TLS
	if d.TLS == "" {
		switch {
		case s.opts.ExternalHTTPS, s.opts.LAN:
			d.TLS = route.TLSNone
		case route.IsWildcard(host):
			d.TLS = route.TLSDNS01
		default:
			d.TLS = route.TLSHTTP01
		}
	}
	if in.TargetPort != nil {
		d.TargetPort = *in.TargetPort
	}
	d.RedirectHTTPS = d.TLS != route.TLSNone
	if in.RedirectHTTPS != nil {
		d.RedirectHTTPS = *in.RedirectHTTPS
	}
	d.DNSProviderID, d.ManageDNS = in.DNSProviderID, in.ManageDNS
	// The first non-wildcard domain of an environment becomes its primary.
	hasPrimary := slices.ContainsFunc(existing, func(e route.Domain) bool { return e.IsPrimary })
	d.IsPrimary = !hasPrimary && !route.IsWildcard(host)
	d.RedirectToPrimary = in.RedirectToPrimary && !d.IsPrimary
	if d.RedirectToPrimary && !hasPrimary {
		return View{}, invalid("redirect_to_primary", "Aucun domaine principal vers lequel rediriger.")
	}
	if err := s.checkProvider(ctx, d); err != nil {
		return View{}, err
	}
	if err := s.validate(d); err != nil {
		return View{}, err
	}
	created, err := s.Store.CreateDomain(ctx, d)
	if err != nil {
		return View{}, writeError(err)
	}
	if created.HasTLS() {
		if err := s.Store.EnsureCertificate(ctx, created.ID, now); err != nil {
			return View{}, err
		}
	}
	s.afterChange(ctx, created, created.HasTLS(), created.ManageDNS)
	if checked, err := s.checkDNS(ctx, created); err == nil {
		created = checked
	}
	return s.view(ctx, created)
}

// Update changes the settings of a domain; its hostname is immutable.
func (s *Service) Update(ctx context.Context, p authz.Principal, id uuid.UUID, in Input) (View, error) {
	if err := authz.Require(p, authz.DomainsWrite); err != nil {
		return View{}, err
	}
	cur, err := s.domain(ctx, id)
	if err != nil {
		return View{}, err
	}
	d := cur
	if in.TargetPort != nil {
		d.TargetPort = *in.TargetPort
	}
	if in.TLS != "" {
		d.TLS = in.TLS
	}
	if in.RedirectHTTPS != nil {
		d.RedirectHTTPS = *in.RedirectHTTPS
	} else if d.TLS == route.TLSNone {
		d.RedirectHTTPS = false
	}
	d.RedirectToPrimary = in.RedirectToPrimary
	d.DNSProviderID, d.ManageDNS = in.DNSProviderID, in.ManageDNS
	if d.RedirectToPrimary {
		siblings, err := s.Store.ListEnvironmentDomains(ctx, d.ApplicationID, d.Environment)
		if err != nil {
			return View{}, err
		}
		if !slices.ContainsFunc(siblings, func(e route.Domain) bool { return e.IsPrimary }) {
			return View{}, invalid("redirect_to_primary", "Aucun domaine principal vers lequel rediriger.")
		}
	}
	if err := s.checkProvider(ctx, d); err != nil {
		return View{}, err
	}
	if err := s.validate(d); err != nil {
		return View{}, err
	}
	d.UpdatedAt = s.Now()
	updated, err := s.Store.UpdateDomain(ctx, d)
	if err != nil {
		return View{}, writeError(err)
	}
	issue := false
	switch {
	case !updated.HasTLS() && cur.HasTLS():
		if err := s.Store.DeleteCertificate(ctx, id); err != nil {
			return View{}, err
		}
	case updated.HasTLS() && updated.TLS != cur.TLS:
		if err := s.Store.EnsureCertificate(ctx, id, d.UpdatedAt); err != nil {
			return View{}, err
		}
		if err := s.Store.ResetCertificateSchedule(ctx, id); err != nil {
			return View{}, err
		}
		issue = true
	}
	records := updated.ManageDNS != cur.ManageDNS || updated.DNSProviderID != cur.DNSProviderID
	s.afterChange(ctx, updated, issue, records)
	return s.view(ctx, updated)
}

// SetPrimary makes a domain the primary one of its environment.
func (s *Service) SetPrimary(ctx context.Context, p authz.Principal, id uuid.UUID) (View, error) {
	if err := authz.Require(p, authz.DomainsWrite); err != nil {
		return View{}, err
	}
	d, err := s.domain(ctx, id)
	if err != nil {
		return View{}, err
	}
	if route.IsWildcard(d.Hostname) {
		return View{}, invalid("is_primary", "Un domaine wildcard ne peut pas être principal.")
	}
	if d.IsPrimary {
		return s.view(ctx, d)
	}
	updated, err := s.Store.SetPrimary(ctx, id, s.Now())
	if err != nil {
		return View{}, writeError(err)
	}
	s.afterChange(ctx, updated, false, false)
	return s.view(ctx, updated)
}

// Delete removes a domain, its route, certificate and managed records.
func (s *Service) Delete(ctx context.Context, p authz.Principal, id uuid.UUID) error {
	if err := authz.Require(p, authz.DomainsWrite); err != nil {
		return err
	}
	d, err := s.domain(ctx, id)
	if err != nil {
		return err
	}
	if d.IsPrimary {
		siblings, err := s.Store.ListEnvironmentDomains(ctx, d.ApplicationID, d.Environment)
		if err != nil {
			return err
		}
		if len(siblings) > 1 {
			return apperror.New(apperror.KindConflict,
				"Choisissez d'abord un autre domaine principal pour cet environnement.")
		}
	}
	if err := s.Store.DeleteDomain(ctx, id); err != nil {
		if errors.Is(err, route.ErrNotFound) {
			return errNotFound
		}
		return err
	}
	s.enqueue("routing sync", s.Queue.EnqueueRoutingSync(ctx, route.Target{ApplicationID: d.ApplicationID, Environment: d.Environment}))
	if d.ManageDNS {
		s.enqueue("dns cleanup", s.Queue.EnqueueDNSCleanup(ctx))
	}
	return nil
}

// CheckDNS verifies the resolution of a domain now.
func (s *Service) CheckDNS(ctx context.Context, p authz.Principal, id uuid.UUID) (View, error) {
	if err := authz.Require(p, authz.ApplicationsRead); err != nil {
		return View{}, err
	}
	d, err := s.domain(ctx, id)
	if err != nil {
		return View{}, err
	}
	checked, err := s.checkDNS(ctx, d)
	if err != nil {
		return View{}, err
	}
	return s.view(ctx, checked)
}

// RequestCertificate asks for an immediate (re)issuance attempt.
func (s *Service) RequestCertificate(ctx context.Context, p authz.Principal, id uuid.UUID) (View, error) {
	if err := authz.Require(p, authz.DomainsWrite); err != nil {
		return View{}, err
	}
	d, err := s.domain(ctx, id)
	if err != nil {
		return View{}, err
	}
	if !d.HasTLS() {
		return View{}, invalid("tls", "Ce domaine n'utilise pas HTTPS.")
	}
	if err := s.Store.EnsureCertificate(ctx, id, s.Now()); err != nil {
		return View{}, err
	}
	if err := s.Store.ResetCertificateSchedule(ctx, id); err != nil {
		return View{}, err
	}
	if err := s.Queue.EnqueueCertificate(ctx, id); err != nil {
		return View{}, apperror.Wrap(apperror.KindUnavailable, "La demande n'a pas pu être mise en file, réessayez.", err)
	}
	return s.view(ctx, d)
}

// checkDNS resolves the domain and records the outcome.
func (s *Service) checkDNS(ctx context.Context, d route.Domain) (route.Domain, error) {
	status, detail := Evaluate(ctx, s.Resolver, d.Hostname, s.opts.ExpectedAddrs, s.opts.DNSTimeout)
	return s.Store.RecordDNSCheck(ctx, d.ID, status, detail, s.Now())
}

// Evaluate resolves the check name of hostname and compares it with the
// expected addresses (ADR-011).
func Evaluate(ctx context.Context, r Resolver, hostname string, expected []netip.Addr, timeout time.Duration) (route.DNSStatus, string) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	addrs, err := r.LookupNetIP(ctx, "ip", route.CheckName(hostname))
	if err != nil {
		if isNotFound(err) {
			return route.DNSUnresolved, "Le nom n'existe pas dans le DNS."
		}
		return route.DNSError, "La résolution a échoué (délai dépassé ou serveur DNS indisponible)."
	}
	return route.EvaluateDNS(addrs, expected)
}

// ErrNoSuchHost is returned by resolvers for a name without address
// (NXDOMAIN or no A/AAAA record).
var ErrNoSuchHost = errors.New("no such host")

func isNotFound(err error) bool { return errors.Is(err, ErrNoSuchHost) }

func (s *Service) checkProvider(ctx context.Context, d route.Domain) error {
	if d.DNSProviderID == uuid.Nil {
		return nil
	}
	_, _, err := s.Providers.GetProvider(ctx, d.DNSProviderID)
	if errors.Is(err, dnsprovider.ErrNotFound) {
		return invalid("dns_provider_id", "Fournisseur DNS introuvable.")
	}
	return err
}

// reserved reports whether host is, or covers as a wildcard, a reserved
// name.
func (s *Service) reserved(host string) bool {
	for _, r := range s.opts.ReservedHosts {
		if r == "" {
			continue
		}
		if r == host {
			return true
		}
		if label, ok := strings.CutSuffix(r, "."+route.WildcardBase(host)); route.IsWildcard(host) && ok && !strings.Contains(label, ".") {
			return true
		}
	}
	return false
}

// afterChange enqueues the Worker tasks applying a change. Failures are
// logged: the periodic reconciliations apply the change later (ADR-010).
func (s *Service) afterChange(ctx context.Context, d route.Domain, issue, records bool) {
	s.enqueue("routing sync", s.Queue.EnqueueRoutingSync(ctx, route.Target{ApplicationID: d.ApplicationID, Environment: d.Environment}))
	if issue {
		s.enqueue("certificate", s.Queue.EnqueueCertificate(ctx, d.ID))
	}
	if records {
		s.enqueue("dns records", s.Queue.EnqueueDNSRecords(ctx, d.ID))
		s.enqueue("dns cleanup", s.Queue.EnqueueDNSCleanup(ctx))
	}
}

func (s *Service) enqueue(what string, err error) {
	if err != nil && s.Logger != nil {
		s.Logger.Warn("enqueue failed, left to reconciliation", "task", what, "error", err)
	}
}

func writeError(err error) error {
	switch {
	case errors.Is(err, route.ErrHostnameTaken):
		return apperror.New(apperror.KindConflict, "Ce nom de domaine est déjà utilisé.",
			apperror.Detail{Field: "hostname", Message: "Nom déjà associé à une application."})
	case errors.Is(err, route.ErrPrimaryTaken):
		return apperror.New(apperror.KindConflict, "Un autre domaine principal vient d'être défini, réessayez.")
	case errors.Is(err, route.ErrNotFound):
		return errNotFound
	case errors.Is(err, application.ErrEnvironmentNotFound):
		return errAppNotFound
	case errors.Is(err, dnsprovider.ErrNotFound):
		return invalid("dns_provider_id", "Fournisseur DNS introuvable.")
	}
	return err
}

// validate applies the rules of the exposure mode (ADR-011, ADR-016,
// ADR-017).
func (s *Service) validate(d route.Domain) error {
	switch {
	case s.opts.LAN:
		return d.ValidateLAN()
	case s.opts.ExternalHTTPS:
		return d.ValidateExternalHTTPS()
	}
	return d.Validate()
}

func invalid(field, message string) error {
	return apperror.New(apperror.KindValidation, "Domaine invalide.", apperror.Detail{Field: field, Message: message})
}
