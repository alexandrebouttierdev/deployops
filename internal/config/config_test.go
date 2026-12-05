package config

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"deployops/internal/logging"
)

const (
	testDSN = "postgres://u:p@localhost:5432/db"
	// testKey is 32 zero bytes: a test value only.
	testKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
)

// env returns a lookup function backed by vars, keys given without prefix.
// DATABASE_URL defaults to testDSN unless vars sets it (an empty value unsets it).
func env(vars map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		key := strings.TrimPrefix(name, Prefix)
		if v, ok := vars[key]; ok {
			return v, v != ""
		}
		if key == "DATABASE_URL" {
			return testDSN, true
		}
		if key == "ENCRYPTION_KEY" {
			return testKey, true
		}
		return "", false
	}
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load(env(nil))
	if err != nil {
		t.Fatalf("Load with empty environment: %v", err)
	}
	if cfg.API.Addr != "127.0.0.1:8080" {
		t.Errorf("API.Addr = %q, want loopback default", cfg.API.Addr)
	}
	if cfg.Log.Format != logging.FormatJSON || cfg.Log.Level != slog.LevelInfo {
		t.Errorf("log defaults = %v/%v, want json/info", cfg.Log.Format, cfg.Log.Level)
	}
	if cfg.API.TrustedProxies != nil {
		t.Errorf("TrustedProxies = %v, no proxy must be trusted by default", cfg.API.TrustedProxies)
	}
}

