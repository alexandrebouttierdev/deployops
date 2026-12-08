// Package config loads and validates the DeployOps configuration from
// environment variables. Every value is validated at startup so that a
// misconfigured process fails fast with an explicit message.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"deployops/internal/domain/route"
	"deployops/internal/infrastructure/encryption"
	"deployops/internal/logging"
)

// Prefix is prepended to every environment variable name.
const Prefix = "DEPLOYOPS_"

// Config is the complete process configuration.
type Config struct {
	Log      LogConfig
	API      APIConfig
	Health   HealthConfig
	Database DatabaseConfig
	Redis    RedisConfig
	Worker   WorkerConfig
	Auth     AuthConfig
	// Encryption holds the keys protecting secrets at rest (ADR-005).
	Encryption EncryptionConfig
	Git        GitConfig
	Deploy     DeployConfig
	Routing    RoutingConfig
	// Notifications configures outgoing notifications (ADR-013).
	Notifications NotificationsConfig
	// MetricsToken protects /metrics (API and Worker); empty disables it.
	MetricsToken Secret
	// PublicURL is the external URL of DeployOps (e.g. https://deploy.example.com),
	// empty when unknown. It is trusted as a browser origin.
	PublicURL string
}

// DeployConfig configures builds and deployments (ADR-008, ADR-009).
type DeployConfig struct {
	DataDir string
	Builder string
	// BuildkitAddr, when set, registers Builder with the buildx remote
	// driver at this address on Worker start (ADR-014).
	BuildkitAddr     string
	DockerBin        string
	GitBin           string
	BuildTimeout     time.Duration
	BuildConcurrency int
	WaitTimeout      time.Duration
	Stabilization    time.Duration
	HealthTimeout    time.Duration
	ImageRetention   int
	LogRetention     time.Duration
	// AuditRetention bounds the age of audit log entries.
	AuditRetention time.Duration
	// Security analyses (ADR-012).
	ScanTimeout   time.Duration
	ScanCAFile    string
	SemgrepConfig string
}

// Exposure modes (ADR-016).
const (
	// ExposureDirect: Traefik receives Internet traffic on ports 80 and
	// 443 and obtains the certificates.
	ExposureDirect = "direct"
	// ExposureCloudflareTunnel: cloudflared forwards the traffic to Traefik
	// over plain HTTP; Cloudflare terminates HTTPS.
	ExposureCloudflareTunnel = "cloudflare-tunnel"
	// ExposureLAN: local network only (ADR-017). Traefik serves plain
	// HTTP, without public certificate; names resolve through the local DNS
	// and PUBLIC_URL is an http:// URL (IP address or local name).
	ExposureLAN = "lan"
)

// RoutingConfig configures Traefik, DNS and certificates (ADR-010, ADR-011).
type RoutingConfig struct {
	// Exposure is ExposureDirect, ExposureCloudflareTunnel (ADR-016) or
	// ExposureLAN (ADR-017).
	Exposure string
	// TraefikDir is the managed directory (host path).
	TraefikDir string
	// TraefikMountDir is the same directory as seen by Traefik.
	TraefikMountDir string
	// TraefikContainer is attached to application networks; empty
	// disables attachment.
	TraefikContainer string
	// TraefikAPIURL is Traefik's private API, used to check activations.
	TraefikAPIURL string
	// ACMEUpstream is the DeployOps API as seen by Traefik (HTTP-01).
	ACMEUpstream string
	// ConsoleRoute routes the host of PublicURL to ACMEUpstream through
	// Traefik, with a certificate from its "console" resolver (ADR-014).
	ConsoleRoute bool
	// PublicAddrs are the addresses domains must resolve to (local
	// addresses in ExposureLAN).
	PublicAddrs []netip.Addr
	// DNSResolver is an optional resolver address (host:port).
	DNSResolver string
	// ACMEDirectoryURL, ACMEEmail and ACMECAFile configure the CA.
	ACMEDirectoryURL string
	ACMEEmail        string
	ACMECAFile       string
	ACMERenewBefore  time.Duration
	// CloudflareAPIURL is overridden in tests only.
	CloudflareAPIURL string
}

// ExternalHTTPS reports that HTTPS is terminated before Traefik.
func (r RoutingConfig) ExternalHTTPS() bool { return r.Exposure == ExposureCloudflareTunnel }

