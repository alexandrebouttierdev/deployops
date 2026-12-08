// Package application holds deployable applications and their logical
// environments (ADR-007).
package application

import (
	"errors"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
)

// Environment is a logical deployment environment.
type Environment string

const (
	Development Environment = "development"
	Staging     Environment = "staging"
	Production  Environment = "production"
)

// Environments lists every environment, in promotion order.
var Environments = []Environment{Development, Staging, Production}

// Valid reports whether e is a known environment.
func (e Environment) Valid() bool {
	return e == Development || e == Staging || e == Production
}

// ParseEnvironment validates an environment name.
func ParseEnvironment(s string) (Environment, error) {
	e := Environment(strings.ToLower(strings.TrimSpace(s)))
	if !e.Valid() {
		return "", invalid("environment", "Valeurs possibles : development, staging, production.")
	}
	return e, nil
}

// Application is a deployable application.
type Application struct {
	ID              uuid.UUID
	Slug            string
	Name            string
	Description     string
	RepositoryID    uuid.UUID
	Repository      Repository
	BuildContext    string
	DockerfilePath  string
	ContainerPort   int
	HealthCheckPath string
	Environments    []EnvironmentConfig
	CreatedBy       uuid.UUID
	CreatedAt       time.Time
	UpdatedAt       time.Time
	// RetiringAt is set while routes and containers are still being stopped.
	// The slug stays reserved until that finishes.
	RetiringAt *time.Time
}

// Retirement is a durable request to stop one Compose project. The slug is
// released only after the request is finished.
type Retirement struct {
	ID            uuid.UUID
	ApplicationID uuid.UUID
	Environment   Environment
	Slug          string
	Project       string
	CreatedAt     time.Time
}

// Repository summarizes the Git repository of an application.
type Repository struct {
	GitConnectionID uuid.UUID
	ExternalID      string
	FullName        string
	DefaultBranch   string
	WebURL          string
	// CloneURL is the HTTPS URL used by builds (never shown with credentials).
	CloneURL string
}

// EnvironmentConfig is the configuration of one environment.
type EnvironmentConfig struct {
	Environment Environment
	Branch      string
	AutoDeploy  bool
	UpdatedAt   time.Time
}

// ComposeProject is the deterministic Compose project (and network) name.
func ComposeProject(slug string, env Environment) string {
	return "dop-" + slug + "-" + string(env)
}

// Errors reported by application stores.
var (
	ErrNotFound            = errors.New("application not found")
	ErrSlugTaken           = errors.New("application slug already used")
	ErrLastEnvironment     = errors.New("an application keeps at least one environment")
	ErrEnvironmentNotFound = errors.New("application environment not found")
)

// Limits.
const (
	MaxNameLength        = 100
	MaxDescriptionLength = 500
	MaxPathLength        = 255
	MaxBranchLength      = 255
)

var slugPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,38}[a-z0-9]$`)

// ValidateSlug checks a slug given by a user.
func ValidateSlug(slug string) (string, error) {
	slug = strings.TrimSpace(slug)
	if !slugPattern.MatchString(slug) || strings.Contains(slug, "--") {
		return "", invalid("slug", "3 à 40 caractères : lettres minuscules, chiffres et tirets, commençant par une lettre.")
	}
	return slug, nil
}

// SlugFromName derives a slug from a display name ("Mon API v2" →
// "mon-api-v2"). The result may still be invalid (e.g. too short).
func SlugFromName(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range transliterate.Replace(strings.ToLower(name)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			dash = false
		default:
			if b.Len() > 0 && !dash {
				b.WriteByte('-')
				dash = true
			}
		}
	}
	s := strings.Trim(b.String(), "-")
	if len(s) > 40 {
		s = strings.TrimRight(s[:40], "-")
	}
	if s != "" && (s[0] < 'a' || s[0] > 'z') {
		s = "app-" + s
		if len(s) > 40 {
			s = strings.TrimRight(s[:40], "-")
		}
	}
	return s
}

// transliterate maps common accented Latin letters to ASCII.
var transliterate = strings.NewReplacer(
	"à", "a", "â", "a", "ä", "a", "á", "a", "ã", "a", "å", "a", "æ", "ae",
	"ç", "c", "é", "e", "è", "e", "ê", "e", "ë", "e",
	"î", "i", "ï", "i", "í", "i", "ì", "i", "ñ", "n",
	"ô", "o", "ö", "o", "ó", "o", "ò", "o", "õ", "o", "ø", "o", "œ", "oe",
	"ù", "u", "û", "u", "ü", "u", "ú", "u", "ý", "y", "ÿ", "y", "ß", "ss",
)

// ValidateName checks a display name.
func ValidateName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > MaxNameLength {
		return "", invalid("name", "Saisissez un nom de 1 à 100 caractères.")
	}
	return name, nil
}

// ValidateDescription checks an optional description.
func ValidateDescription(d string) (string, error) {
	d = strings.TrimSpace(d)
	if len([]rune(d)) > MaxDescriptionLength {
		return "", invalid("description", "500 caractères au plus.")
	}
	return d, nil
}

// CleanRelativePath normalizes a path inside the repository. It rejects
// absolute paths and any path escaping the repository.
func CleanRelativePath(field, p, def string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return def, nil
	}
	if len(p) > MaxPathLength || strings.ContainsAny(p, "\\\x00") || strings.HasPrefix(p, "/") {
		return "", invalid(field, "Chemin relatif au dépôt attendu, par exemple . ou services/api.")
	}
	clean := path.Clean(p)
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", invalid(field, "Le chemin ne doit pas sortir du dépôt.")
	}
	return clean, nil
}

// ValidatePort checks the container port.
func ValidatePort(port int) error {
	if port < 1 || port > 65535 {
		return invalid("container_port", "Port entre 1 et 65535.")
	}
	return nil
}

// ValidateHealthCheckPath checks an optional HTTP path.
func ValidateHealthCheckPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", nil
	}
	if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || len(p) > MaxPathLength ||
		strings.ContainsAny(p, " \t\r\n#") {
		return "", invalid("health_check_path", "Chemin HTTP commençant par /, par exemple /health.")
	}
	return p, nil
}

// ValidateBranch checks a branch name (git check-ref-format rules, simplified).
func ValidateBranch(field, b string) (string, error) {
	b = strings.TrimSpace(b)
	bad := b == "" || len(b) > MaxBranchLength || strings.HasPrefix(b, "/") || strings.HasSuffix(b, "/") ||
		strings.HasSuffix(b, ".lock") || strings.HasSuffix(b, ".") || strings.Contains(b, "..") ||
		strings.Contains(b, "//") || strings.Contains(b, "@{") || strings.HasPrefix(b, "-")
	for _, r := range b {
		if r < 0x21 || r == 0x7f || strings.ContainsRune(`~^:?*[\`, r) {
			bad = true
		}
	}
	if bad {
		return "", invalid(field, "Nom de branche invalide.")
	}
	return b, nil
}

func invalid(field, msg string) error {
	return apperror.New(apperror.KindValidation, "La requête est invalide.", apperror.Detail{Field: field, Message: msg})
}

// Filter selects applications in a list.
type Filter struct {
	// Search matches a substring of the name or the slug, ignoring case.
	Search  string
	Page    int
	PerPage int
}

// Page sizes of application lists.
const (
	DefaultPerPage = 20
	MaxPerPage     = 100
)

// Normalize applies defaults and bounds.
func (f Filter) Normalize() Filter {
	f.Search = strings.TrimSpace(f.Search)
	if len(f.Search) > 100 {
		f.Search = f.Search[:100]
	}
	if f.Page < 1 {
		f.Page = 1
	}
	if f.PerPage < 1 {
		f.PerPage = DefaultPerPage
	}
	if f.PerPage > MaxPerPage {
		f.PerPage = MaxPerPage
	}
	return f
}

// List is one page of applications.
type List struct {
	Items []Application
	Total int
}
