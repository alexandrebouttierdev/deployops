// Package traefik generates, validates and activates the dynamic
// configuration read by Traefik's File Provider (ADR-010).
//
// Files are JSON documents (a subset of YAML) preceded by a comment: the
// output is deterministic and every value is escaped by encoding/json.
package traefik

// Entrypoints of the static configuration (deploy/traefik/traefik.yaml).
const (
	EntryPointWeb       = "web"
	EntryPointWebSecure = "websecure"
	EntryPointAPI       = "traefik"
)

// Internal services of Traefik that routers may reference.
const (
	ServiceNoop = "noop@internal"
	ServiceAPI  = "api@internal"
)

// Router priorities (ADR-010): ACME challenges first, then exact names, then
// wildcards.
const (
	PriorityACME     = 10000
	PriorityExact    = 100
	PriorityWildcard = 50
)

// Config is the subset of Traefik's dynamic configuration DeployOps emits.
type Config struct {
	HTTP *HTTPConfig `json:"http,omitempty"`
	TLS  *TLSConfig  `json:"tls,omitempty"`
}

// HTTPConfig holds HTTP routers, services and middlewares.
type HTTPConfig struct {
	Routers     map[string]Router     `json:"routers,omitempty"`
	Services    map[string]Service    `json:"services,omitempty"`
	Middlewares map[string]Middleware `json:"middlewares,omitempty"`
}

// Router routes requests matching Rule on its entrypoints.
type Router struct {
	EntryPoints []string   `json:"entryPoints"`
	Rule        string     `json:"rule"`
	Priority    int        `json:"priority"`
	Middlewares []string   `json:"middlewares,omitempty"`
	Service     string     `json:"service"`
	TLS         *RouterTLS `json:"tls,omitempty"`
}

// RouterTLS enables TLS on a router; the certificate is chosen by SNI among
// the declared ones (or Traefik's default one). CertResolver is only set on
// the console router (ConsoleResolver, ADR-014).
type RouterTLS struct {
	CertResolver string `json:"certResolver,omitempty"`
}

// ConsoleResolver is the certificate resolver of the static configuration
// that issues the console certificate (TLS-ALPN-01, ADR-014).
const ConsoleResolver = "console"

// Service is a load-balanced HTTP service.
type Service struct {
	LoadBalancer LoadBalancer `json:"loadBalancer"`
}

// LoadBalancer lists the servers of a service.
type LoadBalancer struct {
	Servers        []Server `json:"servers"`
	PassHostHeader bool     `json:"passHostHeader"`
}

// Server is one upstream URL.
type Server struct {
	URL string `json:"url"`
}

// Middleware is one of the redirections DeployOps generates.
type Middleware struct {
	RedirectScheme *RedirectScheme `json:"redirectScheme,omitempty"`
	RedirectRegex  *RedirectRegex  `json:"redirectRegex,omitempty"`
}

// RedirectScheme redirects to another scheme on the same host.
type RedirectScheme struct {
	Scheme    string `json:"scheme"`
	Permanent bool   `json:"permanent"`
}

// RedirectRegex rewrites the request URL into a redirection.
type RedirectRegex struct {
	Regex       string `json:"regex"`
	Replacement string `json:"replacement"`
	Permanent   bool   `json:"permanent"`
}

// TLSConfig declares certificates served by SNI.
type TLSConfig struct {
	Certificates []Certificate `json:"certificates"`
}

// Certificate references a certificate and its key by path, never by
// content.
type Certificate struct {
	CertFile string `json:"certFile"`
	KeyFile  string `json:"keyFile"`
}
