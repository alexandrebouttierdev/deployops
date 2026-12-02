package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"deployops/internal/domain/application"
	"deployops/internal/domain/dnsprovider"
	"deployops/internal/domain/route"
	"deployops/internal/repository/postgres/sqlcgen"
)

// Domains persists domains, their certificates, the ACME account and
// HTTP-01 challenges (ADR-011).
type Domains struct {
	pool *pgxpool.Pool
	q    *sqlcgen.Queries
}

// NewDomains returns the domain repository.
func NewDomains(pool *pgxpool.Pool) *Domains {
	return &Domains{pool: pool, q: sqlcgen.New(pool)}
}

func pgConstraint(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.ConstraintName
	}
	return ""
}

// domainWriteError translates constraint violations.
func domainWriteError(op string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, pgx.ErrNoRows):
		return route.ErrNotFound
	case pgErrCode(err) == pgUniqueViolation && pgConstraint(err) == "domains_hostname_key":
		return route.ErrHostnameTaken
	case pgErrCode(err) == pgUniqueViolation && pgConstraint(err) == "domains_primary_key":
		return route.ErrPrimaryTaken
	case pgErrCode(err) == pgForeignKeyViolation && pgConstraint(err) == "domains_environment_fk":
		return application.ErrEnvironmentNotFound
	case pgErrCode(err) == pgForeignKeyViolation:
		return dnsprovider.ErrNotFound
	}
	return fmt.Errorf("%s: %w", op, err)
}

// CreateDomain inserts d.
func (r *Domains) CreateDomain(ctx context.Context, d route.Domain) (route.Domain, error) {
	row, err := r.q.CreateDomain(ctx, sqlcgen.CreateDomainParams{
		ID: d.ID, ApplicationID: d.ApplicationID, Environment: string(d.Environment), Hostname: d.Hostname,
		TargetPort: int32(d.TargetPort), Tls: string(d.TLS), RedirectHttps: d.RedirectHTTPS, IsPrimary: d.IsPrimary,
		RedirectToPrimary: d.RedirectToPrimary, DnsProviderID: nullUUID(d.DNSProviderID), ManageDns: d.ManageDNS,
		CreatedBy: nullUUID(d.CreatedBy), CreatedAt: d.CreatedAt,
	})
	if err != nil {
		return route.Domain{}, domainWriteError("insert domain", err)
	}
	return toDomain(row), nil
}

// GetDomain returns a domain.
func (r *Domains) GetDomain(ctx context.Context, id uuid.UUID) (route.Domain, error) {
	row, err := r.q.GetDomain(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return route.Domain{}, route.ErrNotFound
	}
	if err != nil {
		return route.Domain{}, fmt.Errorf("get domain: %w", err)
	}
	return toDomain(row), nil
}

// ListEnvironmentDomains returns the domains of an environment, primary
// first.
func (r *Domains) ListEnvironmentDomains(ctx context.Context, appID uuid.UUID, env application.Environment) ([]route.Domain, error) {
	rows, err := r.q.ListEnvironmentDomains(ctx, sqlcgen.ListEnvironmentDomainsParams{ApplicationID: appID, Environment: string(env)})
	return toDomains(rows, err)
}

// ListApplicationDomains returns the domains of every environment of an
// application.
func (r *Domains) ListApplicationDomains(ctx context.Context, appID uuid.UUID) ([]route.Domain, error) {
	rows, err := r.q.ListApplicationDomains(ctx, appID)
	return toDomains(rows, err)
}

// ListAllDomains returns every domain.
func (r *Domains) ListAllDomains(ctx context.Context) ([]route.Domain, error) {
	rows, err := r.q.ListAllDomains(ctx)
	return toDomains(rows, err)
}

// UpdateDomain stores the editable settings of d.
func (r *Domains) UpdateDomain(ctx context.Context, d route.Domain) (route.Domain, error) {
	row, err := r.q.UpdateDomain(ctx, sqlcgen.UpdateDomainParams{
		ID: d.ID, TargetPort: int32(d.TargetPort), Tls: string(d.TLS), RedirectHttps: d.RedirectHTTPS,
		RedirectToPrimary: d.RedirectToPrimary, DnsProviderID: nullUUID(d.DNSProviderID), ManageDns: d.ManageDNS,
		UpdatedAt: d.UpdatedAt,
	})
	if err != nil {
		return route.Domain{}, domainWriteError("update domain", err)
	}
	return toDomain(row), nil
}

