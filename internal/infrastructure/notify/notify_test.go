package notify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/notification"
)

var (
	testNow   = time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	testEvent = notification.Event{
		Type: notification.DeploymentFailed, Title: "Déploiement échoué : api (production)",
		Text: "Le health check a échoué.", Link: "https://deploy.example.com/deployments/1", OccurredAt: testNow,
	}
)

type captured struct {
	path    string
	headers http.Header
	body    []byte
}

func server(t *testing.T, status int, answer string) (*httptest.Server, *captured) {
	t.Helper()
	c := &captured{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.path, c.headers = r.URL.Path, r.Header.Clone()
		c.body, _ = io.ReadAll(r.Body)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(s.Close)
	return s, c
}

func TestGotify(t *testing.T) {
	s, got := server(t, 200, `{"id":1}`)
	d := New(Options{Now: func() time.Time { return testNow }})
	m := notification.Message{Channel: notification.Channel{Kind: notification.Gotify, Settings: notification.Settings{URL: s.URL}}, Secret: "AppToken123", Event: testEvent}
	if err := d.Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	var body struct {
		Title    string
		Message  string
		Priority int
		Extras   map[string]map[string]map[string]string
	}
	if err := json.Unmarshal(got.body, &body); err != nil {
		t.Fatal(err)
	}
	if got.path != "/message" || got.headers.Get("X-Gotify-Key") != "AppToken123" || body.Priority != 8 ||
		body.Title != testEvent.Title || !strings.Contains(body.Message, testEvent.Link) ||
		body.Extras["client::notification"]["click"]["url"] != testEvent.Link {
		t.Fatalf("request %s %v %+v", got.path, got.headers, body)
	}

	s401, _ := server(t, 401, `{"error":"Unauthorized"}`)
	m.Channel.Settings.URL = s401.URL
	err := d.Send(context.Background(), m)
	if !errors.Is(err, notification.ErrRejected) || strings.Contains(err.Error(), "AppToken123") || strings.Contains(err.Error(), "127.0.0.1") {
		t.Fatalf("401: %v", err)
	}
	s503, _ := server(t, 503, "")
	m.Channel.Settings.URL = s503.URL
	if err := d.Send(context.Background(), m); err == nil || errors.Is(err, notification.ErrRejected) {
		t.Fatalf("503 must be retried: %v", err)
	}
	s429, _ := server(t, 429, "")
	m.Channel.Settings.URL = s429.URL
	if err := d.Send(context.Background(), m); err == nil || errors.Is(err, notification.ErrRejected) {
		t.Fatalf("429 must be retried: %v", err)
	}
	s302, _ := server(t, 302, "")
	m.Channel.Settings.URL = s302.URL
	if err := d.Send(context.Background(), m); !errors.Is(err, notification.ErrRejected) {
		t.Fatalf("redirect must not be followed: %v", err)
	}
}

func TestTelegram(t *testing.T) {
	const token = "123456789:AAH-abcdefghijklmnopqrstuvwxyz012345"
	s, got := server(t, 200, `{"ok":true}`)
	d := New(Options{TelegramAPIURL: s.URL + "/"})
	m := notification.Message{Channel: notification.Channel{Kind: notification.Telegram, Settings: notification.Settings{ChatID: "-100123"}}, Secret: token, Event: testEvent}
	if err := d.Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	_ = json.Unmarshal(got.body, &body)
	if got.path != "/bot"+token+"/sendMessage" || body["chat_id"] != "-100123" || !strings.HasPrefix(body["text"].(string), testEvent.Title+"\n\n") {
		t.Fatalf("request %s %v", got.path, body)
	}

	long := m
	long.Event.Text = strings.Repeat("é", 5000)
	if err := d.Send(context.Background(), long); err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal(got.body, &body)
	if n := len([]rune(body["text"].(string))); n != telegramLimit {
		t.Fatalf("text of %d runes", n)
	}

	bad, _ := server(t, 400, `{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`)
	d = New(Options{TelegramAPIURL: bad.URL})
	err := d.Send(context.Background(), m)
	if !errors.Is(err, notification.ErrRejected) || !strings.Contains(err.Error(), "chat not found") || strings.Contains(err.Error(), token) {
		t.Fatalf("400: %v", err)
	}
	// A transport error never shows the URL, hence the token.
	d = New(Options{TelegramAPIURL: "http://127.0.0.1:1"})
	err = d.Send(context.Background(), m)
	if err == nil || strings.Contains(err.Error(), token) || strings.Contains(err.Error(), "127.0.0.1") {
		t.Fatalf("network error: %v", err)
	}
}

func TestWebhook(t *testing.T) {
	s, got := server(t, 204, "")
	d := New(Options{Now: func() time.Time { return testNow }})
	id := uuid.New()
	m := notification.Message{DeliveryID: id, Channel: notification.Channel{Kind: notification.Webhook, Settings: notification.Settings{URL: s.URL + "/hook?team=ops"}}, Secret: "cdcdcdcdcdcdcdcd", Event: testEvent}
	if err := d.Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	ts := got.headers.Get(HeaderTimestamp)
	if ts != "1796292000" || got.headers.Get(HeaderEvent) != "deployment.failed" || got.headers.Get(HeaderDelivery) != id.String() {
		t.Fatalf("headers %v", got.headers)
	}
	if got.headers.Get(HeaderSignature) != Sign("cdcdcdcdcdcdcdcd", ts, got.body) || Sign("other-secret-value", ts, got.body) == Sign("cdcdcdcdcdcdcdcd", ts, got.body) {
		t.Fatal("signature")
	}
	var body WebhookBody
	if err := json.Unmarshal(got.body, &body); err != nil || body.ID != id.String() || body.Event != "deployment.failed" || !body.OccurredAt.Equal(testNow) {
		t.Fatalf("body %+v %v", body, err)
	}
	if strings.Contains(string(got.body), "cdcdcdcdcdcdcdcd") {
		t.Fatal("secret in body")
	}

	// The URL may contain a token: never in errors.
	// Port 1 is closed: a neighbouring port could be another test's server.
	secretURL := "http://127.0.0.1:1/hooks/s3cr3t-path"
	m.Channel.Settings.URL = secretURL
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := d.Send(ctx, m); err == nil || strings.Contains(err.Error(), "s3cr3t") {
		t.Fatalf("error leaks the URL: %v", err)
	}
}
