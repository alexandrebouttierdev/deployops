package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"deployops/internal/infrastructure/cmdexec"
)

// Client runs the docker CLI (with the buildx and compose plugins).
type Client struct {
	// Bin is the docker binary, "docker" by default.
	Bin string
	// Builder is the buildx builder name (ADR-008).
	Builder string
}

func (c Client) bin() string {
	if c.Bin == "" {
		return "docker"
	}
	return c.Bin
}

func (c Client) run(ctx context.Context, sink cmdexec.Sink, env []string, args ...string) error {
	return cmdexec.Run(ctx, cmdexec.Command{Name: c.bin(), Args: args, Env: env}, sink)
}

func (c Client) output(ctx context.Context, args ...string) (string, error) {
	return cmdexec.Output(ctx, cmdexec.Command{Name: c.bin(), Args: args})
}

// CheckBuilder verifies that the dedicated builder answers.
func (c Client) CheckBuilder(ctx context.Context) error {
	if _, err := c.output(ctx, "buildx", "inspect", "--bootstrap", c.Builder); err != nil {
		return fmt.Errorf("builder %q unavailable: %w", c.Builder, err)
	}
	return nil
}

// EnsureBuilder registers the builder with the remote driver at addr
// (tcp://buildkitd:1234) unless buildx already knows it: the containerized
// Worker starts with an empty buildx configuration (ADR-014).
func (c Client) EnsureBuilder(ctx context.Context, addr string) error {
	if _, err := c.output(ctx, "buildx", "inspect", c.Builder); err == nil {
		return nil
	}
	if _, err := c.output(ctx, "buildx", "create", "--name", c.Builder, "--driver", "remote", addr); err != nil {
		return fmt.Errorf("create builder %q: %w", c.Builder, err)
	}
	return nil
}

// Ping verifies that the Docker daemon answers.
func (c Client) Ping(ctx context.Context) error {
	_, err := c.output(ctx, "version", "--format", "{{.Server.Version}}")
	return err
}

// BuildRequest describes an image build.
type BuildRequest struct {
	ContextDir string
	// Dockerfile is relative to ContextDir.
	Dockerfile string
	Tag        string
	Labels     map[string]string
}

var imageIDPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// Build builds req with the dedicated builder, loads the image into Docker
// and returns its immutable image ID. No build argument, secret, SSH agent
// or entitlement is ever passed (ADR-008).
func (c Client) Build(ctx context.Context, req BuildRequest, sink cmdexec.Sink) (string, error) {
	meta, err := os.CreateTemp("", "deployops-build-meta-*.json")
	if err != nil {
		return "", err
	}
	meta.Close()
	defer os.Remove(meta.Name())

	args := []string{
		"buildx", "build",
		"--builder", c.Builder,
		"--load",
		"--progress", "plain",
		"--provenance=false",
		"--metadata-file", meta.Name(),
		"--file", filepath.Join(req.ContextDir, req.Dockerfile),
		"--tag", req.Tag,
	}
	for _, k := range sortedKeys(req.Labels) {
		args = append(args, "--label", k+"="+req.Labels[k])
	}
	args = append(args, req.ContextDir)
	if err := c.run(ctx, sink, nil, args...); err != nil {
		return "", err
	}

	id, err := c.output(ctx, "image", "inspect", "--format", "{{.Id}}", req.Tag)
	if err != nil {
		return "", fmt.Errorf("inspect built image: %w", err)
	}
	id = strings.TrimSpace(id)
	if !imageIDPattern.MatchString(id) {
		return "", fmt.Errorf("unexpected image ID %q", id)
	}
	return id, nil
}

// ImageExists reports whether an image is present locally.
func (c Client) ImageExists(ctx context.Context, ref string) bool {
	_, err := c.output(ctx, "image", "inspect", "--format", "{{.Id}}", ref)
	return err == nil
}

// UpRequest describes a Compose deployment.
type UpRequest struct {
	// Dir receives compose.yaml; it is kept for later operations.
	Dir     string
	Project string
	Compose []byte
	// Env carries the variable values (see ComposeEnv).
	Env         []string
	WaitTimeout time.Duration
}

// Up writes the Compose file and starts or updates the project, waiting
// for its containers to be running (or healthy when they define a check).
func (c Client) Up(ctx context.Context, req UpRequest, sink cmdexec.Sink) error {
	if err := os.MkdirAll(req.Dir, 0o700); err != nil {
		return err
	}
	file := filepath.Join(req.Dir, "compose.yaml")
	if err := os.WriteFile(file, req.Compose, 0o600); err != nil {
		return err
	}
	wait := max(int(req.WaitTimeout.Seconds()), 1)
	return c.run(ctx, sink, req.Env,
		"compose", "--file", file, "--project-name", req.Project, "--project-directory", req.Dir,
		"up", "--detach", "--wait", "--wait-timeout", strconv.Itoa(wait), "--pull", "never", "--remove-orphans")
}

// Down removes a project's containers and network. Named volumes are kept,
// so retiring an application does not delete its data.
func (c Client) Down(ctx context.Context, project string, sink cmdexec.Sink) error {
	return c.run(ctx, sink, nil, "compose", "--project-name", project, "down", "--remove-orphans")
}

