package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"deployops/internal/domain/audit"
	"deployops/internal/repository/postgres/sqlcgen"
)

// Audit persists the audit log.
type Audit struct {
	q *sqlcgen.Queries
}

// NewAudit returns the audit repository.
func NewAudit(pool *pgxpool.Pool) *Audit {
	return &Audit{q: sqlcgen.New(pool)}
}

// Record inserts an entry.
func (r *Audit) Record(ctx context.Context, e audit.Entry) error {
	details := e.Details
	if details == nil {
		details = map[string]string{}
	}
	b, err := json.Marshal(details)
	if err != nil {
		return err
	}
	return wrap("insert audit log", r.q.InsertAuditLog(ctx, sqlcgen.InsertAuditLogParams{
		OccurredAt: e.OccurredAt, ActorID: nullUUID(e.ActorID), ActorEmail: e.ActorEmail, Action: e.Action,
		ResourceType: e.ResourceType, ResourceID: e.ResourceID, Outcome: string(e.Outcome), StatusCode: int32(e.StatusCode),
		ClientIp: e.ClientIP, RequestID: e.RequestID, Details: b,
	}))
}

// List returns a page of entries, most recent first.
func (r *Audit) List(ctx context.Context, f audit.Filter) (audit.List, error) {
	rows, err := r.q.ListAuditLogs(ctx, sqlcgen.ListAuditLogsParams{
		ActorID: nullUUID(f.ActorID), Action: f.Action, ResourceType: f.ResourceType, ResourceID: f.ResourceID,
		PageLimit: int32(f.PerPage), PageOffset: int32((f.Page - 1) * f.PerPage),
	})
	if err != nil {
		return audit.List{}, fmt.Errorf("list audit logs: %w", err)
	}
	total, err := r.q.CountAuditLogs(ctx, sqlcgen.CountAuditLogsParams{
		ActorID: nullUUID(f.ActorID), Action: f.Action, ResourceType: f.ResourceType, ResourceID: f.ResourceID,
	})
	if err != nil {
		return audit.List{}, fmt.Errorf("count audit logs: %w", err)
	}
	out := audit.List{Items: make([]audit.Entry, len(rows)), Page: f.Page, PerPage: f.PerPage, Total: int(total)}
	for i, row := range rows {
		details := map[string]string{}
		_ = json.Unmarshal(row.Details, &details)
		out.Items[i] = audit.Entry{
			ID: row.ID, OccurredAt: row.OccurredAt, ActorID: row.ActorID.UUID, ActorEmail: row.ActorEmail, Action: row.Action,
			ResourceType: row.ResourceType, ResourceID: row.ResourceID, Outcome: audit.Outcome(row.Outcome),
			StatusCode: int(row.StatusCode), ClientIP: row.ClientIp, RequestID: row.RequestID, Details: details,
		}
	}
	return out, nil
}

// DeleteBefore removes entries older than before (retention).
func (r *Audit) DeleteBefore(ctx context.Context, before time.Time) (int64, error) {
	n, err := r.q.DeleteAuditLogsBefore(ctx, before)
	if err != nil {
		return 0, fmt.Errorf("prune audit logs: %w", err)
	}
	return n, nil
}
