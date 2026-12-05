// Package route holds the custom domains of application environments, their
// DNS state and their certificates (ADR-011).
package route

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/application"
)

// TLSMode selects how the certificate of a domain is obtained.
type TLSMode string

const (
	TLSNone   TLSMode = "none"
	TLSHTTP01 TLSMode = "http01"
	TLSDNS01  TLSMode = "dns01"
)

// Valid reports whether m is a known mode.
func (m TLSMode) Valid() bool { return m == TLSNone || m == TLSHTTP01 || m == TLSDNS01 }

// DNSStatus is the outcome of the last DNS verification.
type DNSStatus string

const (
	DNSUnknown    DNSStatus = "unknown"
	DNSOK         DNSStatus = "ok"
	DNSMismatch   DNSStatus = "mismatch"
	DNSUnresolved DNSStatus = "unresolved"
	DNSError      DNSStatus = "error"
)

// Domain is a hostname routed to an application environment.
type Domain struct {
	ID                uuid.UUID
	ApplicationID     uuid.UUID
	Environment       application.Environment
	Hostname          string
	TargetPort        int
	TLS               TLSMode
	RedirectHTTPS     bool
	IsPrimary         bool
	RedirectToPrimary bool
	// DNSProviderID is uuid.Nil when no DNS provider is attached.
	DNSProviderID uuid.UUID
	ManageDNS     bool
	// ZoneID is the provider zone of the hostname, once found.
	ZoneID       string
	DNSStatus    DNSStatus
	DNSDetail    string
	DNSCheckedAt *time.Time
	CreatedBy    uuid.UUID
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// Target identifies an application environment, the unit of routing: one
// Traefik file per target (ADR-010).
type Target struct {
	ApplicationID uuid.UUID
	Environment   application.Environment
}

// Errors reported by domain stores and use cases.
var (
	ErrNotFound      = errors.New("domain not found")
	ErrHostnameTaken = errors.New("hostname already used")
	// ErrPrimaryTaken reports a concurrent second primary domain.
	ErrPrimaryTaken = errors.New("environment already has a primary domain")
)

// MaxHostnameLength is the DNS limit, without the trailing dot.
const MaxHostnameLength = 253

var labelPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// IsWildcard reports whether h is a wildcard hostname ("*.example.com").
func IsWildcard(h string) bool { return strings.HasPrefix(h, "*.") }

// WildcardBase returns the name a wildcard covers ("example.com" for
// "*.example.com"), or h itself.
func WildcardBase(h string) string { return strings.TrimPrefix(h, "*.") }

// ValidHostname reports whether h is a normalized hostname, wildcard
// included. It is the single grammar used by every generated route.
func ValidHostname(h string) bool {
	if len(h) == 0 || len(h) > MaxHostnameLength {
		return false
	}
	labels := strings.Split(WildcardBase(h), ".")
	if len(labels) < 2 {
		return false
	}
	for _, l := range labels {
		if !labelPattern.MatchString(l) {
			return false
		}
	}
	// A numeric top-level label would make an IP address (or something a
	// resolver may take for one).
	tld := labels[len(labels)-1]
	if strings.Trim(tld, "0123456789") == "" {
		return false
	}
	return !strings.Contains(WildcardBase(h), "*")
}

// ValidConsoleHost reports whether h can name the DeployOps console on a
// local network (ADR-017): a hostname of ValidHostname (not a wildcard), a
// single label resolved by the local DNS ("deployops"), or an IPv4 address
// ("192.168.1.28").
func ValidConsoleHost(h string) bool {
	if a, err := netip.ParseAddr(h); err == nil {
		return a.Is4() && !a.IsUnspecified() && a.String() == h
	}
	if ValidHostname(h) {
		return !IsWildcard(h)
	}
	return labelPattern.MatchString(h) && strings.Trim(h, "0123456789") != ""
}

// NormalizeHostname validates a hostname typed by a user: case and a
// trailing dot are ignored, Unicode must already be in punycode.
func NormalizeHostname(s string) (string, error) {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), ".")
	for _, r := range h {
		if r > 127 {
			return "", invalid("hostname", "Convertissez le nom internationalisé en punycode (xn--…).")
		}
	}
	if _, err := netip.ParseAddr(strings.Trim(h, "[]")); err == nil {
		return "", invalid("hostname", "Une adresse IP n'est pas un nom de domaine.")
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return "", invalid("hostname", "Les noms localhost ne sont pas routables.")
	}
	if !ValidHostname(h) {
		return "", invalid("hostname",
			"Nom de domaine complet attendu (ex. app.example.com ou *.example.com) : lettres, chiffres et tirets, 253 caractères au plus.")
	}
	return h, nil
}

// ValidatePort checks a target port.
func ValidatePort(p int) error {
	if p < 1 || p > 65535 {
		return invalid("target_port", "Port entre 1 et 65535.")
	}
	return nil
}

// Validate checks the combination of settings of d (its hostname being
// already normalized).
func (d Domain) Validate() error { return d.validate(nil) }

