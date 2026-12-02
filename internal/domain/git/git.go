// Package git holds provider-neutral types for Git hosting services
// (GitHub, GitLab) and their connections (ADR-006).
package git

import (
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
)

// ProviderKind identifies a Git hosting service.
type ProviderKind string

const (
	GitHub ProviderKind = "github"
	GitLab ProviderKind = "gitlab"
)

// Valid reports whether k is supported.
func (k ProviderKind) Valid() bool { return k == GitHub || k == GitLab }

// ParseProviderKind validates a provider name.
func ParseProviderKind(s string) (ProviderKind, error) {
	k := ProviderKind(strings.ToLower(strings.TrimSpace(s)))
	if !k.Valid() {
		return "", apperror.New(apperror.KindValidation, "Le fournisseur Git est invalide.",
			apperror.Detail{Field: "provider", Message: "Valeurs possibles : github, gitlab."})
	}
	return k, nil
}

// DefaultAPIURL is the public API endpoint of each provider.
func (k ProviderKind) DefaultAPIURL() string {
	switch k {
	case GitHub:
		return "https://api.github.com"
	case GitLab:
		return "https://gitlab.com/api/v4"
	}
	return ""
}

// NormalizeAPIURL validates the API base URL of a connection. HTTPS is
// required unless allowHTTP is set (tests, lab setups).
func NormalizeAPIURL(raw string, kind ProviderKind, allowHTTP bool) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return kind.DefaultAPIURL(), nil
	}
	invalid := func(msg string) error {
		return apperror.New(apperror.KindValidation, "L'URL de l'API est invalide.",
			apperror.Detail{Field: "api_url", Message: msg})
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return "", invalid("Saisissez une URL absolue, par exemple https://gitlab.example.com/api/v4.")
	}
	if u.Scheme == "http" && !allowHTTP {
		return "", invalid("HTTPS est obligatoire.")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", invalid("L'URL ne doit contenir ni identifiants, ni paramètres, ni fragment.")
	}
	u.Host = strings.ToLower(u.Host)
	return strings.TrimRight(u.String(), "/"), nil
}

// ConnectionStatus is the last known state of a connection.
type ConnectionStatus string

const (
	ConnectionActive  ConnectionStatus = "active"
	ConnectionInvalid ConnectionStatus = "invalid"
)

// ExpiryWarning is how long before expiry a token is reported as expiring.
const ExpiryWarning = 14 * 24 * time.Hour

// Connection is an authenticated link to an account on a provider. The
// token is not part of it: it stays encrypted until a provider client
// needs it.
type Connection struct {
	ID                uuid.UUID
	Provider          ProviderKind
	Name              string
	APIURL            string
	ExternalAccountID string
	AccountLogin      string
	TokenExpiresAt    *time.Time
	Status            ConnectionStatus
	LastVerifiedAt    time.Time
	LastError         string
	CreatedBy         uuid.UUID
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// TokenExpiringAt reports whether the token expires within ExpiryWarning
// of now.
func (c Connection) TokenExpiringAt(now time.Time) bool {
	return c.TokenExpiresAt != nil && c.TokenExpiresAt.Sub(now) < ExpiryWarning
}

// TokenContext is the encryption context of a connection token (ADR-005).
func TokenContext(id uuid.UUID) string { return "git_connection:" + id.String() + ":token" }

// MaxNameLength bounds connection names.
const MaxNameLength = 100

// ValidateName checks a display name.
func ValidateName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > MaxNameLength {
		return "", apperror.New(apperror.KindValidation, "Le nom est invalide.",
			apperror.Detail{Field: "name", Message: "Saisissez un nom de 1 à 100 caractères."})
	}
	return name, nil
}

// Token is a provider access token. It never prints itself.
type Token string

func (Token) String() string   { return "[REDACTED]" }
func (Token) GoString() string { return "[REDACTED]" }
func (t Token) Reveal() string { return string(t) }
func (t Token) IsZero() bool   { return t == "" }

// MaxTokenLength bounds tokens accepted from users.
const MaxTokenLength = 1024

// ParseToken validates a token typed by a user.
func ParseToken(raw string) (Token, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > MaxTokenLength || strings.ContainsAny(raw, " \t\r\n") {
		return "", apperror.New(apperror.KindValidation, "Le token est invalide.",
			apperror.Detail{Field: "token", Message: "Collez le token d'accès tel que fourni par GitHub ou GitLab."})
	}
	return Token(raw), nil
}

// Account is the identity behind a token.
type Account struct {
	ExternalID string
	Login      string
	// TokenExpiresAt is set when the provider announces an expiry.
	TokenExpiresAt *time.Time
}

// Repository is a repository as described by a provider.
type Repository struct {
	ExternalID    string
	FullName      string
	DefaultBranch string
	CloneURL      string
	WebURL        string
	Private       bool
	UpdatedAt     time.Time
}

// Branch is a branch head.
type Branch struct {
	Name      string
	CommitSHA string
	Protected bool
}

// Commit describes one commit.
type Commit struct {
	SHA         string
	Message     string
	AuthorName  string
	CommittedAt time.Time
	WebURL      string
}

// PageRequest asks for one page of a list (pages start at 1).
type PageRequest struct {
	Page    int
	PerPage int
}

// Limits of provider pagination.
const (
	DefaultPerPage = 30
	MaxPerPage     = 100
)

// Normalize applies defaults and bounds.
func (p PageRequest) Normalize() PageRequest {
	if p.Page < 1 {
		p.Page = 1
	}
	if p.PerPage < 1 {
		p.PerPage = DefaultPerPage
	}
	if p.PerPage > MaxPerPage {
		p.PerPage = MaxPerPage
	}
	return p
}

// Page is one page of results; NextPage is 0 on the last page.
type Page[T any] struct {
	Items    []T
	NextPage int
}

// Errors reported by provider clients.
var (
	ErrInvalidCredentials = errors.New("git provider rejected the credentials")
	ErrAccessDenied       = errors.New("git provider token lacks the required permissions")
	ErrNotFound           = errors.New("git provider resource not found")
	ErrRateLimited        = errors.New("git provider rate limit reached")
	ErrUnavailable        = errors.New("git provider unavailable")
)

// Errors reported by connection stores.
var (
	ErrConnectionNotFound = errors.New("git connection not found")
	ErrConnectionExists   = errors.New("git connection already exists for this account")
	ErrConnectionInUse    = errors.New("git connection is used by repositories")
)
