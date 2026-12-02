package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/authz"
	"deployops/internal/domain/git"
	"deployops/internal/usecase/gitconn"
)

// GitConnectionService is the Git connection use case as seen by HTTP.
type GitConnectionService interface {
	Create(ctx context.Context, p authz.Principal, in gitconn.CreateInput) (git.Connection, error)
	List(ctx context.Context, p authz.Principal) ([]git.Connection, error)
	Get(ctx context.Context, p authz.Principal, id uuid.UUID) (git.Connection, error)
	Rename(ctx context.Context, p authz.Principal, id uuid.UUID, name string) (git.Connection, error)
	ReplaceToken(ctx context.Context, p authz.Principal, id uuid.UUID, token string) (git.Connection, error)
	Verify(ctx context.Context, p authz.Principal, id uuid.UUID) (git.Connection, error)
	Delete(ctx context.Context, p authz.Principal, id uuid.UUID) error
	ListRepositories(ctx context.Context, p authz.Principal, id uuid.UUID, page git.PageRequest) (git.Page[git.Repository], error)
	ListBranches(ctx context.Context, p authz.Principal, id uuid.UUID, repoID string, page git.PageRequest) (git.Page[git.Branch], error)
}

type gitConnectionHandlers struct {
	svc    GitConnectionService
	logger *slog.Logger
	now    func() time.Time
}

