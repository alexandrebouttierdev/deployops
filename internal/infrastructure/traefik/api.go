package traefik

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// APIChecker reads Traefik's API (private entrypoint, ADR-010) to confirm
// that activated routers are enabled.
type APIChecker struct {
	BaseURL string
	Client  *http.Client
	// Wait bounds how long a router may take to appear (file watch and
	// provider throttling); Poll is the interval between reads.
	Wait, Poll time.Duration
}

// NewAPIChecker returns a checker for the API at baseURL.
func NewAPIChecker(baseURL string) *APIChecker {
	return &APIChecker{
		BaseURL: strings.TrimSuffix(baseURL, "/"),
		Client:  &http.Client{Timeout: 5 * time.Second},
		Wait:    15 * time.Second,
		Poll:    500 * time.Millisecond,
	}
}

type routerState struct {
	Status string   `json:"status"`
	Error  []string `json:"error"`
}

// CheckRouters waits until every router is known to Traefik and enabled.
func (c *APIChecker) CheckRouters(ctx context.Context, routers []string) error {
	ctx, cancel := context.WithTimeout(ctx, c.Wait)
	defer cancel()
	pending := routers
	for {
		var missing []string
		for _, name := range pending {
			st, found, err := c.router(ctx, name)
			if err != nil {
				return err
			}
			switch {
			case !found:
				missing = append(missing, name)
			case st.Status != "enabled":
				return fmt.Errorf("%w: router %s is %s: %s", ErrRejected, name, st.Status, strings.Join(st.Error, "; "))
			}
		}
		if len(missing) == 0 {
			return nil
		}
		pending = missing
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: routers not loaded: %s", ErrRejected, strings.Join(missing, ", "))
		case <-time.After(c.Poll):
		}
	}
}

func (c *APIChecker) router(ctx context.Context, name string) (routerState, bool, error) {
	var st routerState
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		c.BaseURL+"/api/http/routers/"+url.PathEscape(name+"@file"), nil)
	if err != nil {
		return st, false, err
	}
	resp, err := c.Client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return st, false, nil // reported as missing by the caller
		}
		return st, false, fmt.Errorf("traefik api: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return st, false, nil
	default:
		return st, false, fmt.Errorf("traefik api: status %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&st); err != nil {
		return st, false, fmt.Errorf("traefik api: %w", err)
	}
	return st, true, nil
}

// ErrUnavailable is returned by Ping when the API does not answer.
var ErrUnavailable = errors.New("traefik api unavailable")

// Ping checks that the API answers.
func (c *APIChecker) Ping(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/api/version", nil)
	if err != nil {
		return err
	}
	resp, err := c.Client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: status %d", ErrUnavailable, resp.StatusCode)
	}
	return nil
}
