package httpapi

import (
	"context"
	"log/slog"
	"maps"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/audit"
	"deployops/internal/domain/authz"
	"deployops/internal/domain/user"
	"deployops/internal/logging"
	"deployops/internal/usecase/auth"
)

func invalidQuery(field, message string) error {
	return apperror.New(apperror.KindValidation, "Paramètres invalides.", apperror.Detail{Field: field, Message: message})
}

// AuditRecorder stores audit entries.
type AuditRecorder interface {
	Record(ctx context.Context, e audit.Entry) error
}

// AuditService lists audit entries.
type AuditService interface {
	List(ctx context.Context, p authz.Principal, f audit.Filter) (audit.List, error)
}

// auditedAction describes how a route is audited.
type auditedAction struct {
	action   string
	resource string
	// details lists the path parameters copied as details (never secret
	// values: an environment name, a variable name).
	details []string
}

// auditedRoutes are the sensitive actions (§17): every state change of
// the API. Request bodies are never recorded.
var auditedRoutes = map[string]auditedAction{
	"POST /api/v1/auth/login":  {action: "auth.login", resource: "session"},
	"POST /api/v1/auth/logout": {action: "auth.logout", resource: "session"},

	"POST /api/v1/git-connections":                 {action: "git_connection.create", resource: "git_connection"},
	"PATCH /api/v1/git-connections/:id":            {action: "git_connection.update", resource: "git_connection"},
	"DELETE /api/v1/git-connections/:id":           {action: "git_connection.delete", resource: "git_connection"},
	"PUT /api/v1/git-connections/:id/token":        {action: "git_connection.token_replace", resource: "git_connection"},
	"POST /api/v1/git-connections/:id/verify":      {action: "git_connection.verify", resource: "git_connection"},
	"POST /api/v1/applications":                    {action: "application.create", resource: "application"},
	"PATCH /api/v1/applications/:id":               {action: "application.update", resource: "application"},
	"DELETE /api/v1/applications/:id":              {action: "application.delete", resource: "application"},
	"POST /api/v1/applications/:id/webhook/secret": {action: "webhook.secret_rotate", resource: "application"},
	"PUT /api/v1/applications/:id/environments/:environment": {
		action: "environment.put", resource: "application", details: []string{"environment"}},
	"DELETE /api/v1/applications/:id/environments/:environment": {
		action: "environment.delete", resource: "application", details: []string{"environment"}},
	"PUT /api/v1/applications/:id/environments/:environment/variables/:key": {
		action: "variable.set", resource: "application", details: []string{"environment", "key"}},
	"DELETE /api/v1/applications/:id/environments/:environment/variables/:key": {
		action: "variable.delete", resource: "application", details: []string{"environment", "key"}},
	"PUT /api/v1/applications/:id/security-policy": {action: "security_policy.update", resource: "application"},

	"POST /api/v1/applications/:id/environments/:environment/deployments": {
		action: "deployment.trigger", resource: "application", details: []string{"environment"}},
	"POST /api/v1/deployments/:id/cancel":   {action: "deployment.cancel", resource: "deployment"},
	"POST /api/v1/deployments/:id/redeploy": {action: "deployment.redeploy", resource: "deployment"},

	"POST /api/v1/applications/:id/environments/:environment/domains": {
		action: "domain.create", resource: "application", details: []string{"environment"}},
	"PATCH /api/v1/domains/:id":            {action: "domain.update", resource: "domain"},
	"DELETE /api/v1/domains/:id":           {action: "domain.delete", resource: "domain"},
	"POST /api/v1/domains/:id/primary":     {action: "domain.set_primary", resource: "domain"},
	"POST /api/v1/domains/:id/certificate": {action: "domain.certificate_request", resource: "domain"},

	"POST /api/v1/dns-providers":            {action: "dns_provider.create", resource: "dns_provider"},
	"PATCH /api/v1/dns-providers/:id":       {action: "dns_provider.update", resource: "dns_provider"},
	"DELETE /api/v1/dns-providers/:id":      {action: "dns_provider.delete", resource: "dns_provider"},
	"POST /api/v1/dns-providers/:id/verify": {action: "dns_provider.verify", resource: "dns_provider"},

	"PUT /api/v1/auth/password":            {action: "auth.password_change", resource: "user"},
	"POST /api/v1/auth/password-link":      {action: "auth.password_set", resource: "user"},
	"POST /api/v1/users":                   {action: "user.create", resource: "user"},
	"PATCH /api/v1/users/:id":              {action: "user.update", resource: "user"},
	"DELETE /api/v1/users/:id":             {action: "user.delete", resource: "user"},
	"POST /api/v1/users/:id/password-link": {action: "user.password_link", resource: "user"},

	"POST /api/v1/notification-channels":          {action: "notification_channel.create", resource: "notification_channel"},
	"PATCH /api/v1/notification-channels/:id":     {action: "notification_channel.update", resource: "notification_channel"},
	"DELETE /api/v1/notification-channels/:id":    {action: "notification_channel.delete", resource: "notification_channel"},
	"POST /api/v1/notification-channels/:id/test": {action: "notification_channel.test", resource: "notification_channel"},
}

