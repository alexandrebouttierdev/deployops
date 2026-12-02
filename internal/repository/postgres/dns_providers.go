package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"deployops/internal/domain/dnsprovider"
	"deployops/internal/repository/postgres/sqlcgen"
)

// DNSProviders persists DNS provider accounts and the records DeployOps
// created at them (ADR-011).
type DNSProviders struct {
	q *sqlcgen.Queries
}

// NewDNSProviders returns the DNS provider repository.
func NewDNSProviders(pool *pgxpool.Pool) *DNSProviders {
	return &DNSProviders{q: sqlcgen.New(pool)}
}

// CreateProvider inserts p (whose ID is part of the token encryption
// context).
func (r *DNSProviders) CreateProvider(ctx context.Context, p dnsprovider.Provider, encryptedToken []byte) (dnsprovider.Provider, error) {
	row, err := r.q.CreateDNSProvider(ctx, sqlcgen.CreateDNSProviderParams{
		ID: p.ID, Kind: string(p.Kind), Name: p.Name, EncryptedToken: encryptedToken,
		CreatedBy: nullUUID(p.CreatedBy), CreatedAt: p.CreatedAt,
	})
	if pgErrCode(err) == pgUniqueViolation {
		return dnsprovider.Provider{}, dnsprovider.ErrNameTaken
	}
	if err != nil {
		return dnsprovider.Provider{}, fmt.Errorf("insert dns provider: %w", err)
	}
	return toProvider(row), nil
}

// ListProviders returns every provider, by name.
func (r *DNSProviders) ListProviders(ctx context.Context) ([]dnsprovider.Provider, error) {
	rows, err := r.q.ListDNSProviders(ctx)
	if err != nil {
		return nil, fmt.Errorf("list dns providers: %w", err)
	}
	out := make([]dnsprovider.Provider, len(rows))
	for i, row := range rows {
		out[i] = toProvider(row)
	}
	return out, nil
}

// GetProvider returns a provider and its encrypted token.
func (r *DNSProviders) GetProvider(ctx context.Context, id uuid.UUID) (dnsprovider.Provider, []byte, error) {
	row, err := r.q.GetDNSProvider(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return dnsprovider.Provider{}, nil, dnsprovider.ErrNotFound
	}
	if err != nil {
		return dnsprovider.Provider{}, nil, fmt.Errorf("get dns provider: %w", err)
	}
	return toProvider(row), row.EncryptedToken, nil
}

// RenameProvider changes the display name.
func (r *DNSProviders) RenameProvider(ctx context.Context, id uuid.UUID, name string, at time.Time) (dnsprovider.Provider, error) {
	row, err := r.q.UpdateDNSProviderName(ctx, sqlcgen.UpdateDNSProviderNameParams{ID: id, Name: name, UpdatedAt: at})
	if pgErrCode(err) == pgUniqueViolation {
		return dnsprovider.Provider{}, dnsprovider.ErrNameTaken
	}
	return oneProvider(row, err)
}

// ReplaceToken stores a verified new token.
func (r *DNSProviders) ReplaceToken(ctx context.Context, id uuid.UUID, encryptedToken []byte, at time.Time) (dnsprovider.Provider, error) {
	row, err := r.q.UpdateDNSProviderToken(ctx, sqlcgen.UpdateDNSProviderTokenParams{ID: id, EncryptedToken: encryptedToken, VerifiedAt: at})
	return oneProvider(row, err)
}

// RecordVerification stores the outcome of a token verification.
func (r *DNSProviders) RecordVerification(ctx context.Context, id uuid.UUID, status dnsprovider.Status, lastError string, at time.Time) (dnsprovider.Provider, error) {
	row, err := r.q.RecordDNSProviderVerification(ctx, sqlcgen.RecordDNSProviderVerificationParams{
		ID: id, Status: string(status), LastError: lastError, VerifiedAt: at,
	})
	return oneProvider(row, err)
}

