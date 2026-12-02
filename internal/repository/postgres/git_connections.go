package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"deployops/internal/domain/git"
	"deployops/internal/repository/postgres/sqlcgen"
)

// PostgreSQL error codes. A delete blocked by an ON DELETE RESTRICT foreign
// key reports restrict_violation (23001) on recent versions and
// foreign_key_violation (23503) on older ones: both mean "still referenced".
const (
	pgForeignKeyViolation = "23503"
	pgRestrictViolation   = "23001"
)

// isStillReferenced reports whether a delete failed because rows still
// reference the deleted one.
func isStillReferenced(err error) bool {
	code := pgErrCode(err)
	return code == pgForeignKeyViolation || code == pgRestrictViolation
}

// GitConnections persists Git connections and selected repositories.
type GitConnections struct {
	q *sqlcgen.Queries
}

// NewGitConnections returns the Git connection repository.
func NewGitConnections(pool *pgxpool.Pool) *GitConnections {
	return &GitConnections{q: sqlcgen.New(pool)}
}

// CreateConnection inserts c (whose ID is set by the caller, as it is part
// of the encryption context of the token).
func (r *GitConnections) CreateConnection(ctx context.Context, c git.Connection, encryptedToken []byte) (git.Connection, error) {
	row, err := r.q.CreateGitConnection(ctx, sqlcgen.CreateGitConnectionParams{
		ID:                c.ID,
		Provider:          string(c.Provider),
		Name:              c.Name,
		ApiUrl:            c.APIURL,
		ExternalAccountID: c.ExternalAccountID,
		AccountLogin:      c.AccountLogin,
		EncryptedToken:    encryptedToken,
		TokenExpiresAt:    c.TokenExpiresAt,
		LastVerifiedAt:    c.LastVerifiedAt,
		CreatedBy:         uuid.NullUUID{UUID: c.CreatedBy, Valid: c.CreatedBy != uuid.Nil},
	})
	if pgErrCode(err) == pgUniqueViolation {
		return git.Connection{}, git.ErrConnectionExists
	}
	if err != nil {
		return git.Connection{}, fmt.Errorf("insert git connection: %w", err)
	}
	return toConnection(row), nil
}

// ListConnections returns every connection, by name.
func (r *GitConnections) ListConnections(ctx context.Context) ([]git.Connection, error) {
	rows, err := r.q.ListGitConnections(ctx)
	if err != nil {
		return nil, fmt.Errorf("list git connections: %w", err)
	}
	out := make([]git.Connection, 0, len(rows))
	for _, row := range rows {
		out = append(out, toConnection(row))
	}
	return out, nil
}

// GetConnection returns a connection without its token.
func (r *GitConnections) GetConnection(ctx context.Context, id uuid.UUID) (git.Connection, error) {
	c, _, err := r.GetConnectionWithToken(ctx, id)
	return c, err
}

// GetConnectionWithToken returns a connection and its encrypted token.
func (r *GitConnections) GetConnectionWithToken(ctx context.Context, id uuid.UUID) (git.Connection, []byte, error) {
	row, err := r.q.GetGitConnection(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return git.Connection{}, nil, git.ErrConnectionNotFound
	}
	if err != nil {
		return git.Connection{}, nil, fmt.Errorf("get git connection: %w", err)
	}
	return toConnection(row), row.EncryptedToken, nil
}

// RenameConnection changes the display name.
func (r *GitConnections) RenameConnection(ctx context.Context, id uuid.UUID, name string, at time.Time) (git.Connection, error) {
	row, err := r.q.UpdateGitConnectionName(ctx, sqlcgen.UpdateGitConnectionNameParams{ID: id, Name: name, UpdatedAt: at})
	return oneConnection(row, err)
}

// ReplaceToken stores a renewed token and marks the connection active.
func (r *GitConnections) ReplaceToken(ctx context.Context, id uuid.UUID, encryptedToken []byte, acc git.Account, at time.Time) (git.Connection, error) {
	row, err := r.q.UpdateGitConnectionToken(ctx, sqlcgen.UpdateGitConnectionTokenParams{
		ID: id, EncryptedToken: encryptedToken, TokenExpiresAt: acc.TokenExpiresAt, AccountLogin: acc.Login, VerifiedAt: at,
	})
	return oneConnection(row, err)
}

// RecordVerification stores the outcome of a verification. A nil expiry or
// an empty login keeps the stored value.
func (r *GitConnections) RecordVerification(ctx context.Context, id uuid.UUID, status git.ConnectionStatus, lastError string, acc git.Account, at time.Time) (git.Connection, error) {
	row, err := r.q.RecordGitConnectionVerification(ctx, sqlcgen.RecordGitConnectionVerificationParams{
		ID: id, Status: string(status), LastError: lastError, TokenExpiresAt: acc.TokenExpiresAt, AccountLogin: acc.Login, VerifiedAt: at,
	})
	return oneConnection(row, err)
}

// DeleteConnection removes a connection unused by repositories.
func (r *GitConnections) DeleteConnection(ctx context.Context, id uuid.UUID) error {
	n, err := r.q.DeleteGitConnection(ctx, id)
	switch {
	case isStillReferenced(err):
		return git.ErrConnectionInUse
	case err != nil:
		return fmt.Errorf("delete git connection: %w", err)
	case n == 0:
		return git.ErrConnectionNotFound
	}
	return nil
}

func oneConnection(row sqlcgen.GitConnection, err error) (git.Connection, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return git.Connection{}, git.ErrConnectionNotFound
	}
	if err != nil {
		return git.Connection{}, fmt.Errorf("update git connection: %w", err)
	}
	return toConnection(row), nil
}

func toConnection(row sqlcgen.GitConnection) git.Connection {
	return git.Connection{
		ID:                row.ID,
		Provider:          git.ProviderKind(row.Provider),
		Name:              row.Name,
		APIURL:            row.ApiUrl,
		ExternalAccountID: row.ExternalAccountID,
		AccountLogin:      row.AccountLogin,
		TokenExpiresAt:    row.TokenExpiresAt,
		Status:            git.ConnectionStatus(row.Status),
		LastVerifiedAt:    row.LastVerifiedAt,
		LastError:         row.LastError,
		CreatedBy:         row.CreatedBy.UUID,
		CreatedAt:         row.CreatedAt,
		UpdatedAt:         row.UpdatedAt,
	}
}
