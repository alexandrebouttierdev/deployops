package httpapi

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/authz"
	"deployops/internal/domain/git"
	"deployops/internal/domain/webhook"
	"deployops/internal/usecase/webhooks"
)

type stubWebhooks struct {
	last webhooks.ReceiveInput
	err  error
}

func (s *stubWebhooks) Receive(_ context.Context, in webhooks.ReceiveInput) (webhooks.Result, error) {
	s.last = in
	return webhooks.Result{Outcome: webhooks.OutcomeAccepted, DeliveryID: uuid.MustParse("00000000-0000-4000-8000-000000000001")}, s.err
}
func (s *stubWebhooks) RotateSecret(context.Context, authz.Principal, uuid.UUID) (webhooks.Secret, error) {
	return webhooks.Secret{Provider: git.GitHub, Value: "fresh-secret"}, nil
}
func (s *stubWebhooks) GetInfo(context.Context, authz.Principal, uuid.UUID) (webhooks.Info, error) {
	return webhooks.Info{Provider: git.GitHub, Configured: true, Deliveries: []webhook.Delivery{{ID: uuid.New(), DeliveryID: "d1", Event: "push", Status: webhook.StatusIgnored}}}, nil
}

type denyAll struct{}

func (denyAll) Allow(string) (bool, time.Duration) { return false, 3 * time.Second }

func TestWebhookReceive(t *testing.T) {
	stub := &stubWebhooks{}
	h, _ := newFeatureRouter(t, Dependencies{Webhooks: stub, PublicURL: "https://deploy.example.com"})
	path := "/api/v1/webhooks/github/" + appID.String()

	// No session, and browser-like cross-site headers do not matter.
	rec := send(h, req{method: "POST", path: path, body: `{"ref":"refs/heads/main"}`,
		header: http.Header{"X-Github-Event": {"push"}, "Sec-Fetch-Site": {"cross-site"}}})
	if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), `"outcome":"accepted"`) {
		t.Fatalf("receive = %d %s", rec.Code, rec.Body.String())
	}
	if stub.last.Provider != "github" || stub.last.ApplicationID != appID || string(stub.last.Body) != `{"ref":"refs/heads/main"}` ||
		stub.last.Headers.Get("X-GitHub-Event") != "push" {
		t.Fatalf("input = %+v", stub.last)
	}

	rec = send(h, req{method: "POST", path: path, body: "payload=x", header: http.Header{"Content-Type": {"application/x-www-form-urlencoded"}}})
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("form encoded = %d", rec.Code)
	}
	rec = send(h, req{method: "POST", path: path, body: `"` + strings.Repeat("a", maxWebhookBody) + `"`})
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized = %d", rec.Code)
	}

	stub.err = apperror.New(apperror.KindUnauthorized, "Signature du webhook invalide.")
	if rec := send(h, req{method: "POST", path: path, body: `{}`}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad signature = %d", rec.Code)
	}
	if rec := send(h, req{method: "POST", path: "/api/v1/webhooks/github/not-a-uuid", body: `{}`}); rec.Code != http.StatusNotFound {
		t.Fatalf("bad id = %d", rec.Code)
	}
}

func TestWebhookRateLimit(t *testing.T) {
	h, _ := newFeatureRouter(t, Dependencies{Webhooks: &stubWebhooks{}, WebhookLimiter: denyAll{}})
	rec := send(h, req{method: "POST", path: "/api/v1/webhooks/github/" + appID.String(), body: `{}`})
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "3" {
		t.Fatalf("throttled = %d %v", rec.Code, rec.Header())
	}
}

func TestWebhookManagement(t *testing.T) {
	h, ck := newFeatureRouter(t, Dependencies{Webhooks: &stubWebhooks{}, PublicURL: "https://deploy.example.com"})
	base := "/api/v1/applications/" + appID.String() + "/webhook"

	if rec := send(h, req{method: "GET", path: base}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous info = %d", rec.Code)
	}
	rec := send(h, authed(req{method: "GET", path: base}, ck))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"url":"https://deploy.example.com/api/v1/webhooks/github/`+appID.String()+`"`) ||
		strings.Contains(rec.Body.String(), "secret\"") && !strings.Contains(rec.Body.String(), "secret_updated_at") {
		t.Fatalf("info = %d %s", rec.Code, rec.Body.String())
	}
	rec = send(h, authed(req{method: "POST", path: base + "/secret"}, ck))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"secret":"fresh-secret"`) {
		t.Fatalf("rotate = %d %s", rec.Code, rec.Body.String())
	}
	// The secret rotation is a state change: the CSRF guard applies.
	rec = send(h, authed(req{method: "POST", path: base + "/secret", header: http.Header{"Sec-Fetch-Site": {"cross-site"}}}, ck))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-site rotation = %d", rec.Code)
	}
}
