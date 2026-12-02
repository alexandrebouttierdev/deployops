// Package webhook authenticates and reads Git provider webhook deliveries
// (ADR-006). Everything here is pure: no I/O, only the raw request.
package webhook

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/application"
	"deployops/internal/domain/git"
)

// Headers gives read access to request headers.
type Headers interface {
	Get(key string) string
}

// Errors.
var (
	ErrUnauthenticated = errors.New("webhook signature or token is invalid")
	ErrMissingDelivery = errors.New("webhook delivery identifier is missing")
	ErrMalformed       = errors.New("webhook payload is malformed")
	ErrNotFound        = errors.New("webhook delivery not found")
)

// SecretContext is the encryption context of an application webhook secret.
func SecretContext(appID uuid.UUID) string { return "webhook:" + appID.String() + ":secret" }

// Authenticate checks the delivery against the application secret.
func Authenticate(provider git.ProviderKind, h Headers, body []byte, secret string) error {
	switch provider {
	case git.GitHub:
		sig, ok := strings.CutPrefix(h.Get("X-Hub-Signature-256"), "sha256=")
		got, err := hex.DecodeString(sig)
		if !ok || err != nil || len(got) != sha256.Size {
			return ErrUnauthenticated
		}
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(body)
		if !hmac.Equal(got, mac.Sum(nil)) {
			return ErrUnauthenticated
		}
		return nil
	case git.GitLab:
		token := h.Get("X-Gitlab-Token")
		if token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(secret)) != 1 {
			return ErrUnauthenticated
		}
		return nil
	}
	return ErrUnauthenticated
}

// Event is what DeployOps retains from an authenticated delivery.
type Event struct {
	DeliveryID string
	// Kind is "push" for a branch push; any other value is ignored.
	Kind string
	// RepositoryID is the provider identifier of the repository.
	RepositoryID string
	Branch       string
	CommitSHA    string
	// Deleted is true when the push deletes the branch.
	Deleted bool
	// Tag is true for tag pushes.
	Tag bool
}

// KindPush is the only event kind that can trigger deployments.
const KindPush = "push"

const maxDeliveryIDLength = 200

// Parse reads an authenticated delivery. Unsupported event types are
// returned with their raw type and no other field set.
func Parse(provider git.ProviderKind, h Headers, body []byte) (Event, error) {
	switch provider {
	case git.GitHub:
		return parseGitHub(h, body)
	case git.GitLab:
		return parseGitLab(h, body)
	}
	return Event{}, ErrMalformed
}

func deliveryID(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > maxDeliveryIDLength {
		return "", ErrMissingDelivery
	}
	return raw, nil
}

func parseGitHub(h Headers, body []byte) (Event, error) {
	id, err := deliveryID(h.Get("X-GitHub-Delivery"))
	if err != nil {
		return Event{}, err
	}
	ev := Event{DeliveryID: id, Kind: h.Get("X-GitHub-Event")}
	if ev.Kind != KindPush {
		return ev, nil
	}
	var p struct {
		Ref        string `json:"ref"`
		After      string `json:"after"`
		Deleted    bool   `json:"deleted"`
		Repository struct {
			ID int64 `json:"id"`
		} `json:"repository"`
	}
	if err := json.Unmarshal(body, &p); err != nil || p.Ref == "" || p.Repository.ID == 0 {
		return Event{}, ErrMalformed
	}
	ev.RepositoryID = strconv.FormatInt(p.Repository.ID, 10)
	ev.CommitSHA = p.After
	ev.Deleted = p.Deleted || isZeroSHA(p.After)
	ev.Branch, ev.Tag = splitRef(p.Ref)
	return ev, nil
}

func parseGitLab(h Headers, body []byte) (Event, error) {
	id, err := deliveryID(h.Get("X-Gitlab-Event-UUID"))
	if err != nil {
		return Event{}, err
	}
	ev := Event{DeliveryID: id, Kind: h.Get("X-Gitlab-Event")}
	switch ev.Kind {
	case "Push Hook":
		ev.Kind = KindPush
	case "Tag Push Hook":
		ev.Kind, ev.Tag = KindPush, true
	default:
		return ev, nil
	}
	var p struct {
		Ref       string `json:"ref"`
		After     string `json:"after"`
		ProjectID int64  `json:"project_id"`
		Project   struct {
			ID int64 `json:"id"`
		} `json:"project"`
	}
	if err := json.Unmarshal(body, &p); err != nil || p.Ref == "" {
		return Event{}, ErrMalformed
	}
	project := p.ProjectID
	if project == 0 {
		project = p.Project.ID
	}
	if project == 0 {
		return Event{}, ErrMalformed
	}
	ev.RepositoryID = strconv.FormatInt(project, 10)
	ev.CommitSHA = p.After
	ev.Deleted = isZeroSHA(p.After)
	branch, tag := splitRef(p.Ref)
	ev.Branch, ev.Tag = branch, ev.Tag || tag
	return ev, nil
}

func splitRef(ref string) (branch string, tag bool) {
	if b, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
		return b, false
	}
	if _, ok := strings.CutPrefix(ref, "refs/tags/"); ok {
		return "", true
	}
	return "", false
}

func isZeroSHA(sha string) bool {
	return sha != "" && strings.Trim(sha, "0") == ""
}

// Status of a recorded delivery.
type Status string

const (
	StatusAccepted Status = "accepted"
	StatusIgnored  Status = "ignored"
)

// Delivery is a recorded webhook delivery.
type Delivery struct {
	ID            uuid.UUID
	ApplicationID uuid.UUID
	Provider      git.ProviderKind
	DeliveryID    string
	Event         string
	Ref           string
	CommitSHA     string
	Status        Status
	Reason        string
	// Environments to deploy, for accepted deliveries.
	Environments []string
	ReceivedAt   time.Time
	ProcessedAt  *time.Time
}

// Target is what is needed to receive a webhook for an application.
type Target struct {
	ApplicationID        uuid.UUID
	Provider             git.ProviderKind
	RepositoryExternalID string
	EncryptedSecret      []byte
	SecretUpdatedAt      *time.Time
	Environments         []application.EnvironmentConfig
}