// LAN reports that DeployOps is only reachable from the local network, over
// plain HTTP (ADR-017).
func (r RoutingConfig) LAN() bool { return r.Exposure == ExposureLAN }

// RecordAddrs are the addresses published in managed DNS records (A/AAAA at
// a DNS provider). Never the local addresses of the lan exposure: a private
// address must not reach a public zone, even for a domain whose records were
// managed before a switch to the local network (ADR-017).
func (r RoutingConfig) RecordAddrs() []netip.Addr {
	if r.LAN() {
		return nil
	}
	return r.PublicAddrs
}

// LetsEncryptProduction is the default ACME directory.
const LetsEncryptProduction = "https://acme-v02.api.letsencrypt.org/directory"

// NotificationsConfig configures notification senders (ADR-013).
type NotificationsConfig struct {
	// AllowInsecureHTTP accepts http:// Gotify and webhook URLs (tests).
	AllowInsecureHTTP bool
	// TelegramAPIURL is overridden in tests only.
	TelegramAPIURL string
	SMTP           SMTPConfig
}

// SMTP TLS modes.
const (
	SMTPStartTLS = "starttls"
	SMTPTLS      = "tls"
	SMTPNone     = "none"
)

// SMTPConfig is the server used by email channels; empty Host disables
// them.
type SMTPConfig struct {
	Host     string
	Port     int
	Username string
	Password Secret
	From     string
	// TLS is starttls (default), tls (implicit) or none (local relay,
	// never with authentication).
	TLS string
}

type GitConfig struct {
	// AllowInsecureHTTP accepts http:// provider API URLs (tests, labs).
	AllowInsecureHTTP bool
}

type EncryptionConfig struct {
	// Key is the current 32-byte master key.
	Key []byte
	// PreviousKeys are accepted for decryption only, during a rotation.
	PreviousKeys [][]byte
}

// String, GoString and MarshalJSON never reveal keys.
func (e EncryptionConfig) String() string               { return redacted }
func (e EncryptionConfig) GoString() string             { return redacted }
func (e EncryptionConfig) MarshalJSON() ([]byte, error) { return []byte(`"` + redacted + `"`), nil }

// LogValue never reveals keys.
func (e EncryptionConfig) LogValue() slog.Value {
	return slog.GroupValue(slog.Bool("key_set", len(e.Key) > 0), slog.Int("previous_keys", len(e.PreviousKeys)))
}

type AuthConfig struct {
	// SessionTTL is the absolute lifetime of a session.
	SessionTTL time.Duration
	// SessionIdleTimeout ends a session unused for this long.
	SessionIdleTimeout time.Duration
	// CookieSecure sets the Secure attribute and the __Host- name prefix.
	// Only disable it for local HTTP development.
	CookieSecure bool
	// HashConcurrency bounds simultaneous Argon2id computations (64 MiB each).
	HashConcurrency int
}

type LogConfig struct {
	Level  slog.Level
	Format logging.Format
}

type APIConfig struct {
	Addr              string
	ReadHeaderTimeout time.Duration
	ReadTimeout       time.Duration
	WriteTimeout      time.Duration
	IdleTimeout       time.Duration
	ShutdownTimeout   time.Duration
	// TrustedProxies lists the IPs or CIDRs allowed to set X-Forwarded-For.
	// Empty means no proxy is trusted and the TCP peer address is used.
	TrustedProxies []string
	// TrustedOrigins lists extra browser origins allowed to send state
	// changing requests (CSRF protection, ADR-004).
	TrustedOrigins []string
	// WebDir is the built web interface served outside /api (ADR-014);
	// empty disables it (development uses the Vite server).
	WebDir string
}

type DatabaseConfig struct {
	// URL is the PostgreSQL connection string (it contains credentials).
	URL      Secret
	MaxConns int32
}

type RedisConfig struct {
	Addr     string
	Username string
	Password Secret
	DB       int
}

type WorkerConfig struct {
	// Concurrency is the maximum number of tasks processed simultaneously.
	Concurrency int
	// LockPoolMaxConns reserves one advisory-lock session per worker task.
	LockPoolMaxConns int32
	// ShutdownTimeout bounds the wait for in-flight tasks on shutdown.
	ShutdownTimeout time.Duration
	// HealthAddr is the listen address of the Worker probe endpoints.
	HealthAddr string
}

type HealthConfig struct {
	// CheckTimeout bounds the total duration of a readiness probe.
	CheckTimeout time.Duration
}

