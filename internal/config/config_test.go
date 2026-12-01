package config

import (
	"log/slog"
	"strings"
	"testing"
	"time"

	"deployops/internal/logging"
)

// env returns a lookup function backed by vars, keys given without prefix.
func env(vars map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		v, ok := vars[strings.TrimPrefix(name, Prefix)]
		return v, ok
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
