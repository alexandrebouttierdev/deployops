// Package certificates obtains and renews the certificates of domains from
// an ACME authority (Let's Encrypt), with HTTP-01 or DNS-01 challenges
// (specification §14.5, ADR-011). Private keys are encrypted at rest.
package certificates

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/notification"
	"deployops/internal/domain/route"
	"deployops/internal/usecase/dnsproviders"
)

// Store persists certificates, the ACME account and HTTP-01 answers.
type Store interface {
	GetDomain(ctx context.Context, id uuid.UUID) (route.Domain, error)
	ListCertificatesToIssue(ctx context.Context, now time.Time, renewBefore time.Duration, limit int) ([]uuid.UUID, error)
	ListExpiringCertificates(ctx context.Context, before time.Time, limit int) ([]route.ExpiringCertificate, error)
	StoreIssuedCertificate(ctx context.Context, domainID uuid.UUID, c route.IssuedCertificate, encryptedKey []byte, at time.Time) error
	RecordCertificateFailure(ctx context.Context, domainID uuid.UUID, lastError string, now time.Time, next func(failures int) time.Time) (int, error)
	GetACMEAccount(ctx context.Context, directoryURL string) (route.ACMEAccount, error)
	CreateACMEAccount(ctx context.Context, a route.ACMEAccount, at time.Time) (route.ACMEAccount, error)
	UpdateACMEAccount(ctx context.Context, id uuid.UUID, uri, email string) error
	PutHTTPChallenge(ctx context.Context, token, keyAuth string, expires time.Time) error
	GetHTTPChallenge(ctx context.Context, token string, now time.Time) (string, error)
	DeleteHTTPChallenge(ctx context.Context, token string) error
	PurgeHTTPChallenges(ctx context.Context, now time.Time) (int64, error)
}

// HTTPSolver answers HTTP-01 challenges.
type HTTPSolver interface {
	Present(ctx context.Context, token, keyAuth string) error
	CleanUp(ctx context.Context, token string) error
}

// DNSSolver answers DNS-01 challenges with a TXT record.
type DNSSolver interface {
	Present(ctx context.Context, fqdn, value string) error
	CleanUp(ctx context.Context, fqdn, value string) error
}

// ObtainRequest describes one issuance.
type ObtainRequest struct {
	// AccountKeyPEM is the PKCS#8 key of the ACME account.
	AccountKeyPEM []byte
	Email         string
	Hostname      string
	// Exactly one solver is set.
	HTTP HTTPSolver
	DNS  DNSSolver
}

// Issuer talks to the ACME authority (lego).
type Issuer interface {
	// Obtain registers the account if needed and issues a certificate. It
	// returns the account URI.
	Obtain(ctx context.Context, req ObtainRequest) (route.IssuedCertificate, string, error)
}

// DNSChallenges creates DNS-01 records with the provider of a domain.
type DNSChallenges interface {
	PresentChallenge(ctx context.Context, d route.Domain, name, value string) (dnsproviders.ChallengeRecord, error)
	CleanUpChallenge(ctx context.Context, c dnsproviders.ChallengeRecord) error
}

// Routing declares a new certificate to Traefik.
type Routing interface {
	SyncEnvironment(ctx context.Context, t route.Target) error
}

// Queue enqueues issuances.
type Queue interface {
	EnqueueCertificate(ctx context.Context, domainID uuid.UUID) error
}

// Notifier publishes notification events (ADR-013).
type Notifier interface {
	Publish(ctx context.Context, e notification.Event)
}

// Cipher encrypts keys at rest (ADR-005).
type Cipher interface {
	Encrypt(plaintext []byte, context string) ([]byte, error)
	Decrypt(ciphertext []byte, context string) ([]byte, error)
}

// Options configures the use case.
type Options struct {
	DirectoryURL string
	Email        string
	RenewBefore  time.Duration
	// HTTP01Enabled is false when Traefik cannot reach the API
	// (DEPLOYOPS_TRAEFIK_ACME_UPSTREAM unset).
	HTTP01Enabled bool
	// Disabled stops every issuance and renewal: DeployOps is only
	// reachable from the local network, no public CA can validate a domain
	// (ADR-017). Certificates already stored are kept, unused.
	Disabled bool
}

// Deps are the collaborators of the use case.
type Deps struct {
	Store   Store
	Issuer  Issuer
	DNS     DNSChallenges
	Routing Routing
	Queue   Queue
	Cipher  Cipher
	// Notifier is optional (Worker only).
	Notifier Notifier
	Logger   *slog.Logger
	Now      func() time.Time
}

// Service is the certificate use case.
type Service struct {
	Deps
	opts Options
	// accountMu serializes the creation of the ACME account.
	accountMu sync.Mutex
}

// NewService assembles the use case.
func NewService(d Deps, o Options) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Logger == nil {
		d.Logger = slog.New(slog.DiscardHandler)
	}
	if o.RenewBefore == 0 {
		o.RenewBefore = 30 * 24 * time.Hour
	}
	return &Service{Deps: d, opts: o}
}

