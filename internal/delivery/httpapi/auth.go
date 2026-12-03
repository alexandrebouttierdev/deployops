package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"deployops/internal/domain/authz"
	"deployops/internal/domain/user"
	"deployops/internal/usecase/auth"
)

// AuthService is the authentication use case as seen by the HTTP layer.
type AuthService interface {
	Login(ctx context.Context, in auth.LoginInput) (auth.LoginResult, error)
	Authenticate(ctx context.Context, rawToken string) (auth.Identity, error)
	Logout(ctx context.Context, rawToken string) error
}

// CookieConfig describes the session cookie (ADR-004).
type CookieConfig struct {
	// Secure sets the Secure attribute and the __Host- prefix. Disable only
	// for local HTTP development.
	Secure bool
}

// Name returns the cookie name: __Host- prefixed when Secure.
func (c CookieConfig) Name() string {
	if c.Secure {
		return "__Host-deployops_session"
	}
	return "deployops_session"
}

func (c CookieConfig) set(w http.ResponseWriter, value string, expires time.Time, now time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     c.Name(),
		Value:    value,
		Path:     "/",
		Expires:  expires.UTC(),
		MaxAge:   max(1, int(expires.Sub(now).Seconds())),
		HttpOnly: true,
		Secure:   c.Secure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (c CookieConfig) clear(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     c.Name(),
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   c.Secure,
		SameSite: http.SameSiteLaxMode,
	})
}

// read returns the session token sent by the client, or "".
func (c CookieConfig) read(r *http.Request) string {
	ck, err := r.Cookie(c.Name())
	if err != nil {
		return ""
	}
	return ck.Value
}

// identityKey stores the auth.Identity of an authenticated request.
const identityKey = "deployops.identity"

type authHandlers struct {
	svc    AuthService
	cookie CookieConfig
	logger *slog.Logger
	now    func() time.Time
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type userResponse struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Role      user.Role `json:"role"`
	CreatedAt time.Time `json:"created_at"`
}

type sessionResponse struct {
	ExpiresAt time.Time `json:"expires_at"`
}

// currentUserResponse is returned by login and /auth/me.
type currentUserResponse struct {
	User        userResponse    `json:"user"`
	Permissions []authz.Action  `json:"permissions"`
	Session     sessionResponse `json:"session"`
}

func newCurrentUserResponse(u user.User, expiresAt time.Time) currentUserResponse {
	perms := authz.Permissions(u.Role)
	if perms == nil {
		perms = []authz.Action{}
	}
	return currentUserResponse{
		User:        userResponse{ID: u.ID.String(), Email: u.Email, Role: u.Role, CreatedAt: u.CreatedAt.UTC()},
		Permissions: perms,
		Session:     sessionResponse{ExpiresAt: expiresAt.UTC()},
	}
}

func (h *authHandlers) login(c *gin.Context) {
	var req loginRequest
	if !bindJSON(c, h.logger, &req) {
		return
	}
	// The audit trail keeps the attempted email, never the password.
	c.Set(auditEmailKey, strings.ToLower(strings.TrimSpace(req.Email)))
	res, err := h.svc.Login(c.Request.Context(), auth.LoginInput{
		Email: req.Email, Password: req.Password, ClientIP: c.ClientIP(),
	})
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	c.Set(auditActorKey, res.User)
	h.cookie.set(c.Writer, res.Token.Reveal(), res.ExpiresAt, h.now())
	c.JSON(http.StatusOK, newCurrentUserResponse(res.User, res.ExpiresAt))
}

func (h *authHandlers) logout(c *gin.Context) {
	if id, err := h.svc.Authenticate(c.Request.Context(), h.cookie.read(c.Request)); err == nil {
		c.Set(auditActorKey, id.User)
	}
	if err := h.svc.Logout(c.Request.Context(), h.cookie.read(c.Request)); err != nil {
		writeError(c, h.logger, err)
		return
	}
	h.cookie.clear(c.Writer)
	c.Status(http.StatusNoContent)
}

func (h *authHandlers) me(c *gin.Context) {
	id := identity(c)
	c.JSON(http.StatusOK, newCurrentUserResponse(id.User, id.Session.ExpiresAt))
}

// requireSession authenticates the request from its session cookie. A
// rejected cookie is cleared so the browser stops sending it.
func (h *authHandlers) requireSession(c *gin.Context) {
	token := h.cookie.read(c.Request)
	id, err := h.svc.Authenticate(c.Request.Context(), token)
	if err != nil {
		if token != "" && errors.Is(err, auth.ErrUnauthenticated) {
			h.cookie.clear(c.Writer)
		}
		writeError(c, h.logger, err)
		return
	}
	c.Set(identityKey, id)
	c.Next()
}

// identity returns the identity set by requireSession. Handlers mounted
// behind requireSession can rely on it.
func identity(c *gin.Context) auth.Identity {
	id, _ := c.Get(identityKey)
	return id.(auth.Identity)
}