func TestLoadOverrides(t *testing.T) {
	cfg, err := Load(env(map[string]string{
		"LOG_LEVEL":            "debug",
		"LOG_FORMAT":           "text",
		"API_ADDR":             "0.0.0.0:9000",
		"API_SHUTDOWN_TIMEOUT": "3s",
		"API_TRUSTED_PROXIES":  "10.0.0.0/8, 192.168.1.10",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Log.Level != slog.LevelDebug || cfg.Log.Format != logging.FormatText {
		t.Errorf("log = %v/%v", cfg.Log.Level, cfg.Log.Format)
	}
	if cfg.API.Addr != "0.0.0.0:9000" || cfg.API.ShutdownTimeout != 3*time.Second {
		t.Errorf("api = %+v", cfg.API)
	}
	if got := strings.Join(cfg.API.TrustedProxies, "|"); got != "10.0.0.0/8|192.168.1.10" {
		t.Errorf("TrustedProxies = %q", got)
	}
}

func TestLoadReportsAllErrors(t *testing.T) {
	_, err := Load(env(map[string]string{
		"LOG_LEVEL":            "loud",
		"API_ADDR":             "no-port",
		"API_SHUTDOWN_TIMEOUT": "-1s",
		"API_TRUSTED_PROXIES":  "not-an-ip",
	}))
	if err == nil {
		t.Fatal("Load must fail")
	}
	for _, name := range []string{"LOG_LEVEL", "API_ADDR", "API_SHUTDOWN_TIMEOUT", "API_TRUSTED_PROXIES"} {
		if !strings.Contains(err.Error(), Prefix+name) {
			t.Errorf("error does not mention %s: %v", name, err)
		}
	}
}

func TestBlankValueUsesDefault(t *testing.T) {
	cfg, err := Load(env(map[string]string{"API_ADDR": "   "}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.API.Addr != "127.0.0.1:8080" {
		t.Errorf("API.Addr = %q, blank must fall back to default", cfg.API.Addr)
	}
}

func TestDatabaseAndRedis(t *testing.T) {
	cfg, err := Load(env(map[string]string{
		"DATABASE_MAX_CONNS": "20",
		"REDIS_ADDR":         "redis:6379",
		"REDIS_PASSWORD":     "s3cret",
		"REDIS_DB":           "2",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Database.URL.Reveal() != testDSN || cfg.Database.MaxConns != 20 {
		t.Errorf("database = %+v", cfg.Database)
	}
	if cfg.Redis.Addr != "redis:6379" || cfg.Redis.Password.Reveal() != "s3cret" || cfg.Redis.DB != 2 {
		t.Errorf("redis = %+v", cfg.Redis)
	}
}

func TestDatabaseURLRequired(t *testing.T) {
	_, err := Load(env(map[string]string{"DATABASE_URL": ""}))
	if err == nil || !strings.Contains(err.Error(), Prefix+"DATABASE_URL") {
		t.Fatalf("missing DATABASE_URL must be reported, got %v", err)
	}
}

func TestSecretFromFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dsn")
	if err := os.WriteFile(path, []byte("postgres://from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(env(map[string]string{"DATABASE_URL": "", "DATABASE_URL_FILE": path}))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Database.URL.Reveal(); got != "postgres://from-file" {
		t.Errorf("URL = %q, trailing newline must be trimmed", got)
	}
}

func TestSecretFileErrors(t *testing.T) {
	empty := filepath.Join(t.TempDir(), "empty")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	tests := map[string]map[string]string{
		"both set":     {"DATABASE_URL_FILE": empty},
		"missing file": {"DATABASE_URL": "", "DATABASE_URL_FILE": "/nonexistent/dsn"},
		"empty file":   {"DATABASE_URL": "", "DATABASE_URL_FILE": empty},
	}
	for name, vars := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(env(vars)); err == nil {
				t.Fatal("Load must fail")
			}
		})
	}
}

func TestLogValueHidesSecrets(t *testing.T) {
	cfg, err := Load(env(map[string]string{"REDIS_PASSWORD": "s3cret"}))
	if err != nil {
		t.Fatal(err)
	}
	var buf strings.Builder
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("cfg", "config", cfg)
	if strings.Contains(buf.String(), "s3cret") || strings.Contains(buf.String(), "u:p@") {
		t.Fatalf("configuration log leaks a secret: %s", buf.String())
	}
}

func TestWorkerConfig(t *testing.T) {
	cfg, err := Load(env(map[string]string{"WORKER_CONCURRENCY": "8", "WORKER_HEALTH_ADDR": "0.0.0.0:9091"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Worker.Concurrency != 8 || cfg.Worker.HealthAddr != "0.0.0.0:9091" || cfg.Worker.ShutdownTimeout != 30*time.Second {
		t.Errorf("worker = %+v", cfg.Worker)
	}
	if _, err := Load(env(map[string]string{"WORKER_CONCURRENCY": "0"})); err == nil {
		t.Error("a concurrency of 0 must be rejected")
	}
}

func TestAuthDefaults(t *testing.T) {
	cfg, err := Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	a := cfg.Auth
	if a.SessionTTL != 7*24*time.Hour || a.SessionIdleTimeout != 12*time.Hour || !a.CookieSecure || a.HashConcurrency != 2 {
		t.Fatalf("auth defaults = %+v", a)
	}
	if cfg.PublicURL != "" || cfg.PublicOrigin() != "" || cfg.API.TrustedOrigins != nil {
		t.Fatalf("no origin must be trusted by default: %q %v", cfg.PublicURL, cfg.API.TrustedOrigins)
	}
}

func TestAuthOverrides(t *testing.T) {
	cfg, err := Load(env(map[string]string{
		"SESSION_TTL":           "24h",
		"SESSION_IDLE_TIMEOUT":  "30m",
		"SESSION_COOKIE_SECURE": "false",
		"AUTH_HASH_CONCURRENCY": "4",
		"PUBLIC_URL":            "https://Deploy.Example.com:8443/console/",
		"API_TRUSTED_ORIGINS":   "https://admin.example.com, http://127.0.0.1:5173/",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Auth.SessionTTL != 24*time.Hour || cfg.Auth.SessionIdleTimeout != 30*time.Minute || cfg.Auth.CookieSecure || cfg.Auth.HashConcurrency != 4 {
		t.Fatalf("auth = %+v", cfg.Auth)
	}
	if cfg.PublicURL != "https://Deploy.Example.com:8443/console" || cfg.PublicOrigin() != "https://deploy.example.com:8443" {
		t.Fatalf("public url = %q, origin %q", cfg.PublicURL, cfg.PublicOrigin())
	}
	if got := strings.Join(cfg.API.TrustedOrigins, "|"); got != "https://admin.example.com|http://127.0.0.1:5173" {
		t.Fatalf("TrustedOrigins = %q", got)
	}
}

func TestAuthValidation(t *testing.T) {
	cases := map[string]map[string]string{
		"SESSION_IDLE_TIMEOUT":  {"SESSION_TTL": "1h", "SESSION_IDLE_TIMEOUT": "2h"},
		"SESSION_TTL":           {"SESSION_TTL": "30s", "SESSION_IDLE_TIMEOUT": "10s"},
		"SESSION_COOKIE_SECURE": {"SESSION_COOKIE_SECURE": "maybe"},
		"AUTH_HASH_CONCURRENCY": {"AUTH_HASH_CONCURRENCY": "0"},
		"PUBLIC_URL":            {"PUBLIC_URL": "deploy.example.com"},
		"API_TRUSTED_ORIGINS":   {"API_TRUSTED_ORIGINS": "https://ok.example.com, https://x.example.com/path"},
	}
	for name, vars := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Load(env(vars))
			if err == nil || !strings.Contains(err.Error(), Prefix+name) {
				t.Fatalf("error = %v, want one about %s", err, name)
			}
		})
	}
}

func TestEncryptionKeys(t *testing.T) {
	cfg, err := Load(env(map[string]string{
		"ENCRYPTION_PREVIOUS_KEYS": "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=, AgICAgICAgICAgICAgICAgICAgICAgICAgICAgICAgI",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Encryption.Key) != 32 || len(cfg.Encryption.PreviousKeys) != 2 || cfg.Encryption.PreviousKeys[1][0] != 2 {
		t.Fatalf("encryption = %d bytes, %d previous", len(cfg.Encryption.Key), len(cfg.Encryption.PreviousKeys))
	}

	for name, vars := range map[string]map[string]string{
		"ENCRYPTION_KEY":           {"ENCRYPTION_KEY": "c2hvcnQ="},
		"ENCRYPTION_PREVIOUS_KEYS": {"ENCRYPTION_PREVIOUS_KEYS": "nope"},
	} {
		if _, err := Load(env(vars)); err == nil || !strings.Contains(err.Error(), Prefix+name) {
			t.Errorf("%s: error = %v", name, err)
		}
	}
}

func TestEncryptionKeyRequired(t *testing.T) {
	_, err := Load(env(map[string]string{"ENCRYPTION_KEY": ""}))
	if err == nil || !strings.Contains(err.Error(), "ENCRYPTION_KEY") {
		t.Fatalf("missing key = %v", err)
	}
}

func TestLogValueHidesEncryptionKeys(t *testing.T) {
	cfg, err := Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	slog.New(slog.NewJSONHandler(&b, nil)).Info("cfg", "config", cfg)
	if strings.Contains(b.String(), testKey[:10]) || !strings.Contains(b.String(), `"key_set":true`) {
		t.Fatalf("log = %s", b.String())
	}
	for _, s := range []string{fmt.Sprintf("%v", cfg), fmt.Sprintf("%+v", cfg), fmt.Sprintf("%#v", cfg)} {
		if strings.Contains(s, "[0 0 0") || strings.Contains(s, "0x0, 0x0") {
			t.Fatalf("formatting leaks the key: %s", s)
		}
	}
}

func TestDeployConfig(t *testing.T) {
	cfg, err := Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	d := cfg.Deploy
	if d.DataDir != "/var/lib/deployops" || d.Builder != "deployops" || d.BuildConcurrency != 1 || d.ImageRetention != 5 || d.BuildTimeout != 20*time.Minute {
		t.Fatalf("deploy defaults = %+v", d)
	}
	if _, err := Load(env(map[string]string{"BUILD_TIMEOUT": "50m"})); err == nil || !strings.Contains(err.Error(), "BUILD_TIMEOUT") {
		t.Fatalf("timeouts beyond the task limit = %v", err)
	}
	cfg, err = Load(env(map[string]string{"BUILDKIT_ADDR": "tcp://buildkitd:1234", "WEB_DIR": "/usr/share/deployops/web"}))
	if err != nil || cfg.Deploy.BuildkitAddr != "tcp://buildkitd:1234" || cfg.API.WebDir != "/usr/share/deployops/web" {
		t.Fatalf("buildkit and web = %+v, %v", cfg, err)
	}
	_, err = Load(env(map[string]string{"BUILDKIT_ADDR": "buildkitd:1234", "WEB_DIR": "web/dist"}))
	for _, name := range []string{"BUILDKIT_ADDR", "WEB_DIR"} {
		if err == nil || !strings.Contains(err.Error(), Prefix+name) {
			t.Errorf("%s not reported: %v", name, err)
		}
	}
}

func TestRoutingConfig(t *testing.T) {
	cfg, err := Load(env(map[string]string{"DATA_DIR": "/srv/dop/"}))
	if err != nil {
		t.Fatal(err)
	}
	r := cfg.Routing
	if r.TraefikDir != "/srv/dop/traefik" || r.TraefikMountDir != "/etc/traefik/deployops" || r.TraefikContainer != "deployops-traefik" ||
		r.ACMEDirectoryURL != LetsEncryptProduction || r.ACMERenewBefore != 30*24*time.Hour || len(r.PublicAddrs) != 0 {
		t.Fatalf("defaults %+v", r)
	}
	cfg, err = Load(env(map[string]string{
		"PUBLIC_IPV4": "203.0.113.10, 203.0.113.11", "PUBLIC_IPV6": "2001:db8::10",
		"TRAEFIK_API_URL": "http://127.0.0.1:8082/", "TRAEFIK_ACME_UPSTREAM": "http://host.docker.internal:8080",
		"ACME_DIRECTORY_URL": "https://acme-staging-v02.api.letsencrypt.org/directory", "ACME_EMAIL": "ops@example.com",
		"DNS_RESOLVER": "1.1.1.1:53", "TRAEFIK_CONSOLE_ROUTE": "true", "PUBLIC_URL": "https://deploy.example.com",
	}))
	if err != nil {
		t.Fatal(err)
	}
	r = cfg.Routing
	if len(r.PublicAddrs) != 3 || !r.ConsoleRoute || r.TraefikAPIURL != "http://127.0.0.1:8082" || r.ACMEEmail != "ops@example.com" {
		t.Fatalf("overrides %+v", r)
	}
	_, err = Load(env(map[string]string{
		"PUBLIC_IPV4": "2001:db8::1", "PUBLIC_IPV6": "203.0.113.1", "TRAEFIK_API_URL": "ftp://x",
		"ACME_EMAIL": "nope", "DNS_RESOLVER": "1.1.1.1", "ACME_DIRECTORY_URL": "https://u:p@acme.test/dir",
		"TRAEFIK_CONSOLE_ROUTE": "true",
	}))
	for _, name := range []string{"PUBLIC_IPV4", "PUBLIC_IPV6", "TRAEFIK_API_URL", "ACME_EMAIL", "DNS_RESOLVER", "ACME_DIRECTORY_URL", "TRAEFIK_CONSOLE_ROUTE"} {
		if err == nil || !strings.Contains(err.Error(), Prefix+name) {
			t.Errorf("%s not reported: %v", name, err)
		}
	}
}

func TestExposureConfig(t *testing.T) {
	cfg, err := Load(env(nil))
	if err != nil || cfg.Routing.Exposure != ExposureDirect || cfg.Routing.ExternalHTTPS() {
		t.Fatalf("default exposure %q %v", cfg.Routing.Exposure, err)
	}
	cfg, err = Load(env(map[string]string{"EXPOSURE": "cloudflare-tunnel", "PUBLIC_URL": "https://deploy.example.com"}))
	if err != nil || !cfg.Routing.ExternalHTTPS() {
		t.Fatalf("tunnel %+v %v", cfg.Routing, err)
	}
	for _, vars := range []map[string]string{
		{"EXPOSURE": "tunnel"},
		{"EXPOSURE": "cloudflare-tunnel", "PUBLIC_URL": "http://deploy.example.com"},
		{"EXPOSURE": "cloudflare-tunnel", "PUBLIC_URL": "https://deploy.example.com", "PUBLIC_IPV4": "203.0.113.10"},
	} {
		if _, err := Load(env(vars)); err == nil || !strings.Contains(err.Error(), Prefix+"EXPOSURE") {
			t.Errorf("%v not reported: %v", vars, err)
		}
	}
}

// The local network mode (ADR-017): plain HTTP console named by an IP
// address or a local name, session cookie without Secure, local addresses
// accepted for DNS checks; no Cloudflare nor public URL required.
func TestExposureLANConfig(t *testing.T) {
	lan := map[string]string{
		"EXPOSURE": "lan", "PUBLIC_URL": "http://192.168.1.28", "PUBLIC_IPV4": "192.168.1.28",
		"TRAEFIK_CONSOLE_ROUTE": "true", "TRAEFIK_ACME_UPSTREAM": "http://deployops-api:8080",
	}
	cfg, err := Load(env(lan))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Routing.LAN() || cfg.Routing.ExternalHTTPS() || cfg.Auth.CookieSecure || !cfg.Routing.ConsoleRoute ||
		len(cfg.Routing.PublicAddrs) != 1 || cfg.PublicOrigin() != "http://192.168.1.28" {
		t.Fatalf("lan %+v cookie secure %v", cfg.Routing, cfg.Auth.CookieSecure)
	}
	// The local address checks the local DNS, never feeds a public zone.
	if got := cfg.Routing.RecordAddrs(); got != nil {
		t.Fatalf("lan record addresses %v", got)
	}
	for _, ok := range []map[string]string{
		{"EXPOSURE": "lan"},
		{"EXPOSURE": "lan", "PUBLIC_URL": "http://deployops.lan"},
		{"EXPOSURE": "lan", "PUBLIC_URL": "http://deployops:8088"},
		{"EXPOSURE": "lan", "SESSION_COOKIE_SECURE": "false"},
	} {
		if _, err := Load(env(ok)); err != nil {
			t.Errorf("%v: %v", ok, err)
		}
	}
	for name, vars := range map[string]map[string]string{
		"EXPOSURE":              {"EXPOSURE": "lan", "PUBLIC_URL": "https://deploy.example.com"},
		"TRAEFIK_CONSOLE_ROUTE": {"EXPOSURE": "lan", "PUBLIC_URL": "https://192.168.1.28", "TRAEFIK_CONSOLE_ROUTE": "true", "TRAEFIK_ACME_UPSTREAM": "http://api:8080"},
		"SESSION_COOKIE_SECURE": {"EXPOSURE": "lan", "SESSION_COOKIE_SECURE": "true"},
	} {
		if _, err := Load(env(vars)); err == nil || !strings.Contains(err.Error(), Prefix+name) {
			t.Errorf("%v: %s not reported: %v", vars, name, err)
		}
	}
	// Other modes keep their defaults: Secure cookie, https console.
	cfg, err = Load(env(map[string]string{"EXPOSURE": "direct", "PUBLIC_IPV4": "203.0.113.10"}))
	if err != nil || !cfg.Auth.CookieSecure || len(cfg.Routing.RecordAddrs()) != 1 {
		t.Fatalf("direct: %v %v %v", cfg.Auth.CookieSecure, cfg.Routing.RecordAddrs(), err)
	}
	if _, err := Load(env(map[string]string{"PUBLIC_URL": "http://192.168.1.28", "TRAEFIK_CONSOLE_ROUTE": "true",
		"TRAEFIK_ACME_UPSTREAM": "http://api:8080"})); err == nil {
		t.Fatal("http console accepted in direct mode")
	}
}

func TestNotificationsConfig(t *testing.T) {
	cfg, err := Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	n := cfg.Notifications
	if n.SMTP.Host != "" || n.SMTP.Port != 587 || n.SMTP.TLS != SMTPStartTLS || n.TelegramAPIURL != "https://api.telegram.org" || n.AllowInsecureHTTP {
		t.Fatalf("defaults %+v", n)
	}
	cfg, err = Load(env(map[string]string{
		"SMTP_HOST": "smtp.example.com", "SMTP_PORT": "465", "SMTP_TLS": "tls", "SMTP_FROM": "DeployOps <deployops@example.com>",
		"SMTP_USERNAME": "deployops", "SMTP_PASSWORD": "smtp-s3cret",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if s := cfg.Notifications.SMTP; s.Port != 465 || s.TLS != SMTPTLS || s.Password.Reveal() != "smtp-s3cret" {
		t.Fatalf("smtp %+v", s)
	}
	var buf strings.Builder
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("cfg", "config", cfg)
	if strings.Contains(buf.String(), "smtp-s3cret") {
		t.Fatal("smtp password logged")
	}
	for _, bad := range []map[string]string{
		{"SMTP_TLS": "ssl"},
		{"SMTP_HOST": "smtp.example.com"},
		{"SMTP_HOST": "smtp.example.com", "SMTP_FROM": "a@b.c", "SMTP_TLS": "none", "SMTP_USERNAME": "u", "SMTP_PASSWORD": "p"},
		{"SMTP_HOST": "smtp.example.com", "SMTP_FROM": "a@b.c", "SMTP_USERNAME": "u"},
	} {
		if _, err := Load(env(bad)); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
}
