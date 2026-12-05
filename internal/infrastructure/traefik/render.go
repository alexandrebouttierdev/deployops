package traefik

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"

	"deployops/internal/domain/route"
)

// Header starts every generated file.
const Header = "# Généré par DeployOps : ne pas modifier, la réconciliation remplace ce fichier.\n"

// CoreFile is the file shared by every application (ADR-010).
const CoreFile = "deployops.yaml"

// ACMEChallengePath is the HTTP-01 path routed to the DeployOps API.
const ACMEChallengePath = "/.well-known/acme-challenge/"

// Site is the routing of one application environment: one file named after
// its Compose project.
type Site struct {
	// Project is the Compose project, also the network alias of the app
	// service (ADR-010).
	Project string
	Routes  []Route
}

// Route is the projection of one domain.
type Route struct {
	// ID names the routers; a domain UUID.
	ID       string
	Hostname string
	Port     int
	TLS      bool
	// RedirectHTTPS redirects plain HTTP to HTTPS (requires TLS).
	RedirectHTTPS bool
	// RedirectTo is the primary hostname to redirect to, if any;
	// RedirectToTLS tells whether it is served over HTTPS.
	RedirectTo    string
	RedirectToTLS bool
	// Certificate is the base name of the certificate files in certs/
	// ("<name>.crt", "<name>.key"), empty when none is valid yet.
	Certificate string
}

// Core configures the shared file.
type Core struct {
	// ACMEUpstream is the DeployOps API URL as seen by Traefik; empty
	// disables the HTTP-01 route.
	ACMEUpstream string
	// API exposes Traefik's API on the private "traefik" entrypoint.
	API bool
	// Console is the hostname of the DeployOps console, routed to
	// ACMEUpstream over HTTPS with a certificate from ConsoleResolver;
	// empty when the console is exposed otherwise (ADR-014).
	Console string
	// ConsoleHTTPOnly serves the console on the HTTP entrypoint, without
	// certificate or redirection: HTTPS is terminated before Traefik, by
	// Cloudflare Tunnel (ADR-016), or DeployOps is only reachable from the
	// local network (ADR-017). Console may then also be an IPv4 address or
	// a single-label local name (route.ValidConsoleHost).
	ConsoleHTTPOnly bool
}

var (
	projectPattern = regexp.MustCompile(`^dop-[a-z0-9][a-z0-9_-]{0,58}$`)
	idPattern      = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
)

// FileName returns the dynamic file of a Compose project.
func FileName(project string) string { return project + ".yaml" }

// HostRule returns the router rule matching hostname.
func HostRule(hostname string) string {
	if route.IsWildcard(hostname) {
		return "HostRegexp(`" + wildcardRegexp(hostname) + "`)"
	}
	return "Host(`" + hostname + "`)"
}

func wildcardRegexp(hostname string) string {
	return `^[a-zA-Z0-9-]+\.` + regexp.QuoteMeta(route.WildcardBase(hostname)) + `$`
}

// ServiceURL is the upstream of a project on a port.
func ServiceURL(project string, port int) string {
	return "http://" + project + ":" + strconv.Itoa(port)
}

// redirectRegex matches any absolute request URL, keeping its path and
// query in ${1}.
const redirectRegex = `^https?://[^/]+(.*)$`

// RenderSite returns the dynamic file of site. mountDir is the managed
// directory as seen by Traefik (ADR-010).
func RenderSite(site Site, mountDir string) ([]byte, error) {
	if !projectPattern.MatchString(site.Project) {
		return nil, fmt.Errorf("invalid project %q", site.Project)
	}
	cfg := Config{HTTP: &HTTPConfig{
		Routers:     map[string]Router{},
		Services:    map[string]Service{},
		Middlewares: map[string]Middleware{},
	}}
	var certs []Certificate
	redirectHTTPS := site.Project + "-redirect-https"
	for _, r := range site.Routes {
		if err := checkRoute(r); err != nil {
			return nil, err
		}
		service := fmt.Sprintf("%s-%d", site.Project, r.Port)
		cfg.HTTP.Services[service] = Service{LoadBalancer: LoadBalancer{
			Servers:        []Server{{URL: ServiceURL(site.Project, r.Port)}},
			PassHostHeader: true,
		}}
		priority := PriorityExact
		if route.IsWildcard(r.Hostname) {
			priority = PriorityWildcard
		}
		rule := HostRule(r.Hostname)

		// Target of requests that are not redirected elsewhere.
		var toPrimary string
		if r.RedirectTo != "" {
			toPrimary = r.ID + "-to-primary"
			scheme := "http"
			if r.RedirectToTLS {
				scheme = "https"
			}
			cfg.HTTP.Middlewares[toPrimary] = Middleware{RedirectRegex: &RedirectRegex{
				Regex:       redirectRegex,
				Replacement: scheme + "://" + r.RedirectTo + "${1}",
				Permanent:   true,
			}}
		}
		target := func(rt Router) Router {
			if toPrimary != "" {
				rt.Middlewares = []string{toPrimary}
				rt.Service = ServiceNoop
			} else {
				rt.Service = service
			}
			return rt
		}

		httpRouter := Router{EntryPoints: []string{EntryPointWeb}, Rule: rule, Priority: priority}
		if r.RedirectHTTPS && toPrimary == "" {
			cfg.HTTP.Middlewares[redirectHTTPS] = Middleware{RedirectScheme: &RedirectScheme{Scheme: "https", Permanent: true}}
			httpRouter.Middlewares = []string{redirectHTTPS}
			httpRouter.Service = ServiceNoop
		} else {
			httpRouter = target(httpRouter)
		}
		cfg.HTTP.Routers[r.ID+"-http"] = httpRouter

		if r.TLS {
			cfg.HTTP.Routers[r.ID+"-https"] = target(Router{
				EntryPoints: []string{EntryPointWebSecure}, Rule: rule, Priority: priority, TLS: &RouterTLS{},
			})
			if r.Certificate != "" {
				dir := path.Join(mountDir, "certs")
				certs = append(certs, Certificate{
					CertFile: path.Join(dir, r.Certificate+".crt"),
					KeyFile:  path.Join(dir, r.Certificate+".key"),
				})
			}
		}
	}
	if len(cfg.HTTP.Middlewares) == 0 {
		cfg.HTTP.Middlewares = nil
	}
	if len(cfg.HTTP.Routers) == 0 {
		cfg.HTTP = nil
	}
	if len(certs) > 0 {
		cfg.TLS = &TLSConfig{Certificates: certs}
	}
	return encode(cfg)
}

