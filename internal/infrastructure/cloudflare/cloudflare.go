// Package cloudflare is a minimal client of the Cloudflare v4 API: token
// verification, zone lookup and DNS records (ADR-011). The token is given
// per call, sent only in the Authorization header and never included in
// errors.
package cloudflare

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"deployops/internal/domain/dnsprovider"
)

// DefaultBaseURL is the public API.
const DefaultBaseURL = "https://api.cloudflare.com/client/v4"

// Client calls the Cloudflare API.
type Client struct {
	BaseURL string
	HTTP    *http.Client
}

// New returns a client for baseURL (DefaultBaseURL when empty).
func New(baseURL string) *Client {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	return &Client{BaseURL: strings.TrimSuffix(baseURL, "/"), HTTP: &http.Client{Timeout: 20 * time.Second}}
}

type envelope struct {
	Success bool `json:"success"`
	Errors  []struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"errors"`
	Result json.RawMessage `json:"result"`
}

// apiError carries the non-sensitive messages returned by Cloudflare.
type apiError struct {
	status   int
	messages []string
}

func (e *apiError) Error() string {
	if len(e.messages) == 0 {
		return fmt.Sprintf("cloudflare: status %d", e.status)
	}
	return fmt.Sprintf("cloudflare: status %d: %s", e.status, strings.Join(e.messages, "; "))
}

// maxMessage bounds messages echoed from the API.
const maxMessage = 200

func (c *Client) do(ctx context.Context, token, method, path string, query url.Values, body, out any) error {
	u := c.BaseURL + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, reader)
	if err != nil {
		return fmt.Errorf("cloudflare: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		// *url.Error includes the URL (no token: it is only in a header).
		return fmt.Errorf("cloudflare: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("cloudflare: read response: %w", err)
	}
	var env envelope
	decodeErr := json.Unmarshal(raw, &env)
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("%w: %w", dnsprovider.ErrUnauthorized, toAPIError(resp.StatusCode, env))
	}
	if resp.StatusCode >= 300 || decodeErr != nil || !env.Success {
		return toAPIError(resp.StatusCode, env)
	}
	if out != nil {
		if err := json.Unmarshal(env.Result, out); err != nil {
			return fmt.Errorf("cloudflare: decode result: %w", err)
		}
	}
	return nil
}

func toAPIError(status int, env envelope) *apiError {
	e := &apiError{status: status}
	for _, m := range env.Errors {
		msg := m.Message
		if len(msg) > maxMessage {
			msg = msg[:maxMessage]
		}
		e.messages = append(e.messages, fmt.Sprintf("%d %s", m.Code, msg))
	}
	return e
}

// IsNotFound reports a 404 from the API.
func IsNotFound(err error) bool {
	var e *apiError
	return errors.As(err, &e) && e.status == http.StatusNotFound
}

// VerifyToken checks that token is active.
func (c *Client) VerifyToken(ctx context.Context, token string) error {
	var res struct {
		Status string `json:"status"`
	}
	if err := c.do(ctx, token, http.MethodGet, "/user/tokens/verify", nil, nil, &res); err != nil {
		return err
	}
	if res.Status != "active" {
		return fmt.Errorf("%w: token status %q", dnsprovider.ErrUnauthorized, res.Status)
	}
	return nil
}

// FindZone returns the ID of the most specific active zone containing
// hostname (a wildcard is looked up through its base).
func (c *Client) FindZone(ctx context.Context, token, hostname string) (string, error) {
	name := strings.TrimPrefix(hostname, "*.")
	for {
		var zones []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		q := url.Values{"name": {name}, "status": {"active"}}
		if err := c.do(ctx, token, http.MethodGet, "/zones", q, nil, &zones); err != nil {
			return "", err
		}
		for _, z := range zones {
			if strings.EqualFold(z.Name, name) {
				return z.ID, nil
			}
		}
		_, parent, ok := strings.Cut(name, ".")
		if !ok || !strings.Contains(parent, ".") {
			return "", dnsprovider.ErrZoneNotFound
		}
		name = parent
	}
}

type record struct {
	ID      string `json:"id,omitempty"`
	Type    string `json:"type"`
	Name    string `json:"name"`
	Content string `json:"content"`
	TTL     int    `json:"ttl"`
	Proxied *bool  `json:"proxied,omitempty"`
	Comment string `json:"comment,omitempty"`
}

func toRecord(r dnsprovider.ProviderRecord) record {
	out := record{Type: r.Type, Name: r.Name, Content: r.Content, TTL: r.TTL, Comment: r.Comment}
	if out.TTL == 0 {
		out.TTL = 1 // automatic
	}
	if r.Type == "A" || r.Type == "AAAA" || r.Type == "CNAME" {
		p := r.Proxied
		out.Proxied = &p
	}
	return out
}

func fromRecord(r record) dnsprovider.ProviderRecord {
	return dnsprovider.ProviderRecord{
		ID: r.ID, Type: r.Type, Name: r.Name, Content: r.Content, TTL: r.TTL,
		Proxied: r.Proxied != nil && *r.Proxied, Comment: r.Comment,
	}
}

func zonePath(zoneID string, rest ...string) (string, error) {
	for _, p := range append([]string{zoneID}, rest...) {
		if p == "" || strings.ContainsAny(p, "/?#%") {
			return "", fmt.Errorf("cloudflare: invalid identifier %q", p)
		}
	}
	return "/zones/" + strings.Join(append([]string{zoneID, "dns_records"}, rest...), "/"), nil
}

// ListRecords returns the records of a type and name in a zone.
func (c *Client) ListRecords(ctx context.Context, token, zoneID, typ, name string) ([]dnsprovider.ProviderRecord, error) {
	path, err := zonePath(zoneID)
	if err != nil {
		return nil, err
	}
	var rs []record
	q := url.Values{"type": {typ}, "name": {name}, "per_page": {"100"}}
	if err := c.do(ctx, token, http.MethodGet, path, q, nil, &rs); err != nil {
		return nil, err
	}
	out := make([]dnsprovider.ProviderRecord, len(rs))
	for i, r := range rs {
		out[i] = fromRecord(r)
	}
	return out, nil
}

// CreateRecord creates a record.
func (c *Client) CreateRecord(ctx context.Context, token, zoneID string, r dnsprovider.ProviderRecord) (dnsprovider.ProviderRecord, error) {
	path, err := zonePath(zoneID)
	if err != nil {
		return dnsprovider.ProviderRecord{}, err
	}
	var out record
	if err := c.do(ctx, token, http.MethodPost, path, nil, toRecord(r), &out); err != nil {
		return dnsprovider.ProviderRecord{}, err
	}
	return fromRecord(out), nil
}

// UpdateRecord replaces the record r.ID.
func (c *Client) UpdateRecord(ctx context.Context, token, zoneID string, r dnsprovider.ProviderRecord) (dnsprovider.ProviderRecord, error) {
	path, err := zonePath(zoneID, r.ID)
	if err != nil {
		return dnsprovider.ProviderRecord{}, err
	}
	var out record
	if err := c.do(ctx, token, http.MethodPut, path, nil, toRecord(r), &out); err != nil {
		return dnsprovider.ProviderRecord{}, err
	}
	return fromRecord(out), nil
}

// DeleteRecord deletes a record; an already deleted one is not an error.
func (c *Client) DeleteRecord(ctx context.Context, token, zoneID, id string) error {
	path, err := zonePath(zoneID, id)
	if err != nil {
		return err
	}
	if err := c.do(ctx, token, http.MethodDelete, path, nil, nil, nil); err != nil && !IsNotFound(err) {
		return err
	}
	return nil
}
