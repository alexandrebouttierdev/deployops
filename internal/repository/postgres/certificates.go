package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"deployops/internal/domain/route"
	"deployops/internal/repository/postgres/sqlcgen"
)

// EnsureCertificate creates the pending certificate row of a domain.
func (r *Domains) EnsureCertificate(ctx context.Context, domainID uuid.UUID, at time.Time) error {
	if err := r.q.EnsureCertificate(ctx, sqlcgen.EnsureCertificateParams{DomainID: domainID, UpdatedAt: at}); err != nil {
		return domainWriteError("ensure certificate", err)
	}
	return nil
}

// GetCertificate returns the certificate state of a domain.
func (r *Domains) GetCertificate(ctx context.Context, domainID uuid.UUID) (route.Certificate, error) {
	row, err := r.q.GetCertificate(ctx, domainID)
	if errors.Is(err, pgx.ErrNoRows) {
		return route.Certificate{}, route.ErrNotFound
	}
	if err != nil {
		return route.Certificate{}, fmt.Errorf("get certificate: %w", err)
	}
	return route.Certificate{
		DomainID: row.DomainID, Status: route.CertStatus(row.Status), NotBefore: deref(row.NotBefore),
		NotAfter: deref(row.NotAfter), Issuer: row.Issuer, LastError: row.LastError, Failures: int(row.Failures),
		NextAttemptAt: deref(row.NextAttemptAt), UpdatedAt: row.UpdatedAt,
	}, nil
}

// ListCertificates returns the certificate states of the given domains.
func (r *Domains) ListCertificates(ctx context.Context, domainIDs []uuid.UUID) (map[uuid.UUID]route.Certificate, error) {
	rows, err := r.q.ListCertificates(ctx, domainIDs)
	if err != nil {
		return nil, fmt.Errorf("list certificates: %w", err)
	}
	out := make(map[uuid.UUID]route.Certificate, len(rows))
	for _, row := range rows {
		out[row.DomainID] = route.Certificate{
			DomainID: row.DomainID, Status: route.CertStatus(row.Status), NotBefore: deref(row.NotBefore),
			NotAfter: deref(row.NotAfter), Issuer: row.Issuer, LastError: row.LastError, Failures: int(row.Failures),
			NextAttemptAt: deref(row.NextAttemptAt), UpdatedAt: row.UpdatedAt,
		}
	}
	return out, nil
}

// ListCertificatesToIssue returns domains whose certificate must be
// (re)issued now (ADR-011).
func (r *Domains) ListCertificatesToIssue(ctx context.Context, now time.Time, renewBefore time.Duration, limit int) ([]uuid.UUID, error) {
	ids, err := r.q.ListCertificatesToIssue(ctx, sqlcgen.ListCertificatesToIssueParams{
		RenewBefore: now.Add(renewBefore), Now: now, MaxItems: int32(limit),
	})
	if err != nil {
		return nil, fmt.Errorf("list certificates to issue: %w", err)
	}
	return ids, nil
}

// ListExpiringCertificates returns certificates expiring before before.
func (r *Domains) ListExpiringCertificates(ctx context.Context, before time.Time, limit int) ([]route.ExpiringCertificate, error) {
	rows, err := r.q.ListExpiringCertificates(ctx, sqlcgen.ListExpiringCertificatesParams{Before: before, MaxItems: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("list expiring certificates: %w", err)
	}
	out := make([]route.ExpiringCertificate, len(rows))
	for i, row := range rows {
		out[i] = route.ExpiringCertificate{DomainID: row.ID, Hostname: row.Hostname, NotAfter: row.NotAfter}
	}
	return out, nil
}

// ListUsableCertificates returns non-expired certificates with their
// encrypted keys.
func (r *Domains) ListUsableCertificates(ctx context.Context, now time.Time) ([]route.StoredCertificate, error) {
	rows, err := r.q.ListUsableCertificates(ctx, now)
	if err != nil {
		return nil, fmt.Errorf("list usable certificates: %w", err)
	}
	out := make([]route.StoredCertificate, len(rows))
	for i, row := range rows {
		out[i] = route.StoredCertificate{DomainID: row.DomainID, ChainPEM: []byte(row.CertificatePem), EncryptedKey: row.EncryptedPrivateKey}
	}
	return out, nil
}

// StoreIssuedCertificate records a newly issued certificate.
func (r *Domains) StoreIssuedCertificate(ctx context.Context, domainID uuid.UUID, c route.IssuedCertificate, encryptedKey []byte, at time.Time) error {
	err := r.q.StoreIssuedCertificate(ctx, sqlcgen.StoreIssuedCertificateParams{
		DomainID: domainID, NotBefore: c.NotBefore, NotAfter: c.NotAfter, Issuer: c.Issuer,
		CertificatePem: string(c.ChainPEM), EncryptedPrivateKey: encryptedKey, UpdatedAt: at,
	})
	if err != nil {
		return domainWriteError("store certificate", err)
	}
	return nil
}

// RecordCertificateFailure records a failed issuance and returns the number
// of consecutive failures. next computes the next attempt from it.
func (r *Domains) RecordCertificateFailure(ctx context.Context, domainID uuid.UUID, lastError string, now time.Time, next func(failures int) time.Time) (int, error) {
	var failures int32
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		q := r.q.WithTx(tx)
		var err error
		failures, err = q.RecordCertificateFailure(ctx, sqlcgen.RecordCertificateFailureParams{
			DomainID: domainID, LastError: lastError, NextAttemptAt: next(1), Now: now,
		})
		if err != nil {
			return domainWriteError("record certificate failure", err)
		}
		return q.SetCertificateNextAttempt(ctx, sqlcgen.SetCertificateNextAttemptParams{
			DomainID: domainID, NextAttemptAt: next(int(failures)),
		})
	})
	return int(failures), err
}

