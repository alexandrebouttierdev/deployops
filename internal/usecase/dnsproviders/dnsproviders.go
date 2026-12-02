// Package dnsproviders manages DNS provider accounts (Cloudflare) and the
// records DeployOps maintains with them (specification §14.4, ADR-011):
// encrypted tokens, managed A/AAAA records, orphan cleanup and DNS-01
// challenge records.
package dnsproviders

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/authz"
	"deployops/internal/domain/dnsprovider"
	"deployops/internal/domain/route"
)

// Store persists providers and managed records.
type Store interface {
	CreateProvider(ctx context.Context, p dnsprovider.Provider, encryptedToken []byte) (dnsprovider.Provider, error)
	ListProviders(ctx context.Context) ([]dnsprovider.Provider, error)
	GetProvider(ctx context.Context, id uuid.UUID) (dnsprovider.Provider, []byte, error)
	RenameProvider(ctx context.Context, id uuid.UUID, name string, at time.Time) (dnsprovider.Provider, error)
	ReplaceToken(ctx context.Context, id uuid.UUID, encryptedToken []byte, at time.Time) (dnsprovider.Provider, error)
	RecordVerification(ctx context.Context, id uuid.UUID, status dnsprovider.Status, lastError string, at time.Time) (dnsprovider.Provider, error)
	DeleteProvider(ctx context.Context, id uuid.UUID) error
	CreateRecord(ctx context.Context, rec dnsprovider.Record, at time.Time) (dnsprovider.Record, error)
	ListDomainRecords(ctx context.Context, domainID uuid.UUID) ([]dnsprovider.Record, error)
	ListOrphanRecords(ctx context.Context, limit int) ([]dnsprovider.Record, error)
	UpdateRecordContent(ctx context.Context, id uuid.UUID, content string, at time.Time) error
	DeleteRecord(ctx context.Context, id uuid.UUID) error
}

// Domains reads domains and records their zone and DNS state.
type Domains interface {
	GetDomain(ctx context.Context, id uuid.UUID) (route.Domain, error)
	SetZone(ctx context.Context, id uuid.UUID, zoneID string) error
	RecordDNSCheck(ctx context.Context, id uuid.UUID, status route.DNSStatus, detail string, at time.Time) (route.Domain, error)
}

// API is the provider API (Cloudflare).
type API interface {
	VerifyToken(ctx context.Context, token string) error
	FindZone(ctx context.Context, token, hostname string) (string, error)
	ListRecords(ctx context.Context, token, zoneID, typ, name string) ([]dnsprovider.ProviderRecord, error)
	CreateRecord(ctx context.Context, token, zoneID string, r dnsprovider.ProviderRecord) (dnsprovider.ProviderRecord, error)
	UpdateRecord(ctx context.Context, token, zoneID string, r dnsprovider.ProviderRecord) (dnsprovider.ProviderRecord, error)
	DeleteRecord(ctx context.Context, token, zoneID, id string) error
}

// Cipher encrypts tokens at rest (ADR-005).
type Cipher interface {
	Encrypt(plaintext []byte, context string) ([]byte, error)
	Decrypt(ciphertext []byte, context string) ([]byte, error)
}

// Service is the DNS provider use case.
type Service struct {
	store   Store
	domains Domains
	api     API
	cipher  Cipher
	addrs   []netip.Addr
	logger  *slog.Logger
	now     func() time.Time
	// mu serializes record changes: two syncs of one domain must not both
	// create its records.
	mu sync.Mutex
}

// NewService assembles the use case. addrs are the public addresses
// managed records point to.
func NewService(store Store, domains Domains, api API, cipher Cipher, addrs []netip.Addr, logger *slog.Logger, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Service{store: store, domains: domains, api: api, cipher: cipher, addrs: addrs, logger: logger, now: now}
}

var errNotFound = apperror.New(apperror.KindNotFound, "Fournisseur DNS introuvable.")

// List returns the providers (developers choose one for their domains).
func (s *Service) List(ctx context.Context, p authz.Principal) ([]dnsprovider.Provider, error) {
	if err := authz.Require(p, authz.DomainsWrite); err != nil {
		return nil, err
	}
	return s.store.ListProviders(ctx)
}

