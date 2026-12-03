package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"deployops/internal/domain/authz"
	"deployops/internal/domain/user"
	"deployops/internal/usecase/users"
)

// UserService manages accounts and passwords (ADR-015).
type UserService interface {
	List(ctx context.Context, p authz.Principal) ([]user.Account, error)
	Invite(ctx context.Context, p authz.Principal, in users.InviteInput) (users.Link, error)
	IssueLink(ctx context.Context, p authz.Principal, id uuid.UUID) (users.Link, error)
	UpdateAccess(ctx context.Context, p authz.Principal, id uuid.UUID, in users.AccessInput) (user.User, error)
	Delete(ctx context.Context, p authz.Principal, id uuid.UUID) error
	InspectLink(ctx context.Context, rawToken, clientIP string) (users.LinkInfo, error)
	SetPassword(ctx context.Context, in users.SetPasswordInput) (user.User, error)
	ChangePassword(ctx context.Context, p authz.Principal, in users.ChangePasswordInput) error
}

type userHandlers struct {
	svc    UserService
	logger *slog.Logger
	now    func() time.Time
}

// accountResponse describes an account to administrators.
type accountResponse struct {
	ID            uuid.UUID  `json:"id"`
	Email         string     `json:"email"`
	Role          user.Role  `json:"role"`
	Activated     bool       `json:"activated"`
	Disabled      bool       `json:"disabled"`
	DisabledAt    *time.Time `json:"disabled_at"`
	LinkExpiresAt *time.Time `json:"link_expires_at"`
	// LinkExpired is computed by the server so clients need no clock.
	LinkExpired bool      `json:"link_expired"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func toAccountResponse(a user.Account, now time.Time) accountResponse {
	return accountResponse{
		ID: a.ID, Email: a.Email, Role: a.Role, Activated: a.Activated, Disabled: a.DisabledAt != nil,
		DisabledAt: utcPtr(a.DisabledAt), LinkExpiresAt: utcPtr(a.LinkExpiresAt),
		LinkExpired: a.LinkExpiresAt != nil && !a.LinkExpiresAt.After(now),
		CreatedAt:   a.CreatedAt.UTC(), UpdatedAt: a.UpdatedAt.UTC(),
	}
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

// linkResponse carries a password link: shown once, never stored in clear.
type linkResponse struct {
	User      accountResponse   `json:"user"`
	Purpose   user.TokenPurpose `json:"purpose"`
	URL       string            `json:"url"`
	ExpiresAt time.Time         `json:"expires_at"`
}

func (h *userHandlers) writeLink(c *gin.Context, status int, l users.Link) {
	acc := user.Account{User: l.User, LinkExpiresAt: &l.ExpiresAt}
	c.JSON(status, linkResponse{User: toAccountResponse(acc, h.now()), Purpose: l.Purpose, URL: l.URL, ExpiresAt: l.ExpiresAt.UTC()})
}

func (h *userHandlers) list(c *gin.Context) {
	accounts, err := h.svc.List(c.Request.Context(), principal(c))
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	items := make([]accountResponse, 0, len(accounts))
	for _, a := range accounts {
		items = append(items, toAccountResponse(a, h.now()))
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

type inviteRequest struct {
	Email string `json:"email"`
	Role  string `json:"role"`
}

func (h *userHandlers) invite(c *gin.Context) {
	var req inviteRequest
	if !bindJSON(c, h.logger, &req) {
		return
	}
	l, err := h.svc.Invite(c.Request.Context(), principal(c), users.InviteInput{Email: req.Email, Role: req.Role})
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	setAuditResource(c, l.User.ID.String(), map[string]string{"email": l.User.Email, "role": string(l.User.Role)})
	h.writeLink(c, http.StatusCreated, l)
}

func (h *userHandlers) issueLink(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	l, err := h.svc.IssueLink(c.Request.Context(), principal(c), id)
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	setAuditResource(c, "", map[string]string{"email": l.User.Email, "purpose": string(l.Purpose)})
	h.writeLink(c, http.StatusCreated, l)
}

type accessRequest struct {
	Role     *string `json:"role"`
	Disabled *bool   `json:"disabled"`
}

func (h *userHandlers) update(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	var req accessRequest
	if !bindJSON(c, h.logger, &req) {
		return
	}
	u, err := h.svc.UpdateAccess(c.Request.Context(), principal(c), id, users.AccessInput{Role: req.Role, Disabled: req.Disabled})
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	disabled := "false"
	if u.DisabledAt != nil {
		disabled = "true"
	}
	setAuditResource(c, "", map[string]string{"email": u.Email, "role": string(u.Role), "disabled": disabled})
	c.JSON(http.StatusOK, toAccountResponse(user.Account{User: u}, h.now()))
}

func (h *userHandlers) remove(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	if err := h.svc.Delete(c.Request.Context(), principal(c), id); err != nil {
		writeError(c, h.logger, err)
		return
	}
	c.Status(http.StatusNoContent)
}

type linkTokenRequest struct {
	Token string `json:"token"`
}

type linkInfoResponse struct {
	Email     string            `json:"email"`
	Purpose   user.TokenPurpose `json:"purpose"`
	ExpiresAt time.Time         `json:"expires_at"`
}

// inspectLink is public: the person opening a link has no session yet.
func (h *userHandlers) inspectLink(c *gin.Context) {
	var req linkTokenRequest
	if !bindJSON(c, h.logger, &req) {
		return
	}
	info, err := h.svc.InspectLink(c.Request.Context(), req.Token, c.ClientIP())
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	c.JSON(http.StatusOK, linkInfoResponse{Email: info.Email, Purpose: info.Purpose, ExpiresAt: info.ExpiresAt.UTC()})
}

type setPasswordRequest struct {
	Token    string `json:"token"`
	Password string `json:"password"`
}

// setPassword is public: the link authenticates the request.
func (h *userHandlers) setPassword(c *gin.Context) {
	var req setPasswordRequest
	if !bindJSON(c, h.logger, &req) {
		return
	}
	u, err := h.svc.SetPassword(c.Request.Context(), users.SetPasswordInput{Token: req.Token, Password: req.Password, ClientIP: c.ClientIP()})
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	c.Set(auditActorKey, u)
	setAuditResource(c, u.ID.String(), nil)
	c.Status(http.StatusNoContent)
}

type changePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

func (h *userHandlers) changePassword(c *gin.Context) {
	var req changePasswordRequest
	if !bindJSON(c, h.logger, &req) {
		return
	}
	id := identity(c)
	err := h.svc.ChangePassword(c.Request.Context(), authz.PrincipalOf(id.User), users.ChangePasswordInput{
		Current: req.CurrentPassword, New: req.NewPassword, SessionID: id.Session.ID,
	})
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	setAuditResource(c, id.User.ID.String(), nil)
	c.Status(http.StatusNoContent)
}