type gitConnectionResponse struct {
	ID             string     `json:"id"`
	Provider       string     `json:"provider"`
	Name           string     `json:"name"`
	APIURL         string     `json:"api_url"`
	AccountLogin   string     `json:"account_login"`
	Status         string     `json:"status"`
	TokenExpiresAt *time.Time `json:"token_expires_at"`
	TokenExpiring  bool       `json:"token_expiring"`
	LastVerifiedAt time.Time  `json:"last_verified_at"`
	LastError      string     `json:"last_error"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

func (h *gitConnectionHandlers) toResponse(c git.Connection) gitConnectionResponse {
	var exp *time.Time
	if c.TokenExpiresAt != nil {
		t := c.TokenExpiresAt.UTC()
		exp = &t
	}
	return gitConnectionResponse{
		ID: c.ID.String(), Provider: string(c.Provider), Name: c.Name, APIURL: c.APIURL,
		AccountLogin: c.AccountLogin, Status: string(c.Status), TokenExpiresAt: exp,
		TokenExpiring: c.TokenExpiringAt(h.now()), LastVerifiedAt: c.LastVerifiedAt.UTC(),
		LastError: c.LastError, CreatedAt: c.CreatedAt.UTC(), UpdatedAt: c.UpdatedAt.UTC(),
	}
}

type listResponse[T any] struct {
	Items []T `json:"items"`
}

type pageResponse[T any] struct {
	Items []T `json:"items"`
	// NextPage is null on the last page.
	NextPage *int `json:"next_page"`
}

func newPageResponse[T any](items []T, next int) pageResponse[T] {
	if items == nil {
		items = []T{}
	}
	r := pageResponse[T]{Items: items}
	if next > 0 {
		r.NextPage = &next
	}
	return r
}

func (h *gitConnectionHandlers) list(c *gin.Context) {
	conns, err := h.svc.List(c.Request.Context(), principal(c))
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	out := listResponse[gitConnectionResponse]{Items: make([]gitConnectionResponse, 0, len(conns))}
	for _, conn := range conns {
		out.Items = append(out.Items, h.toResponse(conn))
	}
	c.JSON(http.StatusOK, out)
}

type createGitConnectionRequest struct {
	Provider string `json:"provider"`
	Name     string `json:"name"`
	APIURL   string `json:"api_url"`
	Token    string `json:"token"`
}

func (h *gitConnectionHandlers) create(c *gin.Context) {
	var req createGitConnectionRequest
	if !bindJSON(c, h.logger, &req) {
		return
	}
	conn, err := h.svc.Create(c.Request.Context(), principal(c), gitconn.CreateInput(req))
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	c.Header("Location", "/api/v1/git-connections/"+conn.ID.String())
	c.JSON(http.StatusCreated, h.toResponse(conn))
}

func (h *gitConnectionHandlers) get(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	h.respond(c, http.StatusOK)(h.svc.Get(c.Request.Context(), principal(c), id))
}

func (h *gitConnectionHandlers) update(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if !bindJSON(c, h.logger, &req) {
		return
	}
	h.respond(c, http.StatusOK)(h.svc.Rename(c.Request.Context(), principal(c), id, req.Name))
}

func (h *gitConnectionHandlers) replaceToken(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	var req struct {
		Token string `json:"token"`
	}
	if !bindJSON(c, h.logger, &req) {
		return
	}
	h.respond(c, http.StatusOK)(h.svc.ReplaceToken(c.Request.Context(), principal(c), id, req.Token))
}

func (h *gitConnectionHandlers) verify(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	h.respond(c, http.StatusOK)(h.svc.Verify(c.Request.Context(), principal(c), id))
}

func (h *gitConnectionHandlers) remove(c *gin.Context) {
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

type repositoryResponse struct {
	ExternalID    string    `json:"external_id"`
	FullName      string    `json:"full_name"`
	DefaultBranch string    `json:"default_branch"`
	WebURL        string    `json:"web_url"`
	Private       bool      `json:"private"`
	UpdatedAt     time.Time `json:"updated_at"`
}

func (h *gitConnectionHandlers) repositories(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	page, ok := pageParams(c, h.logger)
	if !ok {
		return
	}
	res, err := h.svc.ListRepositories(c.Request.Context(), principal(c), id, page)
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	items := make([]repositoryResponse, 0, len(res.Items))
	for _, r := range res.Items {
		items = append(items, repositoryResponse{
			ExternalID: r.ExternalID, FullName: r.FullName, DefaultBranch: r.DefaultBranch,
			WebURL: r.WebURL, Private: r.Private, UpdatedAt: r.UpdatedAt.UTC(),
		})
	}
	c.JSON(http.StatusOK, newPageResponse(items, res.NextPage))
}

type branchResponse struct {
	Name      string `json:"name"`
	CommitSHA string `json:"commit_sha"`
	Protected bool   `json:"protected"`
}

func (h *gitConnectionHandlers) branches(c *gin.Context) {
	id, ok := pathID(c, h.logger)
	if !ok {
		return
	}
	page, ok := pageParams(c, h.logger)
	if !ok {
		return
	}
	res, err := h.svc.ListBranches(c.Request.Context(), principal(c), id, c.Param("repo"), page)
	if err != nil {
		writeError(c, h.logger, err)
		return
	}
	items := make([]branchResponse, 0, len(res.Items))
	for _, b := range res.Items {
		items = append(items, branchResponse{Name: b.Name, CommitSHA: b.CommitSHA, Protected: b.Protected})
	}
	c.JSON(http.StatusOK, newPageResponse(items, res.NextPage))
}

// respond writes the connection or the error.
func (h *gitConnectionHandlers) respond(c *gin.Context, status int) func(git.Connection, error) {
	return func(conn git.Connection, err error) {
		if err != nil {
			writeError(c, h.logger, err)
			return
		}
		c.JSON(status, h.toResponse(conn))
	}
}

// pathID parses the :id path parameter; a malformed ID is a 404.
func pathID(c *gin.Context, logger *slog.Logger) (uuid.UUID, bool) {
	return pathUUID(c, logger, "id")
}

func pathUUID(c *gin.Context, logger *slog.Logger, name string) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param(name))
	if err != nil {
		writeError(c, logger, apperror.New(apperror.KindNotFound, "Ressource introuvable."))
		return uuid.Nil, false
	}
	return id, true
}

// pageParams reads ?page and ?per_page (both optional, positive).
func pageParams(c *gin.Context, logger *slog.Logger) (git.PageRequest, bool) {
	var p git.PageRequest
	var details []apperror.Detail
	for _, f := range []struct {
		name string
		dst  *int
		max  int
	}{{"page", &p.Page, 100000}, {"per_page", &p.PerPage, git.MaxPerPage}} {
		raw, present := c.GetQuery(f.name)
		if !present {
			continue
		}
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > f.max {
			details = append(details, apperror.Detail{Field: f.name, Message: "Entier attendu entre 1 et " + strconv.Itoa(f.max) + "."})
			continue
		}
		*f.dst = n
	}
	if len(details) > 0 {
		writeError(c, logger, apperror.New(apperror.KindValidation, "Les paramètres de pagination sont invalides.", details...))
		return git.PageRequest{}, false
	}
	return p.Normalize(), true
}

// principal returns the authorization principal of an authenticated request.
func principal(c *gin.Context) authz.Principal {
	return authz.PrincipalOf(identity(c).User)
}
