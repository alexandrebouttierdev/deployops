// Package gitprovider implements the GitHub and GitLab REST clients behind
// the GitProvider port (ADR-006).
package gitprovider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"deployops/internal/domain/git"
)

const (
	requestTimeout  = 15 * time.Second
	maxResponseSize = 8 << 20
	userAgent       = "DeployOps"
)

// NewHTTPClient returns the HTTP client used by providers: bounded in time
// and refusing redirects to another host (which would carry the token).
func NewHTTPClient() *http.Client {
	return &http.Client{
		Timeout: requestTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("too many redirects")
			}
			if req.URL.Host != via[0].URL.Host || req.URL.Scheme != via[0].URL.Scheme {
				return fmt.Errorf("redirect to another origin refused: %s", req.URL.Host)
			}
			return nil
		},
	}
}

// New returns the client of kind for the API at apiURL, authenticated by
// token. hc may be nil.
func New(kind git.ProviderKind, apiURL string, token git.Token, hc *http.Client) (*Client, error) {
	base, err := url.Parse(strings.TrimRight(apiURL, "/"))
	if err != nil || base.Host == "" {
		return nil, fmt.Errorf("invalid api url %q", apiURL)
	}
	if hc == nil {
		hc = NewHTTPClient()
	}
	c := &Client{kind: kind, base: base, token: token, hc: hc}
	switch kind {
	case git.GitHub:
		c.api = github{c}
	case git.GitLab:
		c.api = gitlab{c}
	default:
		return nil, fmt.Errorf("unsupported provider %q", kind)
	}
	return c, nil
}

// Client talks to one provider API with one token.
type Client struct {
	kind  git.ProviderKind
	base  *url.URL
	token git.Token
	hc    *http.Client
	api   providerAPI
}

// providerAPI is implemented by each provider dialect.
type providerAPI interface {
	verify(ctx context.Context) (git.Account, error)
	listRepositories(ctx context.Context, p git.PageRequest) (git.Page[git.Repository], error)
	getRepository(ctx context.Context, id string) (git.Repository, error)
	listBranches(ctx context.Context, repoID string, p git.PageRequest) (git.Page[git.Branch], error)
	getCommit(ctx context.Context, repoID, ref string) (git.Commit, error)
	authorize(req *http.Request)
	cloneUsername() string
}

// Verify returns the account behind the token.
func (c *Client) Verify(ctx context.Context) (git.Account, error) { return c.api.verify(ctx) }

// ListRepositories lists repositories the token can read.
func (c *Client) ListRepositories(ctx context.Context, p git.PageRequest) (git.Page[git.Repository], error) {
	return c.api.listRepositories(ctx, p.Normalize())
}

// GetRepository returns one repository by its provider identifier.
func (c *Client) GetRepository(ctx context.Context, id string) (git.Repository, error) {
	if !numericID.MatchString(id) {
		return git.Repository{}, git.ErrNotFound
	}
	return c.api.getRepository(ctx, id)
}

// ListBranches lists the branches of a repository.
func (c *Client) ListBranches(ctx context.Context, repoID string, p git.PageRequest) (git.Page[git.Branch], error) {
	if !numericID.MatchString(repoID) {
		return git.Page[git.Branch]{}, git.ErrNotFound
	}
	return c.api.listBranches(ctx, repoID, p.Normalize())
}

// GetCommit resolves ref (branch, tag or SHA) to a commit.
func (c *Client) GetCommit(ctx context.Context, repoID, ref string) (git.Commit, error) {
	if !numericID.MatchString(repoID) || !validRef(ref) {
		return git.Commit{}, git.ErrNotFound
	}
	return c.api.getCommit(ctx, repoID, ref)
}

// CloneCredentials returns the HTTPS basic-auth pair used to clone with
// the token (phase 3).
func (c *Client) CloneCredentials() (username string, password git.Token) {
	return c.api.cloneUsername(), c.token
}

var numericID = regexp.MustCompile(`^[1-9][0-9]{0,19}$`)

// validRef accepts Git reference names and SHAs, rejecting what could
// change the meaning of a URL path.
func validRef(ref string) bool {
	if ref == "" || len(ref) > 255 || strings.Contains(ref, "..") || strings.HasPrefix(ref, "/") {
		return false
	}
	for _, r := range ref {
		if r < 0x21 || r == 0x7f || strings.ContainsRune(`~^:?*[\`, r) {
			return false
		}
	}
	return true
}

// get performs an authenticated GET on path (relative to the API base,
// already escaped) and decodes the JSON body into dst.
func (c *Client) get(ctx context.Context, path string, query url.Values, dst any) (http.Header, error) {
	unescaped, err := url.PathUnescape(path)
	if err != nil {
		return nil, fmt.Errorf("invalid request path: %w", err)
	}
	u := *c.base
	u.Path = c.base.Path + unescaped
	u.RawPath = c.base.EscapedPath() + path
	u.RawQuery = query.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json")
	c.api.authorize(req)

	resp, err := c.hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %s: %v", git.ErrUnavailable, c.kind, redactURLError(err))
	}
	defer resp.Body.Close()

	if err := statusError(c.kind, resp); err != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return resp.Header, err
	}
	body := io.LimitReader(resp.Body, maxResponseSize+1)
	data, err := io.ReadAll(body)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: read response: %v", git.ErrUnavailable, c.kind, err)
	}
	if len(data) > maxResponseSize {
		return nil, fmt.Errorf("%w: %s: response larger than %d bytes", git.ErrUnavailable, c.kind, maxResponseSize)
	}
	if err := json.Unmarshal(data, dst); err != nil {
		return nil, fmt.Errorf("%w: %s: unexpected response: %v", git.ErrUnavailable, c.kind, err)
	}
	return resp.Header, nil
}

func statusError(kind git.ProviderKind, resp *http.Response) error {
	switch s := resp.StatusCode; {
	case s >= 200 && s < 300:
		return nil
	case s == http.StatusUnauthorized:
		return git.ErrInvalidCredentials
	case s == http.StatusTooManyRequests,
		s == http.StatusForbidden && resp.Header.Get("X-RateLimit-Remaining") == "0",
		s == http.StatusForbidden && resp.Header.Get("Retry-After") != "":
		return git.ErrRateLimited
	case s == http.StatusForbidden:
		return git.ErrAccessDenied
	case s == http.StatusNotFound:
		return git.ErrNotFound
	default:
		return fmt.Errorf("%w: %s answered %d", git.ErrUnavailable, kind, s)
	}
}

// redactURLError drops the query string from transport errors.
func redactURLError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		if u, perr := url.Parse(ue.URL); perr == nil {
			u.RawQuery = ""
			return &url.Error{Op: ue.Op, URL: u.String(), Err: ue.Err}
		}
	}
	var ne net.Error
	if errors.As(err, &ne) {
		return ne
	}
	return err
}

func itoa(n int) string { return strconv.Itoa(n) }

func pageQuery(p git.PageRequest) url.Values {
	return url.Values{"page": {itoa(p.Page)}, "per_page": {itoa(p.PerPage)}}
}