// FromEnv loads the configuration from the process environment.
func FromEnv() (Config, error) {
	return Load(os.LookupEnv)
}

// Load builds the configuration using lookup to read variables. All
// validation errors are reported together.
func Load(lookup func(string) (string, bool)) (Config, error) {
	l := &loader{lookup: lookup}
	var cfg Config

	cfg.Log.Level = l.logLevel("LOG_LEVEL", slog.LevelInfo)
	cfg.Log.Format = l.logFormat("LOG_FORMAT", logging.FormatJSON)

	cfg.API.Addr = l.addr("API_ADDR", "127.0.0.1:8080")
	cfg.API.ReadHeaderTimeout = l.duration("API_READ_HEADER_TIMEOUT", 5*time.Second)
	cfg.API.ReadTimeout = l.duration("API_READ_TIMEOUT", 30*time.Second)
	cfg.API.WriteTimeout = l.duration("API_WRITE_TIMEOUT", 30*time.Second)
	cfg.API.IdleTimeout = l.duration("API_IDLE_TIMEOUT", 120*time.Second)
	cfg.API.ShutdownTimeout = l.duration("API_SHUTDOWN_TIMEOUT", 15*time.Second)
	cfg.API.TrustedProxies = l.prefixes("API_TRUSTED_PROXIES")
	cfg.API.TrustedOrigins = l.origins("API_TRUSTED_ORIGINS")
	cfg.API.WebDir = l.string("WEB_DIR", "")
	if d := cfg.API.WebDir; d != "" && !strings.HasPrefix(d, "/") {
		l.fail("WEB_DIR", "must be an absolute path")
	}
	cfg.PublicURL = l.publicURL("PUBLIC_URL")
	cfg.MetricsToken = l.secret("METRICS_TOKEN", false)
	if t := cfg.MetricsToken.Reveal(); t != "" && len(t) < 16 {
		l.fail("METRICS_TOKEN", "must be at least 16 characters")
	}

	cfg.Health.CheckTimeout = l.duration("HEALTH_CHECK_TIMEOUT", 2*time.Second)

	cfg.Database.URL = l.secret("DATABASE_URL", true)
	cfg.Database.MaxConns = int32(l.int("DATABASE_MAX_CONNS", 10, 1, 1000))

	cfg.Redis.Addr = l.addr("REDIS_ADDR", "127.0.0.1:6379")
	cfg.Redis.Username = l.string("REDIS_USERNAME", "")
	cfg.Redis.Password = l.secret("REDIS_PASSWORD", false)
	cfg.Redis.DB = l.int("REDIS_DB", 0, 0, 15)

	cfg.Worker.Concurrency = l.int("WORKER_CONCURRENCY", 4, 1, 256)
	cfg.Worker.LockPoolMaxConns = int32(cfg.Worker.Concurrency)
	cfg.Worker.ShutdownTimeout = l.duration("WORKER_SHUTDOWN_TIMEOUT", 30*time.Second)
	cfg.Worker.HealthAddr = l.addr("WORKER_HEALTH_ADDR", "127.0.0.1:8081")

	cfg.Auth.SessionTTL = l.duration("SESSION_TTL", 7*24*time.Hour)
	cfg.Auth.SessionIdleTimeout = l.duration("SESSION_IDLE_TIMEOUT", 12*time.Hour)
	// Read first: the local network mode changes defaults (ADR-017).
	cfg.Routing.Exposure = l.string("EXPOSURE", ExposureDirect)
	lan := cfg.Routing.Exposure == ExposureLAN
	// Browsers drop Secure cookies received over plain HTTP: in the local
	// network mode, the session cookie is not Secure.
	cfg.Auth.CookieSecure = l.bool("SESSION_COOKIE_SECURE", !lan)
	if lan && cfg.Auth.CookieSecure {
		l.fail("SESSION_COOKIE_SECURE", "the lan exposure serves plain HTTP, where browsers drop Secure cookies: leave it unset")
	}
	cfg.Auth.HashConcurrency = l.int("AUTH_HASH_CONCURRENCY", 2, 1, 64)
	cfg.Encryption = l.encryption()
	cfg.Git.AllowInsecureHTTP = l.bool("GIT_ALLOW_INSECURE_HTTP", false)

	cfg.Deploy.DataDir = l.string("DATA_DIR", "/var/lib/deployops")
	cfg.Deploy.Builder = l.string("BUILDKIT_BUILDER", "deployops")
	cfg.Deploy.BuildkitAddr = l.string("BUILDKIT_ADDR", "")
	if a := cfg.Deploy.BuildkitAddr; a != "" && !strings.HasPrefix(a, "tcp://") && !strings.HasPrefix(a, "unix://") {
		l.fail("BUILDKIT_ADDR", "expected tcp://host:port or unix:///path")
	}
	cfg.Deploy.DockerBin = l.string("DOCKER_BIN", "docker")
	cfg.Deploy.GitBin = l.string("GIT_BIN", "git")
	cfg.Deploy.BuildTimeout = l.duration("BUILD_TIMEOUT", 20*time.Minute)
	cfg.Deploy.BuildConcurrency = l.int("BUILD_CONCURRENCY", 1, 1, 16)
	cfg.Deploy.WaitTimeout = l.duration("DEPLOY_WAIT_TIMEOUT", 2*time.Minute)
	cfg.Deploy.Stabilization = l.duration("DEPLOY_STABILIZATION", 15*time.Second)
	cfg.Deploy.HealthTimeout = l.duration("HEALTH_TIMEOUT", time.Minute)
	cfg.Deploy.ImageRetention = l.int("IMAGE_RETENTION", 5, 1, 100)
	cfg.Deploy.LogRetention = l.duration("LOG_RETENTION", 90*24*time.Hour)
	cfg.Deploy.AuditRetention = l.duration("AUDIT_RETENTION", 365*24*time.Hour)
	cfg.Deploy.ScanTimeout = l.duration("SCAN_TIMEOUT", 10*time.Minute)
	cfg.Deploy.ScanCAFile = l.string("SCAN_CA_FILE", "")
	cfg.Deploy.SemgrepConfig = l.string("SEMGREP_CONFIG", "p/default")
	if c := cfg.Deploy.SemgrepConfig; strings.ContainsAny(c, " \t\n") || (strings.HasPrefix(c, ".") || strings.HasPrefix(c, "-")) {
		l.fail("SEMGREP_CONFIG", "expected a registry rule set (p/default) or an absolute path")
	}
	if cfg.Deploy.BuildTimeout+cfg.Deploy.ScanTimeout+cfg.Deploy.WaitTimeout+cfg.Deploy.Stabilization+cfg.Deploy.HealthTimeout > 40*time.Minute {
		l.fail("BUILD_TIMEOUT", "build, scan, wait, stabilization and health timeouts must total at most 40m (deployment task limit 45m)")
	}

	r := &cfg.Routing
	r.TraefikDir = l.string("TRAEFIK_DIR", strings.TrimSuffix(cfg.Deploy.DataDir, "/")+"/traefik")
	r.TraefikMountDir = l.string("TRAEFIK_MOUNT_DIR", "/etc/traefik/deployops")
	r.TraefikContainer = l.string("TRAEFIK_CONTAINER", "deployops-traefik")
	r.TraefikAPIURL = l.httpURL("TRAEFIK_API_URL")
	r.ACMEUpstream = l.httpURL("TRAEFIK_ACME_UPSTREAM")
	r.ConsoleRoute = l.bool("TRAEFIK_CONSOLE_ROUTE", false)
	consoleScheme := "https://"
	if lan {
		consoleScheme = "http://"
	}
	if r.ConsoleRoute && (r.ACMEUpstream == "" || !strings.HasPrefix(cfg.PublicURL, consoleScheme)) {
		l.fail("TRAEFIK_CONSOLE_ROUTE", "requires an %s PUBLIC_URL and TRAEFIK_ACME_UPSTREAM", strings.TrimSuffix(consoleScheme, "://"))
	}
	r.PublicAddrs = append(l.ips("PUBLIC_IPV4", true), l.ips("PUBLIC_IPV6", false)...)
	switch r.Exposure {
	case ExposureDirect:
	case ExposureLAN:
		// No public certificate on the local network: the console is plain
		// HTTP, named by an IP address or a local name.
		if cfg.PublicURL != "" {
			if u, err := url.Parse(cfg.PublicURL); err != nil || u.Scheme != "http" || !route.ValidConsoleHost(u.Hostname()) {
				l.fail("EXPOSURE", "lan requires an http PUBLIC_URL naming an IPv4 address or a local name, such as http://192.168.1.28")
			}
		}
	case ExposureCloudflareTunnel:
		if !strings.HasPrefix(cfg.PublicURL, "https://") {
			l.fail("EXPOSURE", "cloudflare-tunnel requires an https PUBLIC_URL")
		}
		if len(r.PublicAddrs) > 0 {
			l.fail("EXPOSURE", "cloudflare-tunnel: leave PUBLIC_IPV4 and PUBLIC_IPV6 empty, domains resolve to Cloudflare")
		}
	default:
		l.fail("EXPOSURE", "must be %s, %s or %s, got %q", ExposureLAN, ExposureDirect, ExposureCloudflareTunnel, r.Exposure)
	}
	r.DNSResolver = l.string("DNS_RESOLVER", "")
	if r.DNSResolver != "" {
		if _, _, err := net.SplitHostPort(r.DNSResolver); err != nil {
			l.fail("DNS_RESOLVER", "expected host:port")
		}
	}
	r.ACMEDirectoryURL = l.httpURL("ACME_DIRECTORY_URL")
	if r.ACMEDirectoryURL == "" {
		r.ACMEDirectoryURL = LetsEncryptProduction
	}
	r.ACMEEmail = l.string("ACME_EMAIL", "")
	if r.ACMEEmail != "" && (!strings.Contains(r.ACMEEmail, "@") || strings.ContainsAny(r.ACMEEmail, " \t\r\n")) {
		l.fail("ACME_EMAIL", "invalid email address")
	}
	r.ACMECAFile = l.string("ACME_CA_FILE", "")
	r.ACMERenewBefore = l.duration("ACME_RENEW_BEFORE", 30*24*time.Hour)
	r.CloudflareAPIURL = l.httpURL("CLOUDFLARE_API_URL")
	if r.CloudflareAPIURL == "" {
		r.CloudflareAPIURL = "https://api.cloudflare.com/client/v4"
	}

	n := &cfg.Notifications
	n.AllowInsecureHTTP = l.bool("NOTIFICATIONS_ALLOW_INSECURE_HTTP", false)
	n.TelegramAPIURL = l.httpURL("TELEGRAM_API_URL")
	if n.TelegramAPIURL == "" {
		n.TelegramAPIURL = "https://api.telegram.org"
	}
	n.SMTP.Host = l.string("SMTP_HOST", "")
	n.SMTP.Port = l.int("SMTP_PORT", 587, 1, 65535)
	n.SMTP.Username = l.string("SMTP_USERNAME", "")
	n.SMTP.Password = l.secret("SMTP_PASSWORD", false)
	n.SMTP.From = l.string("SMTP_FROM", "")
	n.SMTP.TLS = l.string("SMTP_TLS", SMTPStartTLS)
	switch {
	case n.SMTP.TLS != SMTPStartTLS && n.SMTP.TLS != SMTPTLS && n.SMTP.TLS != SMTPNone:
		l.fail("SMTP_TLS", "expected starttls, tls or none")
	case n.SMTP.Host != "" && (n.SMTP.From == "" || !strings.Contains(n.SMTP.From, "@") || strings.ContainsAny(n.SMTP.From, "\r\n")):
		l.fail("SMTP_FROM", "a sender address is required with %sSMTP_HOST", Prefix)
	case n.SMTP.TLS == SMTPNone && n.SMTP.Username != "":
		l.fail("SMTP_TLS", "authentication requires an encrypted connection (starttls or tls)")
	case n.SMTP.Username != "" && !n.SMTP.Password.IsSet():
		l.fail("SMTP_PASSWORD", "required with %sSMTP_USERNAME", Prefix)
	}

	if cfg.Auth.SessionIdleTimeout > cfg.Auth.SessionTTL {
		l.fail("SESSION_IDLE_TIMEOUT", "must not exceed %sSESSION_TTL (%s)", Prefix, cfg.Auth.SessionTTL)
	}
	if cfg.Auth.SessionTTL < time.Minute || cfg.Auth.SessionIdleTimeout < time.Minute {
		l.fail("SESSION_TTL", "session durations must be at least 1m")
	}

	if err := errors.Join(l.errs...); err != nil {
		return Config{}, fmt.Errorf("invalid configuration: %w", err)
	}
	return cfg, nil
}

