package httpapi

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"deployops/internal/delivery/probe"
	"deployops/internal/logging"
	"deployops/internal/usecase/health"
)

func TestPlatform(t *testing.T) {
	for exposure, want := range map[string]string{"": "direct", "cloudflare-tunnel": "cloudflare-tunnel", "lan": "lan"} {
		logger := logging.New(io.Discard, slog.LevelDebug, logging.FormatJSON)
		svc := newStubAuth()
		h, err := NewRouter(Dependencies{
			Logger: logger, Probe: probe.NewHandler(health.NewService(time.Second), logger),
			Auth: svc, Exposure: exposure, Now: func() time.Time { return testNow },
		})
		if err != nil {
			t.Fatal(err)
		}
		if rec := send(h, req{method: "GET", path: "/api/v1/platform"}); rec.Code != http.StatusUnauthorized {
			t.Fatalf("anonymous /platform = %d", rec.Code)
		}
		login := send(h, req{method: "POST", path: "/api/v1/auth/login", body: goodLogin})
		rec := send(h, req{method: "GET", path: "/api/v1/platform", cookies: []*http.Cookie{sessionCookie(t, login, CookieConfig{}.Name())}})
		var body platformResponse
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &body) != nil || body.Exposure != want {
			t.Fatalf("/platform = %d %s, want %s", rec.Code, rec.Body.String(), want)
		}
	}
}
