package auditlog

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/audit"
	"deployops/internal/domain/authz"
	"deployops/internal/domain/user"
)

type store struct {
	f      audit.Filter
	before time.Time
}

func (s *store) List(_ context.Context, f audit.Filter) (audit.List, error) {
	s.f = f
	return audit.List{}, nil
}
func (s *store) DeleteBefore(_ context.Context, before time.Time) (int64, error) {
	s.before = before
	return 3, nil
}

func TestListIsForAdministratorsAndPrunes(t *testing.T) {
	st := &store{}
	now := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	svc := NewService(st, 365*24*time.Hour, func() time.Time { return now })
	ctx := context.Background()
	if _, err := svc.List(ctx, authz.Principal{UserID: uuid.New(), Role: user.RoleDeveloper}, audit.Filter{}); err == nil {
		t.Fatal("developer read the audit log")
	}
	if _, err := svc.List(ctx, authz.Principal{UserID: uuid.New(), Role: user.RoleAdministrator}, audit.Filter{PerPage: 5000}); err != nil || st.f.Page != 1 || st.f.PerPage != 50 {
		t.Fatalf("%+v %v", st.f, err)
	}
	if n, err := svc.Prune(ctx); err != nil || n != 3 || !st.before.Equal(now.Add(-365*24*time.Hour)) {
		t.Fatalf("%d %v %v", n, err, st.before)
	}
}
