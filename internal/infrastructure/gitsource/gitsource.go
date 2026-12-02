// Package gitsource fetches the exact commit to build (ADR-008). The token
// reaches git through its environment (GIT_CONFIG_*), never through the
// command line or the URL, and git ignores system and user configuration.
package gitsource

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strconv"

	"deployops/internal/infrastructure/cmdexec"
)

// Request describes a fetch.
type Request struct {
	// CloneURL is the HTTPS URL of the repository (file:// in tests).
	CloneURL  string
	Username  string
	Token     string
	CommitSHA string
	// Dir is an empty directory receiving the working tree.
	Dir string
}

// Git fetches sources with the git CLI.
type Git struct {
	Bin string
	// AllowFile accepts file:// URLs (tests only).
	AllowFile bool
}

var shaPattern = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// ErrInvalidRequest reports a request refused before running git.
var ErrInvalidRequest = errors.New("invalid source request")

// Fetch checks out CommitSHA of the repository into req.Dir.
func (g Git) Fetch(ctx context.Context, req Request, sink cmdexec.Sink) error {
	if !shaPattern.MatchString(req.CommitSHA) {
		return fmt.Errorf("%w: commit %q is not a full SHA", ErrInvalidRequest, req.CommitSHA)
	}
	u, err := url.Parse(req.CloneURL)
	allowed := "https"
	if g.AllowFile {
		allowed = "https:file"
	}
	switch {
	case err != nil, u.User != nil, u.RawQuery != "", u.Fragment != "":
		return fmt.Errorf("%w: clone URL", ErrInvalidRequest)
	case u.Scheme != "https" && !(g.AllowFile && u.Scheme == "file"):
		return fmt.Errorf("%w: clone URL scheme %q", ErrInvalidRequest, u.Scheme)
	}

	home, err := os.MkdirTemp("", "deployops-git-home-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(home)

	// Configuration given through the environment: no hooks, no credential
	// helper, and the token as an HTTP header when there is one.
	config := [][2]string{{"core.hooksPath", "/dev/null"}, {"credential.helper", ""}}
	if req.Token != "" {
		basic := base64.StdEncoding.EncodeToString([]byte(req.Username + ":" + req.Token))
		config = append(config, [2]string{"http.extraHeader", "Authorization: Basic " + basic})
	}
	env := []string{
		"HOME=" + home,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ASKPASS=/bin/false",
		"GIT_ALLOW_PROTOCOL=" + allowed,
		"GIT_CONFIG_COUNT=" + strconv.Itoa(len(config)),
	}
	for i, kv := range config {
		env = append(env, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, kv[0]), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, kv[1]))
	}

	bin := g.Bin
	if bin == "" {
		bin = "git"
	}
	run := func(args ...string) error {
		return cmdexec.Run(ctx, cmdexec.Command{Name: bin, Args: args, Env: env, Dir: req.Dir}, sink)
	}
	steps := [][]string{
		{"init", "--quiet", "."},
		{"remote", "add", "origin", req.CloneURL},
		{"fetch", "--quiet", "--depth", "1", "--no-tags", "origin", req.CommitSHA},
		{"-c", "advice.detachedHead=false", "checkout", "--quiet", "FETCH_HEAD"},
	}
	for _, args := range steps {
		if err := run(args...); err != nil {
			return fmt.Errorf("git %s: %w", args[0], err)
		}
	}
	return nil
}