// DeleteProvider removes a provider no domain or record uses.
func (r *DNSProviders) DeleteProvider(ctx context.Context, id uuid.UUID) error {
	n, err := r.q.DeleteDNSProvider(ctx, id)
	switch {
	case isStillReferenced(err):
		return dnsprovider.ErrInUse
	case err != nil:
		return fmt.Errorf("delete dns provider: %w", err)
	case n == 0:
		return dnsprovider.ErrNotFound
	}
	return nil
}

// CreateRecord remembers a record created at the provider.
func (r *DNSProviders) CreateRecord(ctx context.Context, rec dnsprovider.Record, at time.Time) (dnsprovider.Record, error) {
	row, err := r.q.CreateDNSRecord(ctx, sqlcgen.CreateDNSRecordParams{
		DomainID: nullUUID(rec.DomainID), DnsProviderID: rec.ProviderID, ZoneID: rec.ZoneID,
		ProviderRecordID: rec.ProviderRecordID, Type: string(rec.Type), Name: rec.Name, Content: rec.Content, CreatedAt: at,
	})
	if err != nil {
		return dnsprovider.Record{}, fmt.Errorf("insert dns record: %w", err)
	}
	return toRecord(row), nil
}

// ListDomainRecords returns the managed records of a domain.
func (r *DNSProviders) ListDomainRecords(ctx context.Context, domainID uuid.UUID) ([]dnsprovider.Record, error) {
	rows, err := r.q.ListDomainDNSRecords(ctx, nullUUID(domainID))
	return toRecords(rows, err)
}

// ListOrphanRecords returns managed records whose domain is gone.
func (r *DNSProviders) ListOrphanRecords(ctx context.Context, limit int) ([]dnsprovider.Record, error) {
	rows, err := r.q.ListOrphanDNSRecords(ctx, int32(limit))
	return toRecords(rows, err)
}

// UpdateRecordContent stores the new content of a managed record.
func (r *DNSProviders) UpdateRecordContent(ctx context.Context, id uuid.UUID, content string, at time.Time) error {
	if err := r.q.UpdateDNSRecordContent(ctx, sqlcgen.UpdateDNSRecordContentParams{ID: id, Content: content, UpdatedAt: at}); err != nil {
		return fmt.Errorf("update dns record: %w", err)
	}
	return nil
}

// DeleteRecord forgets a record deleted at the provider.
func (r *DNSProviders) DeleteRecord(ctx context.Context, id uuid.UUID) error {
	if err := r.q.DeleteDNSRecord(ctx, id); err != nil {
		return fmt.Errorf("delete dns record: %w", err)
	}
	return nil
}

func oneProvider(row sqlcgen.DnsProvider, err error) (dnsprovider.Provider, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return dnsprovider.Provider{}, dnsprovider.ErrNotFound
	}
	if err != nil {
		return dnsprovider.Provider{}, fmt.Errorf("update dns provider: %w", err)
	}
	return toProvider(row), nil
}

func toProvider(row sqlcgen.DnsProvider) dnsprovider.Provider {
	return dnsprovider.Provider{
		ID: row.ID, Kind: dnsprovider.Kind(row.Kind), Name: row.Name, Status: dnsprovider.Status(row.Status),
		LastError: row.LastError, LastVerifiedAt: row.LastVerifiedAt, CreatedBy: row.CreatedBy.UUID,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}

func toRecords(rows []sqlcgen.DnsRecord, err error) ([]dnsprovider.Record, error) {
	if err != nil {
		return nil, fmt.Errorf("list dns records: %w", err)
	}
	out := make([]dnsprovider.Record, len(rows))
	for i, row := range rows {
		out[i] = toRecord(row)
	}
	return out, nil
}

func toRecord(row sqlcgen.DnsRecord) dnsprovider.Record {
	return dnsprovider.Record{
		ID: row.ID, DomainID: row.DomainID.UUID, ProviderID: row.DnsProviderID, ZoneID: row.ZoneID,
		ProviderRecordID: row.ProviderRecordID, Type: dnsprovider.RecordType(row.Type), Name: row.Name, Content: row.Content,
	}
}
