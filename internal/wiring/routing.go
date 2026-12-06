package wiring

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"deployops/internal/config"
	"deployops/internal/infrastructure/acme"
	"deployops/internal/infrastructure/cloudflare"
	"deployops/internal/infrastructure/docker"
	"deployops/internal/infrastructure/encryption"
	"deployops/internal/infrastructure/traefik"
	"deployops/internal/repository/postgres"
	"deployops/internal/usecase/certificates"
	"deployops/internal/usecase/dnsproviders"
	"deployops/internal/usecase/domains"
	"deployops/internal/usecase/routing"
)

// Domains builds the domain use case.
func Domains(cfg config.Config, pool *pgxpool.Pool, queue domains.Queue, logger *slog.Logger) *domains.Service {
	var reserved []string
	if u, err := url.Parse(cfg.PublicURL); err == nil && u.Hostname() != "" {
		reserved = append(reserved, u.Hostname())
	}
	return domains.NewService(domains.Deps{
		Store:        postgres.NewDomains(pool),
		Applications: postgres.NewApplications(pool),
		Providers:    postgres.NewDNSProviders(pool),
		Resolver:     NewResolver(cfg.Routing.DNSResolver),
		Queue:        queue,
		Logger:       logger.With("component", "domains"),
	}, domains.Options{
		ExpectedAddrs: cfg.Routing.PublicAddrs, ReservedHosts: reserved, ExternalHTTPS: cfg.Routing.ExternalHTTPS(),
		LAN: cfg.Routing.LAN(),
	})
}

// DNSProviders builds the DNS provider use case.
func DNSProviders(cfg config.Config, pool *pgxpool.Pool, keys *encryption.Keyring, logger *slog.Logger) *dnsproviders.Service {
	return dnsproviders.NewService(postgres.NewDNSProviders(pool), postgres.NewDomains(pool),
		cloudflare.New(cfg.Routing.CloudflareAPIURL), keys, cfg.Routing.RecordAddrs(), logger.With("component", "dns"), nil)
}

// Routing builds the Traefik projection (Worker only): it creates the
// managed directory.
func Routing(cfg config.Config, pool *pgxpool.Pool, keys *encryption.Keyring, logger *slog.Logger) (*routing.Service, error) {
	r := cfg.Routing
	var checker traefik.Checker
	if r.TraefikAPIURL != "" {
		checker = traefik.NewAPIChecker(r.TraefikAPIURL)
	}
	store := traefik.NewStore(r.TraefikDir, r.TraefikMountDir, checker)
	if err := store.Init(); err != nil {
		return nil, err
	}
	var networks routing.Networks
	if r.TraefikContainer != "" {
		networks = traefikNetworks{c: docker.Client{Bin: cfg.Deploy.DockerBin}, container: r.TraefikContainer}
	}
	// Console in HTTP behind Cloudflare Tunnel (ADR-016) and on the local
	// network (ADR-017).
	core := traefik.Core{ACMEUpstream: r.ACMEUpstream, API: true, ConsoleHTTPOnly: r.ExternalHTTPS() || r.LAN()}
	if r.ConsoleRoute {
		if u, err := url.Parse(cfg.PublicURL); err == nil {
			core.Console = u.Hostname()
		}
	}
	proxy := traefikProxy{store: store, core: core}
	svc := routing.NewService(postgres.NewDomains(pool), postgres.NewApplications(pool), keys, proxy, networks,
		logger.With("component", "routing"), nil)
	switch {
	case r.LAN():
		svc.WithPlainHTTP()
	case r.ExternalHTTPS():
		svc.WithExternalHTTPS()
	}
	return svc, nil
}