// ChallengeTTL bounds how long an HTTP-01 answer is served.
const ChallengeTTL = time.Hour

// maxErrorLength bounds the error summary stored and shown.
const maxErrorLength = 500

// Issue obtains (or renews) the certificate of a domain. A failure is
// recorded with the next attempt date (ADR-011); the previous certificate
// keeps being served while valid.
func (s *Service) Issue(ctx context.Context, domainID uuid.UUID) error {
	d, err := s.Store.GetDomain(ctx, domainID)
	if errors.Is(err, route.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !d.HasTLS() || s.opts.Disabled {
		return nil
	}
	cert, err := s.obtain(ctx, d)
	now := s.Now()
	if err != nil {
		summary := Summarize(err)
		n, recErr := s.Store.RecordCertificateFailure(ctx, d.ID, summary, now, func(f int) time.Time { return now.Add(route.RetryDelay(f)) })
		s.Logger.Warn("certificate issuance failed", "domain_id", d.ID, "hostname", d.Hostname, "failures", n, "error", summary)
		// At most one notification per domain and day despite retries.
		s.notify(ctx, notification.Event{
			Type:  notification.CertificateFailed,
			Title: "Certificat en échec : " + d.Hostname,
			Text: fmt.Sprintf("L'émission du certificat de %s a échoué (tentative %d) : %s\nLe certificat précédent reste servi tant qu'il est valide.",
				d.Hostname, n, summary),
			Link:     "/applications/" + d.ApplicationID.String(),
			DedupKey: "certificate.failed:" + d.ID.String() + ":" + now.UTC().Format(time.DateOnly),
		})
		return errors.Join(fmt.Errorf("certificate of %s: %w", d.Hostname, err), recErr)
	}
	enc, err := s.Cipher.Encrypt(cert.KeyPEM, route.CertificateKeyContext(d.ID))
	if err != nil {
		return err
	}
	if err := s.Store.StoreIssuedCertificate(ctx, d.ID, cert, enc, now); err != nil {
		return err
	}
	s.Logger.Info("certificate issued", "domain_id", d.ID, "hostname", d.Hostname, "not_after", cert.NotAfter, "issuer", cert.Issuer)
	return s.Routing.SyncEnvironment(ctx, route.Target{ApplicationID: d.ApplicationID, Environment: d.Environment})
}

func (s *Service) obtain(ctx context.Context, d route.Domain) (route.IssuedCertificate, error) {
	acc, key, err := s.account(ctx)
	if err != nil {
		return route.IssuedCertificate{}, err
	}
	req := ObtainRequest{AccountKeyPEM: key, Email: s.opts.Email, Hostname: d.Hostname}
	switch d.TLS {
	case route.TLSHTTP01:
		if !s.opts.HTTP01Enabled {
			return route.IssuedCertificate{}, errors.New("défi HTTP-01 indisponible : DEPLOYOPS_TRAEFIK_ACME_UPSTREAM n'est pas configuré")
		}
		req.HTTP = httpSolver{s: s}
	case route.TLSDNS01:
		req.DNS = &dnsSolver{s: s, domain: d, records: map[string]dnsproviders.ChallengeRecord{}}
	default:
		return route.IssuedCertificate{}, fmt.Errorf("unsupported TLS mode %q", d.TLS)
	}
	cert, uri, err := s.Issuer.Obtain(ctx, req)
	if uri != "" && (uri != acc.URI || acc.Email != s.opts.Email) {
		if err := s.Store.UpdateACMEAccount(ctx, acc.ID, uri, s.opts.Email); err != nil {
			s.Logger.Warn("store acme account uri", "error", err)
		}
	}
	return cert, err
}

// account returns the ACME account of the directory, creating its key on
// first use.
func (s *Service) account(ctx context.Context) (route.ACMEAccount, []byte, error) {
	s.accountMu.Lock()
	defer s.accountMu.Unlock()
	acc, err := s.Store.GetACMEAccount(ctx, s.opts.DirectoryURL)
	if errors.Is(err, route.ErrNotFound) {
		id := uuid.New()
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return acc, nil, err
		}
		der, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			return acc, nil, err
		}
		enc, err := s.Cipher.Encrypt(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), route.ACMEAccountKeyContext(id))
		if err != nil {
			return acc, nil, err
		}
		acc, err = s.Store.CreateACMEAccount(ctx, route.ACMEAccount{
			ID: id, DirectoryURL: s.opts.DirectoryURL, Email: s.opts.Email, EncryptedKey: enc,
		}, s.Now())
		if err != nil {
			return acc, nil, err
		}
	} else if err != nil {
		return acc, nil, err
	}
	key, err := s.Cipher.Decrypt(acc.EncryptedKey, route.ACMEAccountKeyContext(acc.ID))
	if err != nil {
		return acc, nil, fmt.Errorf("decrypt acme account key: %w", err)
	}
	return acc, key, nil
}