// Create verifies and stores a Cloudflare token.
func (s *Service) Create(ctx context.Context, p authz.Principal, name, token string) (dnsprovider.Provider, error) {
	if err := authz.Require(p, authz.SettingsManage); err != nil {
		return dnsprovider.Provider{}, err
	}
	name, err := dnsprovider.ValidateName(name)
	if err != nil {
		return dnsprovider.Provider{}, err
	}
	if token, err = dnsprovider.ValidateToken(token); err != nil {
		return dnsprovider.Provider{}, err
	}
	if err := s.verify(ctx, token); err != nil {
		return dnsprovider.Provider{}, err
	}
	now := s.now()
	prov := dnsprovider.Provider{ID: uuid.New(), Kind: dnsprovider.Cloudflare, Name: name, CreatedBy: p.UserID, CreatedAt: now}
	enc, err := s.cipher.Encrypt([]byte(token), dnsprovider.TokenContext(prov.ID))
	if err != nil {
		return dnsprovider.Provider{}, err
	}
	created, err := s.store.CreateProvider(ctx, prov, enc)
	if errors.Is(err, dnsprovider.ErrNameTaken) {
		return dnsprovider.Provider{}, apperror.New(apperror.KindConflict, "Un fournisseur DNS porte déjà ce nom.")
	}
	return created, err
}

// Update renames a provider and, when token is not empty, replaces its
// token after verification.
func (s *Service) Update(ctx context.Context, p authz.Principal, id uuid.UUID, name, token string) (dnsprovider.Provider, error) {
	if err := authz.Require(p, authz.SettingsManage); err != nil {
		return dnsprovider.Provider{}, err
	}
	cur, _, err := s.store.GetProvider(ctx, id)
	if errors.Is(err, dnsprovider.ErrNotFound) {
		return cur, errNotFound
	}
	if err != nil {
		return cur, err
	}
	if name != "" && name != cur.Name {
		if name, err = dnsprovider.ValidateName(name); err != nil {
			return cur, err
		}
		if cur, err = s.store.RenameProvider(ctx, id, name, s.now()); err != nil {
			if errors.Is(err, dnsprovider.ErrNameTaken) {
				return cur, apperror.New(apperror.KindConflict, "Un fournisseur DNS porte déjà ce nom.")
			}
			return cur, err
		}
	}
	if token != "" {
		if token, err = dnsprovider.ValidateToken(token); err != nil {
			return cur, err
		}
		if err := s.verify(ctx, token); err != nil {
			return cur, err
		}
		enc, err := s.cipher.Encrypt([]byte(token), dnsprovider.TokenContext(id))
		if err != nil {
			return cur, err
		}
		return s.store.ReplaceToken(ctx, id, enc, s.now())
	}
	return cur, nil
}

// Verify checks the stored token again and records the outcome.
func (s *Service) Verify(ctx context.Context, p authz.Principal, id uuid.UUID) (dnsprovider.Provider, error) {
	if err := authz.Require(p, authz.SettingsManage); err != nil {
		return dnsprovider.Provider{}, err
	}
	_, token, err := s.token(ctx, id)
	if err != nil {
		return dnsprovider.Provider{}, err
	}
	status, msg := dnsprovider.StatusActive, ""
	if err := s.api.VerifyToken(ctx, token); err != nil {
		if !errors.Is(err, dnsprovider.ErrUnauthorized) {
			return dnsprovider.Provider{}, apperror.Wrap(apperror.KindUnavailable, "Cloudflare ne répond pas, réessayez.", err)
		}
		status, msg = dnsprovider.StatusInvalid, "Jeton refusé par Cloudflare (révoqué ou permissions insuffisantes)."
	}
	return s.store.RecordVerification(ctx, id, status, msg, s.now())
}

// Delete removes a provider no domain uses anymore.
func (s *Service) Delete(ctx context.Context, p authz.Principal, id uuid.UUID) error {
	if err := authz.Require(p, authz.SettingsManage); err != nil {
		return err
	}
	switch err := s.store.DeleteProvider(ctx, id); {
	case errors.Is(err, dnsprovider.ErrNotFound):
		return errNotFound
	case errors.Is(err, dnsprovider.ErrInUse):
		return apperror.New(apperror.KindConflict,
			"Ce fournisseur est encore utilisé par des domaines ou des enregistrements en cours de suppression.")
	default:
		return err
	}
}

func (s *Service) verify(ctx context.Context, token string) error {
	if err := s.api.VerifyToken(ctx, token); err != nil {
		if errors.Is(err, dnsprovider.ErrUnauthorized) {
			return apperror.New(apperror.KindValidation, "Fournisseur DNS invalide.", apperror.Detail{
				Field: "token", Message: "Jeton refusé par Cloudflare (révoqué ou permissions insuffisantes).",
			})
		}
		return apperror.Wrap(apperror.KindUnavailable, "Cloudflare ne répond pas, réessayez.", err)
	}
	return nil
}

