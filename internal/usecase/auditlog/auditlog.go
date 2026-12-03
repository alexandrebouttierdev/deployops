// Package auditlog reads and prunes the audit log (specification §17).
// Entries are written by the HTTP layer for every sensitive action.
package auditlog

import (
	"context"
	"time"

	"deployops/internal/domain/audit"
	"deployops/internal/domain/authz"
)

// Store reads and prunes entries.
type Store interface {
	List(ctx context.Context, f audit.Filter) (audit.List, error)
	DeleteBefore(ctx context.Context, before time.Time) (int64, error)
}

// Service is the audit log use case.
type Service struct {
	store     Store
	retention time.Duration
	now       func() time.Time
}

// NewService returns the use case; entries older than retention are pruned.
func NewService(store Store, retention time.Duration, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{store: store, retention: retention, now: now}
}

// List returns a page of entries (administrators only).
func (s *Service) List(ctx context.Context, p authz.Principal, f audit.Filter) (audit.List, error) {
	if err := authz.Require(p, authz.AuditRead); err != nil {
		return audit.List{}, err
	}
	if f.Page < 1 {
		f.Page = 1
	}
	if f.PerPage < 1 || f.PerPage > 200 {
		f.PerPage = 50
	}
	return s.store.List(ctx, f)
}

// Prune deletes entries older than the retention period.
func (s *Service) Prune(ctx context.Context) (int64, error) {
	return s.store.DeleteBefore(ctx, s.now().Add(-s.retention))
}