// RenewDue enqueues the issuances that are due (missing, expiring or
// failed certificates past their back-off) and purges old HTTP-01 answers.
func (s *Service) RenewDue(ctx context.Context) (int, error) {
	if s.opts.Disabled {
		return 0, nil
	}
	now := s.Now()
	if _, err := s.Store.PurgeHTTPChallenges(ctx, now); err != nil {
		s.Logger.Warn("purge http challenges", "error", err)
	}
	ids, err := s.Store.ListCertificatesToIssue(ctx, now, s.opts.RenewBefore, 50)
	if err != nil {
		return 0, err
	}
	var errs []error
	for _, id := range ids {
		if err := s.Queue.EnqueueCertificate(ctx, id); err != nil {
			errs = append(errs, err)
		}
	}
	s.warnExpiring(ctx, now)
	return len(ids), errors.Join(errs...)
}

// ExpiryWarning is how long before expiry a certificate is notified.
const ExpiryWarning = 14 * 24 * time.Hour

// warnExpiring notifies, once a day per domain, the certificates that
// expire within ExpiryWarning (their renewal keeps failing).
func (s *Service) warnExpiring(ctx context.Context, now time.Time) {
	if s.Notifier == nil {
		return
	}
	certs, err := s.Store.ListExpiringCertificates(ctx, now.Add(ExpiryWarning), 100)
	if err != nil {
		s.Logger.Warn("list expiring certificates", "error", err)
		return
	}
	for _, c := range certs {
		text := fmt.Sprintf("Le certificat de %s expire le %s.", c.Hostname, c.NotAfter.UTC().Format("02/01/2006 15:04 UTC"))
		if !c.NotAfter.After(now) {
			text = fmt.Sprintf("Le certificat de %s a expiré le %s.", c.Hostname, c.NotAfter.UTC().Format("02/01/2006 15:04 UTC"))
		}
		s.notify(ctx, notification.Event{
			Type:     notification.CertificateExpiring,
			Title:    "Certificat bientôt expiré : " + c.Hostname,
			Text:     text + " Son renouvellement automatique n'a pas encore réussi.",
			DedupKey: "certificate.expiring:" + c.DomainID.String() + ":" + now.UTC().Format(time.DateOnly),
		})
	}
}

func (s *Service) notify(ctx context.Context, e notification.Event) {
	if s.Notifier != nil {
		s.Notifier.Publish(ctx, e)
	}
}

var tokenPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{16,255}$`)

// ErrUnknownChallenge reports an unknown or expired HTTP-01 token.
var ErrUnknownChallenge = errors.New("unknown challenge")

// HTTPChallengeAnswer returns the key authorization served at
// /.well-known/acme-challenge/{token}.
func (s *Service) HTTPChallengeAnswer(ctx context.Context, token string) (string, error) {
	if !tokenPattern.MatchString(token) {
		return "", ErrUnknownChallenge
	}
	ka, err := s.Store.GetHTTPChallenge(ctx, token, s.Now())
	if errors.Is(err, route.ErrNotFound) {
		return "", ErrUnknownChallenge
	}
	return ka, err
}

type httpSolver struct{ s *Service }

func (h httpSolver) Present(ctx context.Context, token, keyAuth string) error {
	if !tokenPattern.MatchString(token) {
		return fmt.Errorf("invalid challenge token")
	}
	return h.s.Store.PutHTTPChallenge(ctx, token, keyAuth, h.s.Now().Add(ChallengeTTL))
}

func (h httpSolver) CleanUp(ctx context.Context, token string) error {
	return h.s.Store.DeleteHTTPChallenge(ctx, token)
}

type dnsSolver struct {
	s       *Service
	domain  route.Domain
	mu      sync.Mutex
	records map[string]dnsproviders.ChallengeRecord
}

func (d *dnsSolver) Present(ctx context.Context, fqdn, value string) error {
	rec, err := d.s.DNS.PresentChallenge(ctx, d.domain, strings.TrimSuffix(fqdn, "."), value)
	if err != nil {
		return err
	}
	d.mu.Lock()
	d.records[fqdn+" "+value] = rec
	d.mu.Unlock()
	return nil
}

func (d *dnsSolver) CleanUp(ctx context.Context, fqdn, value string) error {
	d.mu.Lock()
	rec, ok := d.records[fqdn+" "+value]
	delete(d.records, fqdn+" "+value)
	d.mu.Unlock()
	if !ok {
		return nil
	}
	return d.s.DNS.CleanUpChallenge(ctx, rec)
}

// Summarize turns an issuance error into a bounded, single-line summary
// (ACME problem details carry no secret).
func Summarize(err error) string {
	msg := strings.Join(strings.Fields(err.Error()), " ")
	if len(msg) > maxErrorLength {
		msg = strings.ToValidUTF8(msg[:maxErrorLength], "") + "…"
	}
	return msg
}