// LogValue renders the configuration for logs. It contains no secret.
func (c Config) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("log_level", c.Log.Level.String()),
		slog.String("log_format", string(c.Log.Format)),
		slog.String("api_addr", c.API.Addr),
		slog.Any("api_trusted_proxies", c.API.TrustedProxies),
		slog.String("web_dir", c.API.WebDir),
		slog.Any("api_trusted_origins", c.API.TrustedOrigins),
		slog.String("public_url", c.PublicURL),
		slog.String("session_ttl", c.Auth.SessionTTL.String()),
		slog.String("session_idle_timeout", c.Auth.SessionIdleTimeout.String()),
		slog.Bool("session_cookie_secure", c.Auth.CookieSecure),
		slog.Any("encryption", c.Encryption),
		slog.Bool("git_allow_insecure_http", c.Git.AllowInsecureHTTP),
		slog.String("data_dir", c.Deploy.DataDir),
		slog.String("buildkit_builder", c.Deploy.Builder),
		slog.String("build_timeout", c.Deploy.BuildTimeout.String()),
		slog.Int("image_retention", c.Deploy.ImageRetention),
		slog.String("scan_timeout", c.Deploy.ScanTimeout.String()),
		slog.String("semgrep_config", c.Deploy.SemgrepConfig),
		slog.String("traefik_dir", c.Routing.TraefikDir),
		slog.String("traefik_container", c.Routing.TraefikContainer),
		slog.Bool("traefik_console_route", c.Routing.ConsoleRoute),
		slog.String("exposure", c.Routing.Exposure),
		slog.String("acme_directory_url", c.Routing.ACMEDirectoryURL),
		slog.String("smtp_host", c.Notifications.SMTP.Host),
		slog.String("smtp_tls", c.Notifications.SMTP.TLS),
		slog.Any("public_addrs", c.Routing.PublicAddrs),
		slog.String("health_check_timeout", c.Health.CheckTimeout.String()),
		slog.Int("database_max_conns", int(c.Database.MaxConns)),
		slog.String("redis_addr", c.Redis.Addr),
		slog.Int("redis_db", c.Redis.DB),
		slog.Int("worker_concurrency", c.Worker.Concurrency),
		slog.String("worker_health_addr", c.Worker.HealthAddr),
	)
}

