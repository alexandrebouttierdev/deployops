package traefik

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"deployops/internal/domain/route"
)

// Validate parses content strictly and checks it against the grammar
// DeployOps generates (ADR-010): it is the gate before any activation, so a
// bug in a generator or a tampered file never reaches Traefik.
func Validate(content []byte, mountDir string) (Config, error) {
	var cfg Config
	if bytes.Contains(content, []byte("{{")) {
		return cfg, errors.New("template delimiters are not allowed")
	}
	if !bytes.HasPrefix(content, []byte(Header)) {
		return cfg, errors.New("missing DeployOps header")
	}
	dec := json.NewDecoder(bytes.NewReader(content[len(Header):]))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return cfg, fmt.Errorf("parse: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return cfg, errors.New("trailing content after the configuration")
	}
	if cfg.HTTP != nil {
		if err := validateHTTP(cfg.HTTP); err != nil {
			return cfg, err
		}
	}
	if cfg.TLS != nil {
		if err := validateTLS(cfg.TLS, mountDir); err != nil {
			return cfg, err
		}
	}
	return cfg, nil
}

var (
	namePattern     = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,127}$`)
	hostRule        = regexp.MustCompile("^Host\\(`([^`]+)`\\)$")
	hostRegexpRule  = regexp.MustCompile("^HostRegexp\\(`([^`]+)`\\)$")
	pathRule        = regexp.MustCompile("^PathPrefix\\(`([^`]+)`\\)$")
	serverURL       = regexp.MustCompile(`^http://(dop-[a-z0-9][a-z0-9_-]{0,58}):([0-9]{1,5})$`)
	certFilePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}\.(crt|key)$`)
	replacement     = regexp.MustCompile(`^https?://([^/$]+)\$\{1\}$`)
)

func validateHTTP(h *HTTPConfig) error {
	for name, s := range h.Services {
		if !namePattern.MatchString(name) {
			return fmt.Errorf("invalid service name %q", name)
		}
		if len(s.LoadBalancer.Servers) != 1 {
			return fmt.Errorf("service %s: exactly one server expected", name)
		}
		u := s.LoadBalancer.Servers[0].URL
		if name == "deployops-api" {
			if err := checkUpstream(u); err != nil {
				return fmt.Errorf("service %s: %w", name, err)
			}
			continue
		}
		m := serverURL.FindStringSubmatch(u)
		if m == nil {
			return fmt.Errorf("service %s: invalid server URL %q", name, u)
		}
		if p, _ := strconv.Atoi(m[2]); p < 1 || p > 65535 {
			return fmt.Errorf("service %s: invalid port", name)
		}
	}
	for name, m := range h.Middlewares {
		if !namePattern.MatchString(name) {
			return fmt.Errorf("invalid middleware name %q", name)
		}
		switch {
		case m.RedirectScheme != nil && m.RedirectRegex == nil:
			if m.RedirectScheme.Scheme != "https" {
				return fmt.Errorf("middleware %s: unexpected scheme", name)
			}
		case m.RedirectRegex != nil && m.RedirectScheme == nil:
			r := m.RedirectRegex
			if r.Regex != redirectRegex {
				return fmt.Errorf("middleware %s: unexpected regex", name)
			}
			t := replacement.FindStringSubmatch(r.Replacement)
			if t == nil || !route.ValidHostname(t[1]) || route.IsWildcard(t[1]) {
				return fmt.Errorf("middleware %s: invalid replacement %q", name, r.Replacement)
			}
		default:
			return fmt.Errorf("middleware %s: exactly one redirection expected", name)
		}
	}
	for name, r := range h.Routers {
		if err := validateRouter(name, r, h); err != nil {
			return err
		}
	}
	return nil
}

