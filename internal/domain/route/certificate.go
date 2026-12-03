package route

import (
	"time"

	"github.com/google/uuid"
)

// CertStatus is the state of the certificate of a domain.
type CertStatus string

const (
	CertPending CertStatus = "pending"
	CertValid   CertStatus = "valid"
	CertFailed  CertStatus = "failed"
)

// Certificate is the ACME certificate of a domain (one per domain). The
// private key is stored encrypted and never leaves the store in clear text,
// except towards the file read by Traefik.
type Certificate struct {
	DomainID uuid.UUID
	Status   CertStatus
	// NotBefore and NotAfter are zero until a certificate was issued.
	NotBefore time.Time
	NotAfter  time.Time
	Issuer    string
	// LastError is a non-sensitive summary of the last failure.
	LastError     string
	Failures      int
	NextAttemptAt time.Time
	UpdatedAt     time.Time
}

// HasUsable reports whether a non-expired certificate exists at now: it
// keeps being served while a renewal fails.
func (c Certificate) HasUsable(now time.Time) bool {
	return !c.NotAfter.IsZero() && now.Before(c.NotAfter)
}

// NeedsIssue reports whether the certificate must be (re)issued at now:
// none usable, or expiring within renewBefore.
func (c Certificate) NeedsIssue(now time.Time, renewBefore time.Duration) bool {
	return !c.HasUsable(now) || !now.Before(c.NotAfter.Add(-renewBefore))
}

// Due reports whether an issuance may be attempted at now (ADR-011:
// back-off after failures).
func (c Certificate) Due(now time.Time) bool {
	return c.NextAttemptAt.IsZero() || !now.Before(c.NextAttemptAt)
}

// RetryDelay is the back-off after the given number of consecutive
// failures: 1 h, 6 h, then 24 h, to respect the CA rate limits.
func RetryDelay(failures int) time.Duration {
	switch {
	case failures <= 1:
		return time.Hour
	case failures == 2:
		return 6 * time.Hour
	default:
		return 24 * time.Hour
	}
}

// CertificateKeyContext is the encryption context of the private key of a
// domain certificate (ADR-005).
func CertificateKeyContext(domainID uuid.UUID) string {
	return "certificate:" + domainID.String() + ":key"
}

// ACMEAccountKeyContext is the encryption context of an ACME account key.
func ACMEAccountKeyContext(id uuid.UUID) string { return "acme_account:" + id.String() + ":key" }

// IssuedCertificate is the material obtained from the CA.
type IssuedCertificate struct {
	ChainPEM  []byte
	KeyPEM    []byte
	NotBefore time.Time
	NotAfter  time.Time
	Issuer    string
}

// StoredCertificate is a usable certificate with its encrypted key, as
// read to write Traefik's files.
type StoredCertificate struct {
	DomainID     uuid.UUID
	ChainPEM     []byte
	EncryptedKey []byte
}

// ACMEAccount is the registration at an ACME directory.
type ACMEAccount struct {
	ID           uuid.UUID
	DirectoryURL string
	Email        string
	EncryptedKey []byte
	URI          string
}

// ExpiringCertificate is a certificate close to (or past) its expiry.
type ExpiringCertificate struct {
	DomainID uuid.UUID
	Hostname string
	NotAfter time.Time
}