// Context keys set by handlers for the audit trail.
const (
	auditActorKey = "audit.actor"
	auditEmailKey = "audit.email"
	// auditResourceKey and auditDetailsKey complete the entry of a route
	// whose path carries no identifier (creation), or add non-secret facts.
	auditResourceKey = "audit.resource_id"
	auditDetailsKey  = "audit.details"
)

// setAuditResource records the resource identifier (if id is not empty) and
// non-secret details of the audited action.
func setAuditResource(c *gin.Context, id string, details map[string]string) {
	if id != "" {
		c.Set(auditResourceKey, id)
	}
	if len(details) > 0 {
		c.Set(auditDetailsKey, details)
	}
}

// auditTrail records the audited routes once handled. A recording failure
// is logged: it never changes the response.
func auditTrail(rec AuditRecorder, logger *slog.Logger, now func() time.Time) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Next()
		a, ok := auditedRoutes[c.Request.Method+" "+c.FullPath()]
		if !ok {
			return
		}
		e := audit.Entry{
			OccurredAt: now().UTC(), Action: a.action, ResourceType: a.resource, ResourceID: c.Param("id"),
			StatusCode: c.Writer.Status(), Outcome: audit.OutcomeOf(c.Writer.Status()), ClientIP: c.ClientIP(),
			RequestID: logging.RequestID(c.Request.Context()),
		}
		actorFrom(c, &e)
		if e.ResourceID == "" {
			e.ResourceID = c.GetString(auditResourceKey)
		}
		if d, ok := c.Get(auditDetailsKey); ok {
			if m, ok := d.(map[string]string); ok {
				e.Details = maps.Clone(m)
			}
		}
		if e.ResourceID == "" && a.resource == "session" && e.ActorID != uuid.Nil {
			e.ResourceID = e.ActorID.String()
		}
		for _, p := range a.details {
			if v := c.Param(p); v != "" {
				if e.Details == nil {
					e.Details = map[string]string{}
				}
				e.Details[p] = v
			}
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 3*time.Second)
		defer cancel()
		if err := rec.Record(ctx, e); err != nil {
			logger.ErrorContext(ctx, "audit log not recorded", "action", e.Action, "error", err)
		}
	}
}

// actorFrom fills the actor: the session user, or the user or email set by
// the login handler.
func actorFrom(c *gin.Context, e *audit.Entry) {
	if v, ok := c.Get(identityKey); ok {
		if id, ok := v.(auth.Identity); ok {
			e.ActorID, e.ActorEmail = id.User.ID, id.User.Email
			return
		}
	}
	if v, ok := c.Get(auditActorKey); ok {
		if u, ok := v.(user.User); ok {
			e.ActorID, e.ActorEmail = u.ID, u.Email
			return
		}
	}
	if v := c.GetString(auditEmailKey); v != "" {
		e.ActorEmail = v
	}
}

type auditHandlers struct {
	svc    AuditService
	logger *slog.Logger
}

type auditEntryResponse struct {
	ID           int64             `json:"id"`
	OccurredAt   time.Time         `json:"occurred_at"`
	ActorID      *string           `json:"actor_id"`
	ActorEmail   string            `json:"actor_email"`
	Action       string            `json:"action"`
	ResourceType string            `json:"resource_type"`
	ResourceID   string            `json:"resource_id"`
	Outcome      audit.Outcome     `json:"outcome"`
	StatusCode   int               `json:"status_code"`
	ClientIP     string            `json:"client_ip"`
	RequestID    string            `json:"request_id"`
	Details      map[string]string `json:"details"`
}

func (h *auditHandlers) list(c *gin.Context) {
	f := audit.Filter{Action: c.Query("action"), ResourceType: c.Query("resource_type"), ResourceID: c.Query("resource_id"), Page: 1, PerPage: 50}
	if raw := c.Query("actor_id"); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			writeError(c, h.logger, invalidQuery("actor_id", "Identifiant invalide."))
			return
		}
		f.ActorID = id
	}
	for name, dst := range map[string]*int{"page": &f.Page, "per_page": &f.PerPage} {
		if raw := c.Query(name); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || (name == "per_page" && n > 200) {
				writeError(c, h.logger, invalidQuery(name, "Entier positif attendu (200 au plus par page)."))
				return
			}
			*dst = n
		}
	}
	l, err := h.svc.List(c.Request.Context(), principal(c), f)
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	items := make([]auditEntryResponse, 0, len(l.Items))
	for _, e := range l.Items {
		details := e.Details
		if details == nil {
			details = map[string]string{}
		}
		items = append(items, auditEntryResponse{
			ID: e.ID, OccurredAt: e.OccurredAt.UTC(), ActorID: optionalID(e.ActorID), ActorEmail: e.ActorEmail, Action: e.Action,
			ResourceType: e.ResourceType, ResourceID: e.ResourceID, Outcome: e.Outcome, StatusCode: e.StatusCode,
			ClientIP: e.ClientIP, RequestID: e.RequestID, Details: details,
		})
	}
	c.JSON(http.StatusOK, gin.H{"items": items, "page": l.Page, "per_page": l.PerPage, "total": l.Total})
}