// ResetCertificateSchedule allows an immediate new attempt.
func (r *Domains) ResetCertificateSchedule(ctx context.Context, domainID uuid.UUID) error {
	if err := r.q.ResetCertificateSchedule(ctx, domainID); err != nil {
		return fmt.Errorf("reset certificate schedule: %w", err)
	}
	return nil
}

// DeleteCertificate removes the certificate of a domain (TLS disabled).
func (r *Domains) DeleteCertificate(ctx context.Context, domainID uuid.UUID) error {
	if err := r.q.DeleteCertificate(ctx, domainID); err != nil {
		return fmt.Errorf("delete certificate: %w", err)
	}
	return nil
}

// GetACMEAccount returns the account of a directory.
func (r *Domains) GetACMEAccount(ctx context.Context, directoryURL string) (route.ACMEAccount, error) {
	row, err := r.q.GetACMEAccount(ctx, directoryURL)
	if errors.Is(err, pgx.ErrNoRows) {
		return route.ACMEAccount{}, route.ErrNotFound
	}
	if err != nil {
		return route.ACMEAccount{}, fmt.Errorf("get acme account: %w", err)
	}
	return route.ACMEAccount{ID: row.ID, DirectoryURL: row.DirectoryUrl, Email: row.Email, EncryptedKey: row.EncryptedPrivateKey, URI: row.AccountUri}, nil
}

// CreateACMEAccount stores a, unless an account exists for its directory
// (the existing one is returned then).
func (r *Domains) CreateACMEAccount(ctx context.Context, a route.ACMEAccount, at time.Time) (route.ACMEAccount, error) {
	err := r.q.CreateACMEAccount(ctx, sqlcgen.CreateACMEAccountParams{
		ID: a.ID, DirectoryUrl: a.DirectoryURL, Email: a.Email, EncryptedPrivateKey: a.EncryptedKey, AccountUri: a.URI, CreatedAt: at,
	})
	if err != nil {
		return route.ACMEAccount{}, fmt.Errorf("create acme account: %w", err)
	}
	return r.GetACMEAccount(ctx, a.DirectoryURL)
}

// UpdateACMEAccount stores the registration URI and contact.
func (r *Domains) UpdateACMEAccount(ctx context.Context, id uuid.UUID, uri, email string) error {
	if err := r.q.UpdateACMEAccount(ctx, sqlcgen.UpdateACMEAccountParams{ID: id, AccountUri: uri, Email: email}); err != nil {
		return fmt.Errorf("update acme account: %w", err)
	}
	return nil
}

// PutHTTPChallenge stores the answer to an HTTP-01 challenge.
func (r *Domains) PutHTTPChallenge(ctx context.Context, token, keyAuth string, expires time.Time) error {
	if err := r.q.PutHTTPChallenge(ctx, sqlcgen.PutHTTPChallengeParams{Token: token, KeyAuthorization: keyAuth, ExpiresAt: expires}); err != nil {
		return fmt.Errorf("put http challenge: %w", err)
	}
	return nil
}

// GetHTTPChallenge returns the answer to a pending challenge.
func (r *Domains) GetHTTPChallenge(ctx context.Context, token string, now time.Time) (string, error) {
	keyAuth, err := r.q.GetHTTPChallenge(ctx, sqlcgen.GetHTTPChallengeParams{Token: token, Now: now})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", route.ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("get http challenge: %w", err)
	}
	return keyAuth, nil
}

// DeleteHTTPChallenge removes a challenge answer.
func (r *Domains) DeleteHTTPChallenge(ctx context.Context, token string) error {
	if err := r.q.DeleteHTTPChallenge(ctx, token); err != nil {
		return fmt.Errorf("delete http challenge: %w", err)
	}
	return nil
}

// PurgeHTTPChallenges removes expired challenge answers.
func (r *Domains) PurgeHTTPChallenges(ctx context.Context, now time.Time) (int64, error) {
	n, err := r.q.PurgeHTTPChallenges(ctx, now)
	if err != nil {
		return 0, fmt.Errorf("purge http challenges: %w", err)
	}
	return n, nil
}

func deref(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}