// token returns a provider and its decrypted token.
func (s *Service) token(ctx context.Context, id uuid.UUID) (dnsprovider.Provider, string, error) {
	prov, enc, err := s.store.GetProvider(ctx, id)
	if errors.Is(err, dnsprovider.ErrNotFound) {
		return prov, "", errNotFound
	}
	if err != nil {
		return prov, "", err
	}
	plain, err := s.cipher.Decrypt(enc, dnsprovider.TokenContext(id))
	if err != nil {
		return prov, "", fmt.Errorf("decrypt dns provider token: %w", err)
	}
	return prov, string(plain), nil
}

// ErrPermanent marks failures a retry cannot fix (conflict, rejected
// token): the task must not be retried.
var ErrPermanent = errors.New("permanent dns failure")

// SyncRecords makes the managed records of a domain match its settings
// (ADR-011). Problems are also recorded on the domain DNS state.
func (s *Service) SyncRecords(ctx context.Context, domainID uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.domains.GetDomain(ctx, domainID)
	if errors.Is(err, route.ErrNotFound) {
		return nil // its records are orphans: cleanup deletes them
	}
	if err != nil {
		return err
	}
	managed, err := s.store.ListDomainRecords(ctx, d.ID)
	if err != nil {
		return err
	}
	type key struct{ typ, content string }
	desired := map[key]bool{}
	if d.ManageDNS && d.DNSProviderID != uuid.Nil {
		for _, a := range s.addrs {
			typ := string(dnsprovider.RecordA)
			if a.Is6() {
				typ = string(dnsprovider.RecordAAAA)
			}
			desired[key{typ, a.String()}] = true
		}
	}

	// Records no longer wanted (setting off, other provider or address).
	var keep []dnsprovider.Record
	for _, r := range managed {
		if desired[key{string(r.Type), r.Content}] && r.ProviderID == d.DNSProviderID && r.Name == d.Hostname {
			keep = append(keep, r)
			delete(desired, key{string(r.Type), r.Content})
			continue
		}
		if err := s.deleteManaged(ctx, r); err != nil {
			return err
		}
	}
	if len(desired) == 0 {
		if d.ManageDNS && len(s.addrs) == 0 {
			return s.fail(ctx, d, "Adresses publiques non configurées (DEPLOYOPS_PUBLIC_IPV4 / IPV6) : aucun enregistrement créé.", nil)
		}
		return nil
	}

	_, token, err := s.token(ctx, d.DNSProviderID)
	if err != nil {
		return err
	}
	zone := d.ZoneID
	if zone == "" {
		if zone, err = s.api.FindZone(ctx, token, d.Hostname); err != nil {
			return s.fail(ctx, d, "", err)
		}
		if err := s.domains.SetZone(ctx, d.ID, zone); err != nil {
			return err
		}
	}
	comment := dnsprovider.ManagedComment(d.ID)
	wanted := make([]key, 0, len(desired))
	for k := range desired {
		wanted = append(wanted, k)
	}
	slices.SortFunc(wanted, func(a, b key) int { return strings.Compare(a.typ+" "+a.content, b.typ+" "+b.content) })
	for _, k := range wanted {
		existing, err := s.api.ListRecords(ctx, token, zone, k.typ, d.Hostname)
		if err != nil {
			return s.fail(ctx, d, "", err)
		}
		var adopt *dnsprovider.ProviderRecord
		for i, e := range existing {
			switch {
			case e.Comment == comment && e.Content == k.content:
				adopt = &existing[i] // created by us, not recorded (crash)
			case e.Comment != comment && !s.isManagedElsewhere(e, keep):
				return s.fail(ctx, d, fmt.Sprintf(
					"Un enregistrement %s existe déjà pour %s chez Cloudflare et n'est pas géré par DeployOps : supprimez-le ou désactivez la gestion DNS.",
					k.typ, d.Hostname), ErrPermanent)
			}
		}
		rec := dnsprovider.ProviderRecord{Type: k.typ, Name: d.Hostname, Content: k.content, Comment: comment}
		if adopt == nil {
			created, err := s.api.CreateRecord(ctx, token, zone, rec)
			if err != nil {
				return s.fail(ctx, d, "", err)
			}
			adopt = &created
		}
		if _, err := s.store.CreateRecord(ctx, dnsprovider.Record{
			DomainID: d.ID, ProviderID: d.DNSProviderID, ZoneID: zone, ProviderRecordID: adopt.ID,
			Type: dnsprovider.RecordType(k.typ), Name: d.Hostname, Content: k.content,
		}, s.now()); err != nil {
			return err
		}
	}
	s.logger.Info("dns records synchronized", "domain_id", d.ID, "zone", zone)
	return nil
}

