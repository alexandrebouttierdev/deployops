// Package httpprobe checks the HTTP endpoint of a deployed container.
package httpprobe

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Prober issues GET requests and accepts 2xx and 3xx answers. Redirects
// are not followed: the container itself must answer.
type Prober struct {
	client *http.Client
}

// New returns a prober whose single request lasts at most timeout.
func New(timeout time.Duration) *Prober {
	return &Prober{client: &http.Client{
		Timeout: timeout,
		// Containers are on local Docker networks: no proxy.
		Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}
}

// Probe performs one check.
func (p *Prober) Probe(ctx context.Context, url string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "DeployOps-HealthCheck")
	resp, err := p.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}