func checkRoute(r Route) error {
	switch {
	case !idPattern.MatchString(r.ID):
		return fmt.Errorf("invalid route id %q", r.ID)
	case !route.ValidHostname(r.Hostname):
		return fmt.Errorf("invalid hostname %q", r.Hostname)
	case r.Port < 1 || r.Port > 65535:
		return fmt.Errorf("invalid port %d", r.Port)
	case r.RedirectHTTPS && !r.TLS:
		return fmt.Errorf("route %s: HTTPS redirection without TLS", r.ID)
	case r.RedirectTo != "" && (!route.ValidHostname(r.RedirectTo) || route.IsWildcard(r.RedirectTo)):
		return fmt.Errorf("route %s: invalid redirection target %q", r.ID, r.RedirectTo)
	case r.Certificate != "" && (!idPattern.MatchString(r.Certificate) || !r.TLS):
		return fmt.Errorf("route %s: invalid certificate %q", r.ID, r.Certificate)
	}
	return nil
}

// Console routers and middleware (ADR-014).
const (
	consoleHTTPS    = "deployops-console-https"
	consoleHTTP     = "deployops-console-http"
	consoleRedirect = "deployops-console-redirect"
)

// RenderCore returns the shared file: HTTP-01 challenges routed to the
// DeployOps API, Traefik's API on its private entrypoint and, optionally, the
// console.
func RenderCore(core Core) ([]byte, error) {
	cfg := Config{HTTP: &HTTPConfig{Routers: map[string]Router{}}}
	if core.API {
		cfg.HTTP.Routers["deployops-traefik-api"] = Router{
			EntryPoints: []string{EntryPointAPI}, Rule: "PathPrefix(`/api`)", Priority: PriorityExact, Service: ServiceAPI,
		}
	}
	if core.ACMEUpstream != "" {
		if err := checkUpstream(core.ACMEUpstream); err != nil {
			return nil, err
		}
		cfg.HTTP.Routers["deployops-acme-http01"] = Router{
			EntryPoints: []string{EntryPointWeb}, Rule: "PathPrefix(`" + ACMEChallengePath + "`)",
			Priority: PriorityACME, Service: "deployops-api",
		}
		cfg.HTTP.Services = map[string]Service{"deployops-api": {LoadBalancer: LoadBalancer{
			Servers: []Server{{URL: strings.TrimSuffix(core.ACMEUpstream, "/")}},
		}}}
	}
	if core.Console != "" {
		validHost := route.ValidHostname(core.Console) && !route.IsWildcard(core.Console)
		if core.ConsoleHTTPOnly {
			validHost = route.ValidConsoleHost(core.Console)
		}
		if core.ACMEUpstream == "" || !validHost {
			return nil, fmt.Errorf("invalid console %q (a hostname and the API upstream are required)", core.Console)
		}
		rule := HostRule(core.Console)
		if core.ConsoleHTTPOnly {
			cfg.HTTP.Routers[consoleHTTP] = Router{
				EntryPoints: []string{EntryPointWeb}, Rule: rule, Priority: PriorityExact, Service: "deployops-api",
			}
			return encode(cfg)
		}
		cfg.HTTP.Routers[consoleHTTPS] = Router{
			EntryPoints: []string{EntryPointWebSecure}, Rule: rule, Priority: PriorityExact,
			Service: "deployops-api", TLS: &RouterTLS{CertResolver: ConsoleResolver},
		}
		cfg.HTTP.Routers[consoleHTTP] = Router{
			EntryPoints: []string{EntryPointWeb}, Rule: rule, Priority: PriorityExact,
			Middlewares: []string{consoleRedirect}, Service: ServiceNoop,
		}
		cfg.HTTP.Middlewares = map[string]Middleware{consoleRedirect: {RedirectScheme: &RedirectScheme{Scheme: "https", Permanent: true}}}
	}
	if len(cfg.HTTP.Routers) == 0 {
		cfg.HTTP = nil
	}
	return encode(cfg)
}

// checkUpstream accepts http(s)://host[:port] only.
func checkUpstream(raw string) error {
	u, err := url.Parse(strings.TrimSuffix(raw, "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(raw, "`{}") {
		return fmt.Errorf("invalid upstream URL %q (expected http(s)://host:port)", raw)
	}
	return nil
}

func encode(cfg Config) ([]byte, error) {
	var b bytes.Buffer
	b.WriteString(Header)
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(cfg); err != nil {
		return nil, fmt.Errorf("encode traefik configuration: %w", err)
	}
	return b.Bytes(), nil
}