// isManagedElsewhere reports whether a provider record is one of the kept
// managed records (same name, another address of ours).
func (s *Service) isManagedElsewhere(e dnsprovider.ProviderRecord, keep []dnsprovider.Record) bool {
	return slices.ContainsFunc(keep, func(r dnsprovider.Record) bool { return r.ProviderRecordID == e.ID })
}

// fail records a non-sensitive summary on the domain and returns the error.
func (s *Service) fail(ctx context.Context, d route.Domain, msg string, cause error) error {
	if msg == "" {
		switch {
		case errors.Is(cause, dnsprovider.ErrUnauthorized):
			msg = "Cloudflare a refusé le jeton du fournisseur DNS."
			cause = errors.Join(cause, ErrPermanent)
		case errors.Is(cause, dnsprovider.ErrZoneNotFound):
			msg = "Aucune zone Cloudflare accessible ne contient " + d.Hostname + "."
			cause = errors.Join(cause, ErrPermanent)
		default:
			msg = "Cloudflare n'a pas pu être joint : nouvel essai automatique."
		}
	}
	if _, err := s.domains.RecordDNSCheck(ctx, d.ID, route.DNSError, msg, s.now()); err != nil {
		s.logger.Warn("record dns state", "domain_id", d.ID, "error", err)
	}
	if cause == nil {
		return nil
	}
	return fmt.Errorf("dns records of %s: %w", d.Hostname, cause)
}

func (s *Service) deleteManaged(ctx context.Context, r dnsprovider.Record) error {
	_, token, err := s.token(ctx, r.ProviderID)
	if err != nil {
		return err
	}
	if err := s.api.DeleteRecord(ctx, token, r.ZoneID, r.ProviderRecordID); err != nil {
		return fmt.Errorf("delete managed record %s: %w", r.Name, err)
	}
	return s.store.DeleteRecord(ctx, r.ID)
}

// CleanupOrphans deletes, at the provider then in the database, the
// managed records whose domain is gone.
func (s *Service) CleanupOrphans(ctx context.Context) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	orphans, err := s.store.ListOrphanRecords(ctx, 100)
	if err != nil {
		return 0, err
	}
	n := 0
	var errs []error
	for _, r := range orphans {
		if err := s.deleteManaged(ctx, r); err != nil {
			errs = append(errs, err)
			continue
		}
		n++
	}
	return n, errors.Join(errs...)
}

// ChallengeRecord is a DNS-01 TXT record created for an issuance.
type ChallengeRecord struct {
	providerID uuid.UUID
	zoneID     string
	recordID   string
}

// PresentChallenge creates the TXT record of a DNS-01 challenge for the
// domain (name is the full record name, e.g. _acme-challenge.example.com).
func (s *Service) PresentChallenge(ctx context.Context, d route.Domain, name, value string) (ChallengeRecord, error) {
	if d.DNSProviderID == uuid.Nil {
		return ChallengeRecord{}, errors.New("dns-01 requires a dns provider")
	}
	_, token, err := s.token(ctx, d.DNSProviderID)
	if err != nil {
		return ChallengeRecord{}, err
	}
	zone := d.ZoneID
	if zone == "" {
		if zone, err = s.api.FindZone(ctx, token, d.Hostname); err != nil {
			return ChallengeRecord{}, err
		}
		if err := s.domains.SetZone(ctx, d.ID, zone); err != nil {
			return ChallengeRecord{}, err
		}
	}
	rec, err := s.api.CreateRecord(ctx, token, zone, dnsprovider.ProviderRecord{
		Type: "TXT", Name: name, Content: value, TTL: 60, Comment: "deployops-acme:" + d.ID.String(),
	})
	if err != nil {
		return ChallengeRecord{}, err
	}
	return ChallengeRecord{providerID: d.DNSProviderID, zoneID: zone, recordID: rec.ID}, nil
}

// CleanUpChallenge deletes a challenge record.
func (s *Service) CleanUpChallenge(ctx context.Context, c ChallengeRecord) error {
	_, token, err := s.token(ctx, c.providerID)
	if err != nil {
		return err
	}
	return s.api.DeleteRecord(ctx, token, c.zoneID, c.recordID)
}
