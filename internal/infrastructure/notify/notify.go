// Package notify sends notifications to Gotify, Telegram, SMTP servers
// and HTTP webhooks (ADR-013). Errors never contain a secret nor a
// destination URL (a webhook URL may embed a token).
package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"deployops/internal/domain/notification"
)

// SMTPOptions configures the server of email channels.
type SMTPOptions struct {
	Host     string
	Port     int
	Username string
	Password string
	From     string
	// TLS is "starttls", "tls" or "none".
	TLS string
	// RootCAs overrides the system roots (tests).
	RootCAs *x509.CertPool
}

// Options configures the dispatcher.
type Options struct {
	// TelegramAPIURL defaults to https://api.telegram.org.
	TelegramAPIURL string
	SMTP           SMTPOptions
	// Client is the HTTP client; the default one does not follow
	// redirects and times out after 15 seconds.
	Client *http.Client
	Now    func() time.Time
}

// Dispatcher sends a message on its channel.
type Dispatcher struct {
	opts Options
}

// New returns a dispatcher.
func New(opts Options) *Dispatcher {
	if opts.TelegramAPIURL == "" {
		opts.TelegramAPIURL = "https://api.telegram.org"
	}
	opts.TelegramAPIURL = strings.TrimSuffix(opts.TelegramAPIURL, "/")
	if opts.Client == nil {
		opts.Client = &http.Client{
			Timeout: 15 * time.Second,
			// A redirection could lead to plain HTTP or another host.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Dispatcher{opts: opts}
}

// EmailConfigured reports whether email channels can be used.
func (d *Dispatcher) EmailConfigured() bool { return d.opts.SMTP.Host != "" }

// Send delivers m. Errors wrapping notification.ErrRejected are definitive.
func (d *Dispatcher) Send(ctx context.Context, m notification.Message) error {
	switch m.Channel.Kind {
	case notification.Gotify:
		return d.gotify(ctx, m)
	case notification.Telegram:
		return d.telegram(ctx, m)
	case notification.Email:
		return d.email(ctx, m)
	case notification.Webhook:
		return d.webhook(ctx, m)
	}
	return fmt.Errorf("%w: unknown channel type %q", notification.ErrRejected, m.Channel.Kind)
}

func failure(e notification.EventType) bool {
	switch e {
	case notification.DeploymentFailed, notification.DeploymentBlocked, notification.CertificateFailed, notification.TaskFailed:
		return true
	}
	return false
}

func (d *Dispatcher) gotify(ctx context.Context, m notification.Message) error {
	priority := 5
	if failure(m.Event.Type) {
		priority = 8
	}
	body := map[string]any{"title": m.Event.Title, "message": plainText(m.Event), "priority": priority}
	if m.Event.Link != "" {
		body["extras"] = map[string]any{"client::notification": map[string]any{"click": map[string]string{"url": m.Event.Link}}}
	}
	_, err := d.post(ctx, "gotify", m.Channel.Settings.URL+"/message", body, map[string]string{"X-Gotify-Key": m.Secret})
	return err
}

// telegramLimit is the maximum length of a Telegram message.
const telegramLimit = 4096

func (d *Dispatcher) telegram(ctx context.Context, m notification.Message) error {
	text := m.Event.Title + "\n\n" + plainText(m.Event)
	if r := []rune(text); len(r) > telegramLimit {
		text = string(r[:telegramLimit-1]) + "…"
	}
	body := map[string]any{"chat_id": m.Channel.Settings.ChatID, "text": text, "disable_web_page_preview": true}
	// The token is part of the URL: post never reports the URL.
	_, err := d.post(ctx, "telegram", d.opts.TelegramAPIURL+"/bot"+m.Secret+"/sendMessage", body, nil)
	if err != nil {
		var re *responseError
		if errors.As(err, &re) {
			var answer struct {
				Description string `json:"description"`
			}
			if json.Unmarshal(re.body, &answer) == nil && answer.Description != "" {
				return re.withDetail(strings.ReplaceAll(answer.Description, m.Secret, "***"))
			}
		}
		return err
	}
	return nil
}

// Webhook headers (ADR-013).
const (
	HeaderEvent     = "X-DeployOps-Event"
	HeaderDelivery  = "X-DeployOps-Delivery"
	HeaderTimestamp = "X-DeployOps-Timestamp"
	HeaderSignature = "X-DeployOps-Signature"
)

// WebhookBody is the JSON document posted to webhooks.
type WebhookBody struct {
	ID         string    `json:"id"`
	Event      string    `json:"event"`
	Title      string    `json:"title"`
	Text       string    `json:"text"`
	Link       string    `json:"link,omitempty"`
	OccurredAt time.Time `json:"occurred_at"`
}

// Sign returns the signature header value of a webhook body.
func Sign(secret, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp))
	mac.Write([]byte("."))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func (d *Dispatcher) webhook(ctx context.Context, m notification.Message) error {
	body, err := json.Marshal(WebhookBody{
		ID: m.DeliveryID.String(), Event: string(m.Event.Type), Title: m.Event.Title, Text: m.Event.Text,
		Link: m.Event.Link, OccurredAt: m.Event.OccurredAt.UTC(),
	})
	if err != nil {
		return err
	}
	ts := strconv.FormatInt(d.opts.Now().Unix(), 10)
	_, err = d.postRaw(ctx, "webhook", m.Channel.Settings.URL, body, map[string]string{
		HeaderEvent: string(m.Event.Type), HeaderDelivery: m.DeliveryID.String(), HeaderTimestamp: ts,
		HeaderSignature: Sign(m.Secret, ts, body),
	})
	return err
}

func plainText(e notification.Event) string {
	if e.Link == "" {
		return e.Text
	}
	return e.Text + "\n" + e.Link
}

// responseError is an unexpected HTTP status.
type responseError struct {
	service string
	status  int
	detail  string
	body    []byte
}

func (e *responseError) Error() string {
	msg := fmt.Sprintf("%s: HTTP %d", e.service, e.status)
	if e.detail != "" {
		msg += ": " + e.detail
	}
	return msg
}

func (e *responseError) withDetail(detail string) error {
	if len(detail) > 200 {
		detail = detail[:200]
	}
	cp := *e
	cp.detail = detail
	return &cp
}

// Unwrap makes definitive statuses match notification.ErrRejected: other
// 4xx statuses except timeouts and rate limiting, and redirections.
func (e *responseError) Unwrap() error {
	switch {
	case e.status == http.StatusRequestTimeout, e.status == http.StatusTooEarly, e.status == http.StatusTooManyRequests:
		return nil
	case e.status >= 300 && e.status < 500:
		return notification.ErrRejected
	}
	return nil
}

func (d *Dispatcher) post(ctx context.Context, service, url string, body any, headers map[string]string) ([]byte, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return d.postRaw(ctx, service, url, raw, headers)
}

func (d *Dispatcher) postRaw(ctx context.Context, service, url string, body []byte, headers map[string]string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%w: %s: invalid destination", notification.ErrRejected, service)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "DeployOps-Notifications")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := d.opts.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s: %s", service, networkError(err))
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, &responseError{service: service, status: resp.StatusCode, body: answer}
	}
	return answer, nil
}

// networkError describes a transport error without its URL.
func networkError(err error) string {
	var dnsErr *net.DNSError
	var opErr *net.OpError
	var netErr net.Error
	switch {
	case errors.Is(err, context.Canceled):
		return "envoi annulé"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return "délai dépassé"
	case errors.As(err, &dnsErr):
		return "nom d'hôte introuvable"
	case strings.Contains(err.Error(), "certificate"), strings.Contains(err.Error(), "tls:"):
		return "erreur TLS (certificat refusé)"
	case errors.As(err, &opErr) && opErr.Op == "dial":
		return "connexion impossible"
	}
	return "erreur réseau"
}