// loader reads variables and accumulates validation errors.
type loader struct {
	lookup func(string) (string, bool)
	errs   []error
}

func (l *loader) raw(name string) (string, bool) {
	v, ok := l.lookup(Prefix + name)
	v = strings.TrimSpace(v)
	return v, ok && v != ""
}

func (l *loader) fail(name, format string, args ...any) {
	l.errs = append(l.errs, fmt.Errorf("%s%s: %s", Prefix, name, fmt.Sprintf(format, args...)))
}

func (l *loader) string(name, def string) string {
	if v, ok := l.raw(name); ok {
		return v
	}
	return def
}

func (l *loader) int(name string, def, minValue, maxValue int) int {
	v, ok := l.raw(name)
	if !ok {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < minValue || n > maxValue {
		l.fail(name, "must be an integer between %d and %d, got %q", minValue, maxValue, v)
		return def
	}
	return n
}

// secret reads NAME, or the content of the file named by NAME_FILE. Setting
// both is an error. A trailing newline in the file is ignored.
func (l *loader) secret(name string, required bool) Secret {
	value, hasValue := l.raw(name)
	path, hasFile := l.raw(name + "_FILE")
	switch {
	case hasValue && hasFile:
		l.fail(name, "set either %s%s or %s%s_FILE, not both", Prefix, name, Prefix, name)
		return ""
	case hasFile:
		content, err := os.ReadFile(path)
		if err != nil {
			l.fail(name+"_FILE", "cannot read secret file: %v", err)
			return ""
		}
		value = strings.TrimRight(string(content), "\r\n")
		if value == "" {
			l.fail(name+"_FILE", "secret file %s is empty", path)
		}
		return Secret(value)
	case hasValue:
		return Secret(value)
	case required:
		l.fail(name, "is required (or %s%s_FILE)", Prefix, name)
	}
	return ""
}

func (l *loader) duration(name string, def time.Duration) time.Duration {
	v, ok := l.raw(name)
	if !ok {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		l.fail(name, "must be a positive duration such as 5s or 1m, got %q", v)
		return def
	}
	return d
}

func (l *loader) addr(name, def string) string {
	v := l.string(name, def)
	if _, _, err := net.SplitHostPort(v); err != nil {
		l.fail(name, "must be a host:port address, got %q", v)
	}
	return v
}

func (l *loader) prefixes(name string) []string {
	v, ok := l.raw(name)
	if !ok {
		return nil
	}
	var out []string
	for item := range strings.SplitSeq(v, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if _, err := netip.ParsePrefix(item); err != nil {
			if _, err := netip.ParseAddr(item); err != nil {
				l.fail(name, "%q is neither an IP address nor a CIDR", item)
				continue
			}
		}
		out = append(out, item)
	}
	return out
}

// encryption reads ENCRYPTION_KEY (required) and ENCRYPTION_PREVIOUS_KEYS
// (comma separated), both base64, both accepting the _FILE variant.
func (l *loader) encryption() EncryptionConfig {
	var e EncryptionConfig
	raw := l.secret("ENCRYPTION_KEY", true)
	if raw != "" {
		k, err := encryption.ParseKey(raw.Reveal())
		if err != nil {
			l.fail("ENCRYPTION_KEY", "%v (generate one with: deployops-api generate-encryption-key)", err)
		}
		e.Key = k
	}
	prev := l.secret("ENCRYPTION_PREVIOUS_KEYS", false)
	for i, item := range strings.Split(prev.Reveal(), ",") {
		if strings.TrimSpace(item) == "" {
			continue
		}
		k, err := encryption.ParseKey(item)
		if err != nil {
			l.fail("ENCRYPTION_PREVIOUS_KEYS", "key %d: %v", i+1, err)
			continue
		}
		e.PreviousKeys = append(e.PreviousKeys, k)
	}
	return e
}

func (l *loader) bool(name string, def bool) bool {
	v, ok := l.raw(name)
	if !ok {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		l.fail(name, "must be true or false, got %q", v)
		return def
	}
	return b
}

// origin validates a browser origin: scheme http(s), host, optional port,
// nothing else. It returns the canonical form scheme://host[:port].
func origin(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", false
	}
	return u.Scheme + "://" + strings.ToLower(u.Host), true
}

