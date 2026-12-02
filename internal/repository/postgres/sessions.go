package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"deployops/internal/domain/session"
	"deployops/internal/repository/postgres/sqlcgen"
)

// Sessions persists authentication sessions.
type Sessions struct {
	q *sqlcgen.Queries
}

// NewSessions returns the session repository.
func NewSessions(pool *pgxpool.Pool) *Sessions {
	return &Sessions{q: sqlcgen.New(pool)}
}

// CreateSession inserts s and returns it with its identifier.
func (r *Sessions) CreateSession(ctx context.Context, s session.Session) (session.Session, error) {
	row, err := r.q.CreateSession(ctx, sqlcgen.CreateSessionParams{
		UserID:     s.UserID,
		TokenHash:  s.TokenHash,
		CreatedAt:  s.CreatedAt,
		LastSeenAt: s.LastSeenAt,
		ExpiresAt:  s.ExpiresAt,
	})
	if err != nil {
		return session.Session{}, fmt.Errorf("insert session: %w", err)
	}
	return toSession(row), nil
}

// FindSessionByTokenHash returns the session whatever its state.
func (r *Sessions) FindSessionByTokenHash(ctx context.Context, hash []byte) (session.Session, error) {
	row, err := r.q.GetSessionByTokenHash(ctx, hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return session.Session{}, session.ErrNotFound
	}
	if err != nil {
		return session.Session{}, fmt.Errorf("get session: %w", err)
	}
	return toSession(row), nil
}

// TouchSession moves last_seen_at forward to at (never backward).
func (r *Sessions) TouchSession(ctx context.Context, id uuid.UUID, at time.Time) error {
	if err := r.q.TouchSession(ctx, sqlcgen.TouchSessionParams{ID: id, SeenAt: at}); err != nil {
		return fmt.Errorf("touch session: %w", err)
	}
	return nil
}

// RevokeSession marks the session revoked; revoking twice is a no-op.
func (r *Sessions) RevokeSession(ctx context.Context, id uuid.UUID, at time.Time) error {
	if _, err := r.q.RevokeSession(ctx, sqlcgen.RevokeSessionParams{ID: id, RevokedAt: at}); err != nil {
		return fmt.Errorf("revoke session: %w", err)
	}
	return nil
}

// RevokeUserSessions revokes every active session of userID.
func (r *Sessions) RevokeUserSessions(ctx context.Context, userID uuid.UUID, at time.Time) (int64, error) {
	n, err := r.q.RevokeUserSessions(ctx, sqlcgen.RevokeUserSessionsParams{UserID: userID, RevokedAt: at})
	if err != nil {
		return 0, fmt.Errorf("revoke user sessions: %w", err)
	}
	return n, nil
}

// PurgeSessions deletes ended sessions.
func (r *Sessions) PurgeSessions(ctx context.Context, cutoff, idleCutoff time.Time) (int64, error) {
	n, err := r.q.PurgeSessions(ctx, sqlcgen.PurgeSessionsParams{Cutoff: cutoff, IdleCutoff: idleCutoff})
	if err != nil {
		return 0, fmt.Errorf("purge sessions: %w", err)
	}
	return n, nil
}

func toSession(row sqlcgen.Session) session.Session {
	return session.Session{
		ID:         row.ID,
		UserID:     row.UserID,
		TokenHash:  row.TokenHash,
		CreatedAt:  row.CreatedAt,
		LastSeenAt: row.LastSeenAt,
		ExpiresAt:  row.ExpiresAt,
		RevokedAt:  row.RevokedAt,
	}
}