// Container is the state of the application container of a project.
type Container struct {
	ID           string
	State        string // running, exited, restarting…
	Health       string // healthy, unhealthy, starting or empty
	RestartCount int
	IP           string
}

// ErrNoContainer reports a project without application container.
var ErrNoContainer = errors.New("no application container")

// AppContainer returns the state of the "app" service container.
func (c Client) AppContainer(ctx context.Context, project string) (Container, error) {
	out, err := c.output(ctx, "ps", "--all", "--quiet",
		"--filter", "label=com.docker.compose.project="+project,
		"--filter", "label=com.docker.compose.service=app")
	if err != nil {
		return Container{}, err
	}
	ids := strings.Fields(out)
	if len(ids) == 0 {
		return Container{}, ErrNoContainer
	}
	raw, err := c.output(ctx, "container", "inspect", ids[0])
	if err != nil {
		return Container{}, err
	}
	var inspected []struct {
		ID           string `json:"Id"`
		RestartCount int
		State        struct {
			Status string
			Health *struct{ Status string }
		}
		NetworkSettings struct {
			Networks map[string]struct{ IPAddress string }
		}
	}
	if err := json.Unmarshal([]byte(raw), &inspected); err != nil || len(inspected) == 0 {
		return Container{}, fmt.Errorf("decode container: %w", err)
	}
	in := inspected[0]
	out2 := Container{ID: in.ID, State: in.State.Status, RestartCount: in.RestartCount}
	if in.State.Health != nil {
		out2.Health = in.State.Health.Status
	}
	if n, ok := in.NetworkSettings.Networks[project]; ok {
		out2.IP = n.IPAddress
	}
	return out2, nil
}

// Logs returns the last lines of the application container output.
func (c Client) Logs(ctx context.Context, containerID string, tail int, sink cmdexec.Sink) error {
	return c.run(ctx, sink, nil, "logs", "--tail", strconv.Itoa(tail), "--timestamps", containerID)
}

// Image is a local tagged image.
type Image struct {
	ID string
	// Ref is "repository:tag".
	Ref     string
	Created time.Time
}

// Images lists the local images matching a reference pattern
// (e.g. deployops/mon-api or deployops/*).
func (c Client) Images(ctx context.Context, pattern string) ([]Image, error) {
	out, err := c.output(ctx, "image", "ls", "--no-trunc", "--format", "{{.ID}} {{.Repository}}:{{.Tag}} {{.CreatedAt}}", pattern)
	if err != nil {
		return nil, err
	}
	var images []Image
	for line := range strings.Lines(out) {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		img := Image{ID: f[0], Ref: f[1]}
		if len(f) > 2 {
			// e.g. "2026-12-02 07:30:00 +0000 UTC"
			if t, err := time.Parse("2006-01-02 15:04:05 -0700 MST", strings.Join(f[2:], " ")); err == nil {
				img.Created = t
			}
		}
		images = append(images, img)
	}
	return images, nil
}

// RemoveImage deletes a tag (or an image by ID). It never forces: an image
// used by a container is kept.
func (c Client) RemoveImage(ctx context.Context, ref string) error {
	_, err := c.output(ctx, "image", "rm", ref)
	return err
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

var containerNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

// ConnectNetwork attaches container to network (ADR-010). It is
// idempotent, and a no-op while the network does not exist (application
// never deployed).
func (c Client) ConnectNetwork(ctx context.Context, network, container string) error {
	if !projectPattern.MatchString(network) || !containerNamePattern.MatchString(container) {
		return fmt.Errorf("invalid network %q or container %q", network, container)
	}
	if _, err := c.output(ctx, "network", "inspect", "--format", "{{.Name}}", network); err != nil {
		return nil //nolint:nilerr // no such network yet: nothing to attach
	}
	raw, err := c.output(ctx, "container", "inspect", "--format", "{{json .NetworkSettings.Networks}}", container)
	if err != nil {
		return fmt.Errorf("inspect %s: %w", container, err)
	}
	var networks map[string]json.RawMessage
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &networks); err != nil {
		return fmt.Errorf("decode networks of %s: %w", container, err)
	}
	if _, ok := networks[network]; ok {
		return nil
	}
	_, err = c.output(ctx, "network", "connect", network, container)
	return err
}

// DisconnectNetwork detaches container from network, if attached.
func (c Client) DisconnectNetwork(ctx context.Context, network, container string) error {
	if !projectPattern.MatchString(network) || !containerNamePattern.MatchString(container) {
		return fmt.Errorf("invalid network %q or container %q", network, container)
	}
	raw, err := c.output(ctx, "container", "inspect", "--format", "{{json .NetworkSettings.Networks}}", container)
	if err != nil {
		return nil //nolint:nilerr // no Traefik container: nothing to detach
	}
	var networks map[string]json.RawMessage
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &networks); err != nil {
		return fmt.Errorf("decode networks of %s: %w", container, err)
	}
	if _, ok := networks[network]; !ok {
		return nil
	}
	_, err = c.output(ctx, "network", "disconnect", network, container)
	return err
}