func (l *loader) origins(name string) []string {
	v, ok := l.raw(name)
	if !ok {
		return nil
	}
	var out []string
	for item := range strings.SplitSeq(v, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		o, ok := origin(item)
		if !ok {
			l.fail(name, "%q is not an origin such as https://deploy.example.com", item)
			continue
		}
		out = append(out, o)
	}
	return out
}

// publicURL accepts an absolute http(s) URL, possibly with a path prefix,
// and returns it without trailing slash.
func (l *loader) publicURL(name string) string {
	v, ok := l.raw(name)
	if !ok {
		return ""
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		l.fail(name, "must be an absolute http(s) URL such as https://deploy.example.com, got %q", v)
		return ""
	}
	return strings.TrimRight(u.String(), "/")
}

// PublicOrigin returns the origin of PublicURL, or "" when it is unset.
func (c Config) PublicOrigin() string {
	u, err := url.Parse(c.PublicURL)
	if c.PublicURL == "" || err != nil {
		return ""
	}
	return u.Scheme + "://" + strings.ToLower(u.Host)
}

// httpURL reads an optional http(s) URL without credentials.
func (l *loader) httpURL(name string) string {
	v := l.string(name, "")
	if v == "" {
		return ""
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		l.fail(name, "expected an http(s) URL without credentials")
		return ""
	}
	return strings.TrimSuffix(v, "/")
}

// ips reads a comma-separated list of IPv4 (v4) or IPv6 addresses.
func (l *loader) ips(name string, v4 bool) []netip.Addr {
	v := l.string(name, "")
	var out []netip.Addr
	for _, part := range strings.Split(v, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		a, err := netip.ParseAddr(part)
		if err != nil || a.Is4() != v4 || a.Zone() != "" {
			l.fail(name, "invalid address %q", part)
			continue
		}
		out = append(out, a)
	}
	return out
}

func (l *loader) logLevel(name string, def slog.Level) slog.Level {
	v, ok := l.raw(name)
	if !ok {
		return def
	}
	var level slog.Level
	if err := level.UnmarshalText([]byte(v)); err != nil {
		l.fail(name, "must be debug, info, warn or error, got %q", v)
		return def
	}
	return level
}

func (l *loader) logFormat(name string, def logging.Format) logging.Format {
	v, ok := l.raw(name)
	if !ok {
		return def
	}
	f, err := logging.ParseFormat(v)
	if err != nil {
		l.fail(name, "%v", err)
		return def
	}
	return f
}
