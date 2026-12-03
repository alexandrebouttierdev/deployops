package httpapi

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/authz"
	"deployops/internal/domain/notification"
	"deployops/internal/usecase/notifications"
)

type stubNotifications struct {
	last notifications.Input
}

func (s *stubNotifications) channel(id uuid.UUID, in notifications.Input) notification.Channel {
	return notification.Channel{
		ID: id, Kind: in.Kind, Name: in.Name, Settings: in.Settings, Events: in.Events, Enabled: true,
		HasSecret: in.Secret != "", CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
}
func (s *stubNotifications) List(context.Context, authz.Principal) ([]notification.Channel, error) {
	return []notification.Channel{s.channel(uuid.New(), notifications.Input{Kind: notification.Gotify, Name: "G", Secret: "x"})}, nil
}
func (s *stubNotifications) Create(_ context.Context, _ authz.Principal, in notifications.Input) (notification.Channel, error) {
	s.last = in
	return s.channel(uuid.New(), in), nil
}
func (s *stubNotifications) Update(_ context.Context, _ authz.Principal, id uuid.UUID, in notifications.Input) (notification.Channel, error) {
	s.last = in
	return s.channel(id, in), nil
}
func (s *stubNotifications) Delete(context.Context, authz.Principal, uuid.UUID) error { return nil }
func (s *stubNotifications) Test(_ context.Context, _ authz.Principal, id uuid.UUID) (notification.Channel, error) {
	now := time.Now()
	return notification.Channel{ID: id, Kind: notification.Webhook, LastStatus: notification.StatusFailed, LastError: "webhook: HTTP 404", LastSentAt: &now}, nil
}
func (s *stubNotifications) Deliveries(context.Context, authz.Principal, uuid.UUID, int) ([]notification.Delivery, error) {
	return []notification.Delivery{{ID: uuid.New(), Event: notification.Event{Type: notification.TaskFailed, Title: "t"}, Status: notification.DeliverySent}}, nil
}
func (s *stubNotifications) EmailEnabled() bool { return true }

func TestNotificationRoutesNeverReturnSecrets(t *testing.T) {
	stub := &stubNotifications{}
	h, ck := newFeatureRouter(t, Dependencies{Notifications: stub})
	rec := send(h, authed(req{method: "POST", path: "/api/v1/notification-channels",
		body: `{"kind":"webhook","name":"CI","settings":{"url":"https://hooks.example.com"},"events":["deployment.failed"],"secret":"abababababababababab"}`}, ck))
	body := rec.Body.String()
	if rec.Code != http.StatusCreated || strings.Contains(body, "abababab") || !strings.Contains(body, `"has_secret":true`) ||
		stub.last.Secret != "abababababababababab" || stub.last.Settings.URL != "https://hooks.example.com" || stub.last.Enabled != nil {
		t.Fatalf("create = %d %s %+v", rec.Code, body, stub.last)
	}
	id := uuid.New().String()
	rec = send(h, authed(req{method: "PATCH", path: "/api/v1/notification-channels/" + id, body: `{"name":"CI","events":["task.failed"],"enabled":false}`}, ck))
	if rec.Code != http.StatusOK || stub.last.Enabled == nil || *stub.last.Enabled || stub.last.Secret != "" {
		t.Fatalf("update = %d %+v", rec.Code, stub.last)
	}
	rec = send(h, authed(req{method: "GET", path: "/api/v1/notification-channels"}, ck))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"email_enabled":true`) || !strings.Contains(rec.Body.String(), `"deployment.blocked"`) {
		t.Fatalf("list = %d %s", rec.Code, rec.Body.String())
	}
	rec = send(h, authed(req{method: "POST", path: "/api/v1/notification-channels/" + id + "/test"}, ck))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"last_status":"failed"`) {
		t.Fatalf("test = %d %s", rec.Code, rec.Body.String())
	}
	rec = send(h, authed(req{method: "GET", path: "/api/v1/notification-channels/" + id + "/deliveries?limit=5"}, ck))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"event":"task.failed"`) {
		t.Fatalf("deliveries = %d %s", rec.Code, rec.Body.String())
	}
	if rec := send(h, authed(req{method: "GET", path: "/api/v1/notification-channels/" + id + "/deliveries?limit=500"}, ck)); rec.Code == http.StatusOK {
		t.Fatal("limit not validated")
	}
	if rec := send(h, authed(req{method: "DELETE", path: "/api/v1/notification-channels/" + id}, ck)); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d", rec.Code)
	}
	if rec := send(h, req{method: "GET", path: "/api/v1/notification-channels"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous = %d", rec.Code)
	}
}