// Certificates builds the certificate use case. In the API only HTTP-01
// answers are served: issuer, dns, routing and queue may be nil.
func Certificates(cfg config.Config, pool *pgxpool.Pool, keys *encryption.Keyring, dns *dnsproviders.Service,
	routes *routing.Service, queue certificates.Queue, notifier certificates.Notifier, logger *slog.Logger,
) (*certificates.Service, error) {
	r := cfg.Routing
	deps := certificates.Deps{Store: postgres.NewDomains(pool), Queue: queue, Cipher: keys, Notifier: notifier, Logger: logger.With("component", "certificates")}
	if dns != nil {
		deps.DNS = dns
	}
	if routes != nil {
		deps.Routing = routes
		issuer, err := acme.NewIssuer(acme.Options{DirectoryURL: r.ACMEDirectoryURL, CAFile: r.ACMECAFile})
		if err != nil {
			return nil, err
		}
		deps.Issuer = issuer
	}
	return certificates.NewService(deps, certificates.Options{
		DirectoryURL: r.ACMEDirectoryURL, Email: r.ACMEEmail, RenewBefore: r.ACMERenewBefore,
		HTTP01Enabled: r.ACMEUpstream != "",
		// No public CA reaches a server of the local network (ADR-017).
		Disabled: r.LAN(),
	}), nil
}

// traefikProxy adapts the Traefik store to the routing port.
type traefikProxy struct {
	store *traefik.Store
	core  traefik.Core
}

func toTraefikSite(s routing.Site) traefik.Site {
	out := traefik.Site{Project: s.Project}
	for _, r := range s.Routes {
		out.Routes = append(out.Routes, traefik.Route{
			ID: r.ID, Hostname: r.Hostname, Port: r.Port, TLS: r.TLS, RedirectHTTPS: r.RedirectHTTPS,
			RedirectTo: r.RedirectTo, RedirectToTLS: r.RedirectToTLS, Certificate: r.Certificate,
		})
	}
	return out
}

func (p traefikProxy) ApplySite(ctx context.Context, s routing.Site) error {
	content, err := traefik.RenderSite(toTraefikSite(s), p.store.MountDir())
	if err != nil {
		return err
	}
	return p.store.Apply(ctx, traefik.FileName(s.Project), content)
}

func (p traefikProxy) RemoveSite(project string) error {
	return p.store.Remove(traefik.FileName(project))
}

func (p traefikProxy) SyncAll(ctx context.Context, sites []routing.Site) error {
	files := map[string][]byte{}
	core, err := traefik.RenderCore(p.core)
	if err != nil {
		return err
	}
	files[traefik.CoreFile] = core
	var errs []error
	for _, s := range sites {
		content, err := traefik.RenderSite(toTraefikSite(s), p.store.MountDir())
		if err != nil {
			errs = append(errs, fmt.Errorf("render %s: %w", s.Project, err))
			continue
		}
		files[traefik.FileName(s.Project)] = content
	}
	return errors.Join(append(errs, p.store.Sync(ctx, files))...)
}

func (p traefikProxy) WriteCertificate(name string, chain, key []byte) error {
	return p.store.WriteCertificate(name, chain, key)
}

func (p traefikProxy) HasCertificate(name string, chain []byte) bool {
	return p.store.HasCertificate(name, chain)
}

func (p traefikProxy) PruneCertificates(keep map[string]bool) error {
	return p.store.PruneCertificates(keep)
}

// traefikNetworks attaches the Traefik container to application networks.
type traefikNetworks struct {
	c         docker.Client
	container string
}

func (n traefikNetworks) Attach(ctx context.Context, network string) error {
	return n.c.ConnectNetwork(ctx, network, n.container)
}

// resolver adapts net.Resolver to the domain use case: names without
// address become domains.ErrNoSuchHost.
type resolver struct{ r *net.Resolver }

// NewResolver returns the system resolver, or one querying server
// (host:port) when given.
func NewResolver(server string) domains.Resolver {
	r := &net.Resolver{}
	if server != "" {
		d := &net.Dialer{Timeout: 3 * time.Second}
		r = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return d.DialContext(ctx, network, server)
		}}
	}
	return resolver{r: r}
}

func (r resolver) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	addrs, err := r.r.LookupNetIP(ctx, network, host)
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
		return nil, fmt.Errorf("%w: %s", domains.ErrNoSuchHost, host)
	}
	if err == nil && len(addrs) == 0 {
		return nil, fmt.Errorf("%w: %s", domains.ErrNoSuchHost, host)
	}
	return addrs, err
}
