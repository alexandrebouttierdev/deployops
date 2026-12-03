// Package notification holds notification channels, events and
// deliveries (specification §16, ADR-013).
package notification

import (
	"errors"
	"fmt"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
)

// Kind is a notification channel type.
type Kind string

const (
	Gotify   Kind = "gotify"
	Telegram Kind = "telegram"
	Email    Kind = "email"
	Webhook  Kind = "webhook"
)

// Kinds lists the supported channel types.
var Kinds = []Kind{Gotify, Telegram, Email, Webhook}

// EventType is a notified event.
type EventType string

const (
	DeploymentSucceeded EventType = "deployment.succeeded"
	DeploymentFailed    EventType = "deployment.failed"
	DeploymentBlocked   EventType = "deployment.blocked"
	CertificateExpiring EventType = "certificate.expiring"
	CertificateFailed   EventType = "certificate.failed"
	TaskFailed          EventType = "task.failed"
	// Test is only sent by the "send a test" action.
	Test EventType = "test"
)

// EventTypes lists the events a channel can subscribe to.
var EventTypes = []EventType{DeploymentSucceeded, DeploymentFailed, DeploymentBlocked, CertificateExpiring, CertificateFailed, TaskFailed}

// Settings is the readable configuration of a channel.
type Settings struct {
	// URL of the Gotify server or of the webhook.
	URL string
	// ChatID is the Telegram conversation.
	ChatID string
	// Recipients of an email channel.
	Recipients []string
}

// Status of the last sending of a channel.
type Status string

const (
	StatusNever  Status = ""
	StatusOK     Status = "ok"
	StatusFailed Status = "failed"
)

