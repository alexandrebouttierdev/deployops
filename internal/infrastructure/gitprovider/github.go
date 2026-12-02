package gitprovider

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"deployops/internal/domain/git"
)

// github implements the GitHub REST API (github.com and Enterprise Server).
type github struct{ c *Client }

func (g github) authorize(req *http.Request) {
	req.Header.Set("Authorization", "Bearer "+g.c.token.Reveal())
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
}

func (github) cloneUsername() string { return "x-access-token" }

type ghUser struct {
	ID    int64  `json:"id"`
	Login string `json:"login"`
}

type ghRepo struct {
	ID            int64     `json:"id"`
	FullName      string    `json:"full_name"`
	DefaultBranch string    `json:"default_branch"`
	CloneURL      string    `json:"clone_url"`
	HTMLURL       string    `json:"html_url"`
	Private       bool      `json:"private"`
	UpdatedAt     time.Time `json:"updated_at"`
}

func (r ghRepo) toDomain() git.Repository {
	return git.Repository{
		ExternalID:    strconv.FormatInt(r.ID, 10),
		FullName:      r.FullName,
		DefaultBranch: r.DefaultBranch,
		CloneURL:      r.CloneURL,
		WebURL:        r.HTMLURL,
		Private:       r.Private,
		UpdatedAt:     r.UpdatedAt,
	}
}

// ghExpiryLayout is the format of github-authentication-token-expiration.
const ghExpiryLayout = "2006-01-02 15:04:05 MST"

func (g github) verify(ctx context.Context) (git.Account, error) {
	var u ghUser
	h, err := g.c.get(ctx, "/user", nil, &u)
	if err != nil {
		return git.Account{}, err
	}
	acc := git.Account{ExternalID: strconv.FormatInt(u.ID, 10), Login: u.Login}
	if raw := h.Get("github-authentication-token-expiration"); raw != "" {
		if t, err := time.Parse(ghExpiryLayout, raw); err == nil {
			t = t.UTC()
			acc.TokenExpiresAt = &t
		}
	}
	return acc, nil
}

func (g github) listRepositories(ctx context.Context, p git.PageRequest) (git.Page[git.Repository], error) {
	q := pageQuery(p)
	q.Set("sort", "updated")
	q.Set("affiliation", "owner,collaborator,organization_member")
	var repos []ghRepo
	h, err := g.c.get(ctx, "/user/repos", q, &repos)
	if err != nil {
		return git.Page[git.Repository]{}, err
	}
	out := git.Page[git.Repository]{Items: make([]git.Repository, 0, len(repos)), NextPage: nextFromLink(h.Get("Link"))}
	for _, r := range repos {
		out.Items = append(out.Items, r.toDomain())
	}
	return out, nil
}

func (g github) getRepository(ctx context.Context, id string) (git.Repository, error) {
	var r ghRepo
	if _, err := g.c.get(ctx, "/repositories/"+id, nil, &r); err != nil {
		return git.Repository{}, err
	}
	return r.toDomain(), nil
}

func (g github) listBranches(ctx context.Context, repoID string, p git.PageRequest) (git.Page[git.Branch], error) {
	var branches []struct {
		Name   string `json:"name"`
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
		Protected bool `json:"protected"`
	}
	h, err := g.c.get(ctx, "/repositories/"+repoID+"/branches", pageQuery(p), &branches)
	if err != nil {
		return git.Page[git.Branch]{}, err
	}
	out := git.Page[git.Branch]{Items: make([]git.Branch, 0, len(branches)), NextPage: nextFromLink(h.Get("Link"))}
	for _, b := range branches {
		out.Items = append(out.Items, git.Branch{Name: b.Name, CommitSHA: b.Commit.SHA, Protected: b.Protected})
	}
	return out, nil
}

func (g github) getCommit(ctx context.Context, repoID, ref string) (git.Commit, error) {
	var c struct {
		SHA     string `json:"sha"`
		HTMLURL string `json:"html_url"`
		Commit  struct {
			Message   string `json:"message"`
			Committer struct {
				Date time.Time `json:"date"`
			} `json:"committer"`
			Author struct {
				Name string `json:"name"`
			} `json:"author"`
		} `json:"commit"`
	}
	if _, err := g.c.get(ctx, "/repositories/"+repoID+"/commits/"+url.PathEscape(ref), nil, &c); err != nil {
		return git.Commit{}, err
	}
	return git.Commit{
		SHA: c.SHA, Message: c.Commit.Message, AuthorName: c.Commit.Author.Name,
		CommittedAt: c.Commit.Committer.Date.UTC(), WebURL: c.HTMLURL,
	}, nil
}

var linkNext = regexp.MustCompile(`<([^>]+)>;\s*rel="next"`)

// nextFromLink extracts the next page number from a GitHub Link header.
func nextFromLink(link string) int {
	for part := range strings.SplitSeq(link, ",") {
		m := linkNext.FindStringSubmatch(part)
		if m == nil {
			continue
		}
		u, err := url.Parse(m[1])
		if err != nil {
			return 0
		}
		n, _ := strconv.Atoi(u.Query().Get("page"))
		return n
	}
	return 0
}