// SetPrimary makes id the primary domain of its environment.
func (r *Domains) SetPrimary(ctx context.Context, id uuid.UUID, at time.Time) (route.Domain, error) {
	var out route.Domain
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		q := r.q.WithTx(tx)
		cur, err := q.GetDomain(ctx, id)
		if err != nil {
			return domainWriteError("get domain", err)
		}
		if _, err := q.LockApplicationEnvironment(ctx, sqlcgen.LockApplicationEnvironmentParams{
			ApplicationID: cur.ApplicationID, Environment: cur.Environment,
		}); err != nil {
			return domainWriteError("lock environment", err)
		}
		if err := q.ClearPrimaryDomain(ctx, sqlcgen.ClearPrimaryDomainParams{
			ApplicationID: cur.ApplicationID, Environment: cur.Environment, UpdatedAt: at,
		}); err != nil {
			return domainWriteError("clear primary domain", err)
		}
		row, err := q.SetPrimaryDomain(ctx, sqlcgen.SetPrimaryDomainParams{ID: id, UpdatedAt: at})
		if err != nil {
			return domainWriteError("set primary domain", err)
		}
		out = toDomain(row)
		return nil
	})
	return out, err
}

// DeleteDomain removes a domain; its certificate goes with it (cascade)
// and its managed records become orphans to clean up.
func (r *Domains) DeleteDomain(ctx context.Context, id uuid.UUID) error {
	n, err := r.q.DeleteDomain(ctx, id)
	if err != nil {
		return fmt.Errorf("delete domain: %w", err)
	}
	if n == 0 {
		return route.ErrNotFound
	}
	return nil
}

// RecordDNSCheck stores the outcome of a DNS verification.
func (r *Domains) RecordDNSCheck(ctx context.Context, id uuid.UUID, status route.DNSStatus, detail string, at time.Time) (route.Domain, error) {
	row, err := r.q.RecordDomainDNSCheck(ctx, sqlcgen.RecordDomainDNSCheckParams{
		ID: id, DnsStatus: string(status), DnsDetail: detail, CheckedAt: at,
	})
	if err != nil {
		return route.Domain{}, domainWriteError("record dns check", err)
	}
	return toDomain(row), nil
}

// SetZone remembers the provider zone of a domain.
func (r *Domains) SetZone(ctx context.Context, id uuid.UUID, zoneID string) error {
	if err := r.q.SetDomainZone(ctx, sqlcgen.SetDomainZoneParams{ID: id, ZoneID: zoneID}); err != nil {
		return fmt.Errorf("set domain zone: %w", err)
	}
	return nil
}

// ListDomainEnvironments returns the environments that have domains.
func (r *Domains) ListDomainEnvironments(ctx context.Context) ([]route.Target, error) {
	rows, err := r.q.ListDomainEnvironments(ctx)
	if err != nil {
		return nil, fmt.Errorf("list domain environments: %w", err)
	}
	out := make([]route.Target, len(rows))
	for i, row := range rows {
		out[i] = route.Target{ApplicationID: row.ApplicationID, Environment: application.Environment(row.Environment)}
	}
	return out, nil
}

func toDomains(rows []sqlcgen.Domain, err error) ([]route.Domain, error) {
	if err != nil {
		return nil, fmt.Errorf("list domains: %w", err)
	}
	out := make([]route.Domain, len(rows))
	for i, row := range rows {
		out[i] = toDomain(row)
	}
	return out, nil
}

func toDomain(row sqlcgen.Domain) route.Domain {
	return route.Domain{
		ID:                row.ID,
		ApplicationID:     row.ApplicationID,
		Environment:       application.Environment(row.Environment),
		Hostname:          row.Hostname,
		TargetPort:        int(row.TargetPort),
		TLS:               route.TLSMode(row.Tls),
		RedirectHTTPS:     row.RedirectHttps,
		IsPrimary:         row.IsPrimary,
		RedirectToPrimary: row.RedirectToPrimary,
		DNSProviderID:     row.DnsProviderID.UUID,
		ManageDNS:         row.ManageDns,
		ZoneID:            row.ZoneID,
		DNSStatus:         route.DNSStatus(row.DnsStatus),
		DNSDetail:         row.DnsDetail,
		DNSCheckedAt:      row.DnsCheckedAt,
		CreatedBy:         row.CreatedBy.UUID,
		CreatedAt:         row.CreatedAt,
		UpdatedAt:         row.UpdatedAt,
	}
}
