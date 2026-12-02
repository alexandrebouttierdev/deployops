package gitprovider

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"deployops/internal/domain/git"
)

// gitlab implements the GitLab REST API v4 (gitlab.com and self-managed).
type gitlab struct{ c *Client }

func (g gitlab) authorize(req *http.Request) {
	req.Header.Set("Authorization", "Bearer "+g.c.token.Reveal())
}

func (gitlab) cloneUsername() string { return "oauth2" }

type glProject struct {
	ID                int64     `json:"id"`
	PathWithNamespace string    `json:"path_with_namespace"`
	DefaultBranch     string    `json:"default_branch"`
	HTTPURLToRepo     string    `json:"http_url_to_repo"`
	WebURL            string    `json:"web_url"`
	Visibility        string    `json:"visibility"`
	LastActivityAt    time.Time `json:"last_activity_at"`
}

func (p glProject) toDomain() git.Repository {
	return git.Repository{
		ExternalID:    strconv.FormatInt(p.ID, 10),
		FullName:      p.PathWithNamespace,
		DefaultBranch: p.DefaultBranch,
		CloneURL:      p.HTTPURLToRepo,
		WebURL:        p.WebURL,
		// Projects listed without visibility (simple=true) are treated as private.
		Private:   p.Visibility != "public",
		UpdatedAt: p.LastActivityAt,
	}
}

func (g gitlab) verify(ctx context.Context) (git.Account, error) {
	var u struct {
		ID       int64  `json:"id"`
		Username string `json:"username"`
	}
	if _, err := g.c.get(ctx, "/user", nil, &u); err != nil {
		return git.Account{}, err
	}
	acc := git.Account{ExternalID: strconv.FormatInt(u.ID, 10), Login: u.Username}

	// Expiry is optional information: older GitLab versions lack this
	// endpoint and some token types cannot read it.
	var self struct {
		ExpiresAt *string `json:"expires_at"`
	}
	_, err := g.c.get(ctx, "/personal_access_tokens/self", nil, &self)
	switch {
	case err == nil && self.ExpiresAt != nil:
		if t, perr := time.Parse(time.DateOnly, *self.ExpiresAt); perr == nil {
			t = t.UTC()
			acc.TokenExpiresAt = &t
		}
	case err == nil, errors.Is(err, git.ErrNotFound), errors.Is(err, git.ErrAccessDenied):
	default:
		return git.Account{}, err
	}
	return acc, nil
}

func (g gitlab) listRepositories(ctx context.Context, p git.PageRequest) (git.Page[git.Repository], error) {
	q := pageQuery(p)
	q.Set("membership", "true")
	q.Set("archived", "false")
	q.Set("order_by", "last_activity_at")
	var projects []glProject
	h, err := g.c.get(ctx, "/projects", q, &projects)
	if err != nil {
		return git.Page[git.Repository]{}, err
	}
	out := git.Page[git.Repository]{Items: make([]git.Repository, 0, len(projects)), NextPage: nextFromHeader(h)}
	for _, pr := range projects {
		out.Items = append(out.Items, pr.toDomain())
	}
	return out, nil
}

func (g gitlab) getRepository(ctx context.Context, id string) (git.Repository, error) {
	var p glProject
	if _, err := g.c.get(ctx, "/projects/"+id, nil, &p); err != nil {
		return git.Repository{}, err
	}
	return p.toDomain(), nil
}

func (g gitlab) listBranches(ctx context.Context, repoID string, p git.PageRequest) (git.Page[git.Branch], error) {
	var branches []struct {
		Name   string `json:"name"`
		Commit struct {
			ID string `json:"id"`
		} `json:"commit"`
		Protected bool `json:"protected"`
	}
	h, err := g.c.get(ctx, "/projects/"+repoID+"/repository/branches", pageQuery(p), &branches)
	if err != nil {
		return git.Page[git.Branch]{}, err
	}
	out := git.Page[git.Branch]{Items: make([]git.Branch, 0, len(branches)), NextPage: nextFromHeader(h)}
	for _, b := range branches {
		out.Items = append(out.Items, git.Branch{Name: b.Name, CommitSHA: b.Commit.ID, Protected: b.Protected})
	}
	return out, nil
}

func (g gitlab) getCommit(ctx context.Context, repoID, ref string) (git.Commit, error) {
	var c struct {
		ID            string    `json:"id"`
		Message       string    `json:"message"`
		AuthorName    string    `json:"author_name"`
		CommittedDate time.Time `json:"committed_date"`
		WebURL        string    `json:"web_url"`
	}
	if _, err := g.c.get(ctx, "/projects/"+repoID+"/repository/commits/"+url.PathEscape(ref), nil, &c); err != nil {
		return git.Commit{}, err
	}
	return git.Commit{SHA: c.ID, Message: c.Message, AuthorName: c.AuthorName, CommittedAt: c.CommittedDate.UTC(), WebURL: c.WebURL}, nil
}

// nextFromHeader reads GitLab's X-Next-Page (empty on the last page).
func nextFromHeader(h http.Header) int {
	n, _ := strconv.Atoi(h.Get("X-Next-Page"))
	return n
}
