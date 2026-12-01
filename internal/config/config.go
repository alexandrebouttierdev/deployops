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
	"os"
	"strconv"
	"strings"
	"time"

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

	cfg.Health.CheckTimeout = l.duration("HEALTH_CHECK_TIMEOUT", 2*time.Second)

	cfg.Database.URL = l.secret("DATABASE_URL", true)
	cfg.Database.MaxConns = int32(l.int("DATABASE_MAX_CONNS", 10, 1, 1000))

	cfg.Redis.Addr = l.addr("REDIS_ADDR", "127.0.0.1:6379")
	cfg.Redis.Username = l.string("REDIS_USERNAME", "")
	cfg.Redis.Password = l.secret("REDIS_PASSWORD", false)
	cfg.Redis.DB = l.int("REDIS_DB", 0, 0, 15)

	cfg.Worker.Concurrency = l.int("WORKER_CONCURRENCY", 4, 1, 256)
	cfg.Worker.ShutdownTimeout = l.duration("WORKER_SHUTDOWN_TIMEOUT", 30*time.Second)
	cfg.Worker.HealthAddr = l.addr("WORKER_HEALTH_ADDR", "127.0.0.1:8081")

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