// ValidateExternalHTTPS checks d when HTTPS is terminated before Traefik,
// by Cloudflare Tunnel (ADR-016): DeployOps then serves plain HTTP, needs
// no certificate and must not create records pointing at the server.
func (d Domain) ValidateExternalHTTPS() error { return d.validate(&externalHTTPS) }

// ValidateLAN checks d when DeployOps is only reachable from the local
// network (ADR-017): plain HTTP, no public certificate, names resolved by
// the local DNS, never by a DNS provider.
func (d Domain) ValidateLAN() error { return d.validate(&lanHTTP) }

// httpOnly holds the messages of a mode where Traefik serves plain HTTP
// only (ADR-016, ADR-017).
type httpOnly struct{ tls, dns string }

var (
	externalHTTPS = httpOnly{
		tls: "Derrière Cloudflare Tunnel, HTTPS est assuré par Cloudflare : créez le domaine sans certificat (tls : none).",
		dns: "Derrière Cloudflare Tunnel, le nom est publié par le tunnel : DeployOps ne gère pas ses enregistrements DNS.",
	}
	lanHTTP = httpOnly{
		tls: "En mode réseau local, DeployOps sert les domaines en HTTP, sans certificat public : créez le domaine sans certificat (tls : none).",
		dns: "En mode réseau local, le nom est résolu par le DNS du réseau local : DeployOps ne gère pas ses enregistrements DNS.",
	}
)

func (d Domain) validate(only *httpOnly) error {
	if err := ValidatePort(d.TargetPort); err != nil {
		return err
	}
	if !d.TLS.Valid() {
		return invalid("tls", "Valeurs possibles : none, http01, dns01.")
	}
	if only != nil {
		switch {
		case d.TLS != TLSNone:
			return invalid("tls", only.tls)
		case d.RedirectHTTPS:
			return invalid("redirect_https", only.tls)
		case d.ManageDNS:
			return invalid("manage_dns", only.dns)
		}
	}
	if IsWildcard(d.Hostname) {
		if d.IsPrimary {
			return invalid("is_primary", "Un domaine wildcard ne peut pas être principal.")
		}
		if d.TLS != TLSDNS01 && only == nil {
			return invalid("tls", "Un domaine wildcard exige un certificat par DNS-01.")
		}
	}
	if d.RedirectHTTPS && d.TLS == TLSNone {
		return invalid("redirect_https", "La redirection vers HTTPS exige un certificat.")
	}
	if d.TLS == TLSDNS01 && d.DNSProviderID == uuid.Nil {
		return invalid("dns_provider_id", "Le défi DNS-01 exige un fournisseur DNS.")
	}
	if d.ManageDNS && d.DNSProviderID == uuid.Nil {
		return invalid("dns_provider_id", "La gestion des enregistrements exige un fournisseur DNS.")
	}
	if d.IsPrimary && d.RedirectToPrimary {
		return invalid("redirect_to_primary", "Le domaine principal ne peut pas rediriger vers lui-même.")
	}
	return nil
}

// HasTLS reports whether d is served over HTTPS.
func (d Domain) HasTLS() bool { return d.TLS != TLSNone }

// CheckName is the name resolved to verify the DNS of hostname: a wildcard
// is checked through a fixed label under it.
func CheckName(hostname string) string {
	if IsWildcard(hostname) {
		return "deployops-dns-check." + WildcardBase(hostname)
	}
	return hostname
}

// EvaluateDNS compares resolved addresses with the expected public
// addresses (ADR-011). With no expected address, any resolution is OK.
func EvaluateDNS(found, expected []netip.Addr) (DNSStatus, string) {
	if len(found) == 0 {
		return DNSUnresolved, "Le nom ne résout vers aucune adresse."
	}
	found = slices.Clone(found)
	for i, a := range found {
		found[i] = a.Unmap()
	}
	slices.SortFunc(found, func(a, b netip.Addr) int { return a.Compare(b) })
	found = slices.Compact(found)
	list := make([]string, len(found))
	for i, a := range found {
		list[i] = a.String()
	}
	if len(expected) == 0 {
		return DNSOK, "Résolu vers " + strings.Join(list, ", ") + "."
	}
	var unexpected []string
	for _, a := range found {
		if !slices.ContainsFunc(expected, func(e netip.Addr) bool { return e.Unmap() == a }) {
			unexpected = append(unexpected, a.String())
		}
	}
	if len(unexpected) > 0 {
		return DNSMismatch, fmt.Sprintf("Adresses inattendues : %s (attendu : %s).",
			strings.Join(unexpected, ", "), joinAddrs(expected))
	}
	return DNSOK, "Résolu vers " + strings.Join(list, ", ") + "."
}

func joinAddrs(as []netip.Addr) string {
	s := make([]string, len(as))
	for i, a := range as {
		s[i] = a.String()
	}
	return strings.Join(s, ", ")
}

func invalid(field, message string) error {
	return apperror.New(apperror.KindValidation, "Domaine invalide.", apperror.Detail{Field: field, Message: message})
}
