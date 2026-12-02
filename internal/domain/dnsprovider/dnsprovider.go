// Package dnsprovider holds the DNS provider accounts (Cloudflare) used to
// manage records and DNS-01 challenges (ADR-011).
package dnsprovider

import (
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
)

// Kind is a supported provider.
type Kind string

// Cloudflare is the only provider of V1.
const Cloudflare Kind = "cloudflare"

// Status of the stored token.
type Status string

const (
	StatusActive  Status = "active"
	StatusInvalid Status = "invalid"
)

// Provider is a DNS provider account; its token never leaves the store in
// clear text.
type Provider struct {
	ID             uuid.UUID
	Kind           Kind
	Name           string
	Status         Status
	LastError      string
	LastVerifiedAt *time.Time
	CreatedBy      uuid.UUID
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// RecordType is a managed record type.
type RecordType string

const (
	RecordA    RecordType = "A"
	RecordAAAA RecordType = "AAAA"
)

// Record is a record created by DeployOps at a provider (ADR-011): only
// those are ever updated or deleted.
type Record struct {
	ID               uuid.UUID
	DomainID         uuid.UUID // uuid.Nil once the domain is gone
	ProviderID       uuid.UUID
	ZoneID           string
	ProviderRecordID string
	Type             RecordType
	Name             string
	Content          string
}

// Errors reported by stores and use cases.
var (
	ErrNotFound  = errors.New("dns provider not found")
	ErrNameTaken = errors.New("dns provider name already used")
	ErrInUse     = errors.New("dns provider still used by domains or records")
)

// MaxNameLength bounds display names.
const MaxNameLength = 100

// TokenContext is the encryption context of a provider token (ADR-005).
func TokenContext(id uuid.UUID) string { return "dns_provider:" + id.String() + ":token" }

// ValidateName checks a display name.
func ValidateName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > MaxNameLength {
		return "", apperror.New(apperror.KindValidation, "Fournisseur DNS invalide.",
			apperror.Detail{Field: "name", Message: "Nom requis, 100 caractères au plus."})
	}
	return name, nil
}

// ValidateToken checks the shape of an API token given by a user.
func ValidateToken(token string) (string, error) {
	token = strings.TrimSpace(token)
	if len(token) < 20 || len(token) > 512 || strings.ContainsAny(token, " \t\r\n") {
		return "", apperror.New(apperror.KindValidation, "Fournisseur DNS invalide.",
			apperror.Detail{Field: "token", Message: "Jeton d'API Cloudflare attendu."})
	}
	return token, nil
}

// Errors reported by provider adapters.
var (
	// ErrUnauthorized: the provider rejected the token (revoked, missing
	// permission).
	ErrUnauthorized = errors.New("dns provider rejected the token")
	// ErrZoneNotFound: no zone of the account contains the name.
	ErrZoneNotFound = errors.New("no dns zone contains this name")
)

// ProviderRecord is a record as seen at the provider.
type ProviderRecord struct {
	ID      string
	Type    string
	Name    string
	Content string
	TTL     int
	Proxied bool
	Comment string
}

// ManagedComment marks the records DeployOps creates for a domain.
func ManagedComment(domainID uuid.UUID) string { return "deployops:" + domainID.String() }