// Channel is a destination of notifications. Its secret (token, signing
// key) is stored encrypted and never leaves the store in clear text.
type Channel struct {
	ID         uuid.UUID
	Kind       Kind
	Name       string
	Settings   Settings
	Events     []EventType
	Enabled    bool
	HasSecret  bool
	LastStatus Status
	LastError  string
	LastSentAt *time.Time
	CreatedBy  uuid.UUID
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// Subscribed reports whether c receives events of type t.
func (c Channel) Subscribed(t EventType) bool { return c.Enabled && slices.Contains(c.Events, t) }

// Event is something to notify. It never contains a secret.
type Event struct {
	Type  EventType
	Title string
	Text  string
	// Link points to the relevant page of DeployOps, if known.
	Link string
	// DedupKey makes publishing idempotent per channel (e.g. one expiry
	// warning per domain and day).
	DedupKey   string
	OccurredAt time.Time
}

// DeliveryStatus is the state of one sending.
type DeliveryStatus string

const (
	DeliveryPending DeliveryStatus = "pending"
	DeliverySent    DeliveryStatus = "sent"
	DeliveryFailed  DeliveryStatus = "failed"
	DeliverySkipped DeliveryStatus = "skipped"
)

// Delivery is one event sent to one channel.
type Delivery struct {
	ID        uuid.UUID
	ChannelID uuid.UUID
	Event     Event
	Status    DeliveryStatus
	Attempts  int
	LastError string
	CreatedAt time.Time
	SentAt    *time.Time
}

// Errors reported by stores.
var (
	ErrNotFound  = errors.New("notification channel not found")
	ErrNameTaken = errors.New("notification channel name already used")
)

// ErrRejected marks a definitive refusal by the destination (bad token,
// unknown conversation, invalid address): retrying will not help.
var ErrRejected = errors.New("notification rejected")

// Message is an event ready to be sent on a channel.
type Message struct {
	DeliveryID uuid.UUID
	Channel    Channel
	// Secret is the clear channel secret: never logged nor returned.
	Secret string
	Event  Event
}

// SecretContext is the encryption context of a channel secret (ADR-005).
func SecretContext(id uuid.UUID) string { return "notification_channel:" + id.String() + ":secret" }

var (
	chatIDPattern   = regexp.MustCompile(`^(-?[0-9]{1,20}|@[A-Za-z0-9_]{5,32})$`)
	botTokenPattern = regexp.MustCompile(`^[0-9]{3,20}:[A-Za-z0-9_-]{30,64}$`)
)

// MaxRecipients bounds the recipients of an email channel.
const MaxRecipients = 10

// Validate normalizes a channel definition. secret is the clear secret
// given with it (empty: keep the stored one when hasSecret).
func Validate(c Channel, secret string, hasSecret, allowInsecureHTTP bool) (Channel, error) {
	c.Name = strings.TrimSpace(c.Name)
	if c.Name == "" || len([]rune(c.Name)) > 100 {
		return c, invalid("name", "Nom requis, 100 caractères au plus.")
	}
	if !slices.Contains(Kinds, c.Kind) {
		return c, invalid("kind", "Types possibles : gotify, telegram, email, webhook.")
	}
	var events []EventType
	for _, e := range c.Events {
		if !slices.Contains(EventTypes, e) {
			return c, invalid("events", fmt.Sprintf("Événement inconnu : %q.", e))
		}
		if !slices.Contains(events, e) {
			events = append(events, e)
		}
	}
	if len(events) == 0 {
		return c, invalid("events", "Choisissez au moins un événement.")
	}
	slices.SortFunc(events, func(a, b EventType) int { return slices.Index(EventTypes, a) - slices.Index(EventTypes, b) })
	c.Events = events
	secret = strings.TrimSpace(secret)
	needSecret := func(field, message string, ok func(string) bool) error {
		if secret == "" {
			if hasSecret {
				return nil
			}
			return invalid(field, message)
		}
		if !ok(secret) {
			return invalid(field, message)
		}
		return nil
	}

	s := Settings{}
	switch c.Kind {
	case Gotify:
		u, err := checkURL(c.Settings.URL, allowInsecureHTTP)
		if err != nil {
			return c, err
		}
		s.URL = u
		if err := needSecret("secret", "Jeton d'application Gotify requis.", func(v string) bool { return len(v) >= 8 && len(v) <= 128 && !strings.ContainsAny(v, " \t\n") }); err != nil {
			return c, err
		}
	case Telegram:
		chat := strings.TrimSpace(c.Settings.ChatID)
		if !chatIDPattern.MatchString(chat) {
			return c, invalid("settings.chat_id", "Identifiant numérique de conversation ou @nom_du_canal.")
		}
		s.ChatID = chat
		if err := needSecret("secret", "Jeton de bot Telegram attendu (123456:ABC…).", botTokenPattern.MatchString); err != nil {
			return c, err
		}
	case Email:
		for _, r := range c.Settings.Recipients {
			addr, err := mail.ParseAddress(strings.TrimSpace(r))
			if err != nil || strings.ContainsAny(addr.Address, "\r\n") {
				return c, invalid("settings.recipients", fmt.Sprintf("Adresse invalide : %q.", r))
			}
			if !slices.Contains(s.Recipients, strings.ToLower(addr.Address)) {
				s.Recipients = append(s.Recipients, strings.ToLower(addr.Address))
			}
		}
		if len(s.Recipients) == 0 || len(s.Recipients) > MaxRecipients {
			return c, invalid("settings.recipients", "Entre 1 et 10 destinataires.")
		}
		if secret != "" {
			return c, invalid("secret", "Un canal e-mail n'a pas de secret (serveur SMTP global).")
		}
	case Webhook:
		u, err := checkURL(c.Settings.URL, allowInsecureHTTP)
		if err != nil {
			return c, err
		}
		s.URL = u
		if err := needSecret("secret", "Secret de signature de 16 caractères au moins.", func(v string) bool { return len(v) >= 16 && len(v) <= 256 }); err != nil {
			return c, err
		}
	}
	c.Settings = s
	return c, nil
}

func checkURL(raw string, allowInsecure bool) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || (u.Scheme != "https" && !(allowInsecure && u.Scheme == "http")) {
		return "", invalid("settings.url", "URL HTTPS attendue, sans identifiants.")
	}
	return strings.TrimSuffix(u.String(), "/"), nil
}

func invalid(field, message string) error {
	return apperror.New(apperror.KindValidation, "Canal de notification invalide.", apperror.Detail{Field: field, Message: message})
}