func validateRouter(name string, r Router, h *HTTPConfig) error {
	if !namePattern.MatchString(name) {
		return fmt.Errorf("invalid router name %q", name)
	}
	if len(r.EntryPoints) != 1 {
		return fmt.Errorf("router %s: exactly one entrypoint expected", name)
	}
	ep := r.EntryPoints[0]
	if !slices.Contains([]string{EntryPointWeb, EntryPointWebSecure, EntryPointAPI}, ep) {
		return fmt.Errorf("router %s: unknown entrypoint %q", name, ep)
	}
	if (r.TLS != nil) != (ep == EntryPointWebSecure) {
		return fmt.Errorf("router %s: TLS must be set exactly on %s", name, EntryPointWebSecure)
	}
	if r.TLS != nil && r.TLS.CertResolver != "" &&
		(r.TLS.CertResolver != ConsoleResolver || name != consoleHTTPS || r.Service != "deployops-api") {
		return fmt.Errorf("router %s: unexpected certificate resolver", name)
	}
	if err := validateRule(name, r.Rule, ep); err != nil {
		return fmt.Errorf("router %s: %w", name, err)
	}
	if r.Priority < 1 || r.Priority > PriorityACME {
		return fmt.Errorf("router %s: invalid priority", name)
	}
	switch r.Service {
	case ServiceNoop:
		if len(r.Middlewares) == 0 {
			return fmt.Errorf("router %s: %s without a redirection", name, ServiceNoop)
		}
	case ServiceAPI:
		if ep != EntryPointAPI {
			return fmt.Errorf("router %s: %s outside of the private entrypoint", name, ServiceAPI)
		}
	default:
		if _, ok := h.Services[r.Service]; !ok {
			return fmt.Errorf("router %s: unknown service %q", name, r.Service)
		}
	}
	for _, m := range r.Middlewares {
		if _, ok := h.Middlewares[m]; !ok {
			return fmt.Errorf("router %s: unknown middleware %q", name, m)
		}
	}
	return nil
}

func validateRule(router, rule, entryPoint string) error {
	if m := hostRule.FindStringSubmatch(rule); m != nil {
		// The console in HTTP may be named by an IP address or a local
		// name (ADR-017).
		if router == consoleHTTP && entryPoint == EntryPointWeb && route.ValidConsoleHost(m[1]) {
			return nil
		}
		if !route.ValidHostname(m[1]) || route.IsWildcard(m[1]) {
			return fmt.Errorf("invalid host %q", m[1])
		}
		return nil
	}
	if m := hostRegexpRule.FindStringSubmatch(rule); m != nil {
		base, ok := strings.CutPrefix(m[1], `^[a-zA-Z0-9-]+\.`)
		host := "*." + strings.ReplaceAll(strings.TrimSuffix(base, "$"), `\.`, ".")
		if !ok || !strings.HasSuffix(base, "$") || !route.ValidHostname(host) || wildcardRegexp(host) != m[1] {
			return fmt.Errorf("invalid host pattern %q", m[1])
		}
		return nil
	}
	if m := pathRule.FindStringSubmatch(rule); m != nil {
		switch {
		case m[1] == ACMEChallengePath && entryPoint == EntryPointWeb,
			m[1] == "/api" && entryPoint == EntryPointAPI:
			return nil
		}
		return fmt.Errorf("unexpected path rule %q", rule)
	}
	return fmt.Errorf("unexpected rule %q", rule)
}

func validateTLS(t *TLSConfig, mountDir string) error {
	dir := path.Join(mountDir, "certs")
	for _, c := range t.Certificates {
		for _, f := range []string{c.CertFile, c.KeyFile} {
			if path.Dir(f) != dir || !certFilePattern.MatchString(path.Base(f)) {
				return fmt.Errorf("invalid certificate path %q", f)
			}
		}
		if strings.TrimSuffix(path.Base(c.CertFile), ".crt") != strings.TrimSuffix(path.Base(c.KeyFile), ".key") ||
			!strings.HasSuffix(c.CertFile, ".crt") || !strings.HasSuffix(c.KeyFile, ".key") {
			return fmt.Errorf("certificate and key do not match: %q, %q", c.CertFile, c.KeyFile)
		}
	}
	return nil
}

// RouterNames lists the routers of cfg, sorted.
func RouterNames(cfg Config) []string {
	if cfg.HTTP == nil {
		return nil
	}
	names := make([]string, 0, len(cfg.HTTP.Routers))
	for n := range cfg.HTTP.Routers {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}
