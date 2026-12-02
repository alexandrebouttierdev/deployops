//go:build docker

package docker

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// These tests need a Docker daemon and the builder created by
// `make builder`. Run them with: go test -tags docker ./internal/infrastructure/docker/

func testClient(t *testing.T) Client {
	t.Helper()
	c := Client{Builder: os.Getenv("DEPLOYOPS_TEST_BUILDER")}
	if c.Builder == "" {
		c.Builder = "deployops"
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := c.CheckBuilder(ctx); err != nil {
		t.Fatalf("builder unavailable (run make builder): %v", err)
	}
	return c
}

type lines struct {
	mu  sync.Mutex
	all []string
}

func (l *lines) sink(stream, line string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.all = append(l.all, stream+": "+line)
}

func (l *lines) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.all, "\n")
}

// app is a tiny HTTP server: it serves its environment variables.
const dockerfile = `FROM busybox:1.37
COPY nonce /nonce
RUN if [ -S /var/run/docker.sock ]; then echo "SOCKET-$((40+2))"; exit 1; fi; echo "NO-SOCKET-$((40+2))"
COPY index.html /www/index.html
CMD ["sh", "-c", "env > /www/env.txt && exec httpd -f -p 8080 -h /www"]
`

func TestBuildDeployAndCleanUp(t *testing.T) {
	c := testClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	dir := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte(dockerfile), 0o644))
	must(os.WriteFile(filepath.Join(dir, "index.html"), []byte("ok\n"), 0o644))
	// A unique file before the RUN step defeats the build cache.
	must(os.WriteFile(filepath.Join(dir, "nonce"), []byte(fmt.Sprint(time.Now().UnixNano())), 0o644))

	repo := "deployops/it-" + fmt.Sprint(time.Now().UnixNano())
	var buildLog lines
	id, err := c.Build(ctx, BuildRequest{ContextDir: dir, Dockerfile: "Dockerfile", Tag: repo + ":v1", Labels: map[string]string{"io.deployops.test": "1"}}, buildLog.sink)
	if err != nil {
		t.Fatalf("build: %v\n%s", err, buildLog.text())
	}
	if !imageIDPattern.MatchString(id) {
		t.Fatalf("image ID = %q", id)
	}
	// The markers are computed by the shell: they only appear when the
	// RUN step really executes (the step text itself is also logged).
	if strings.Contains(buildLog.text(), "SOCKET-42") && !strings.Contains(buildLog.text(), "NO-SOCKET-42") {
		t.Fatal("the build must not see the Docker socket")
	}
	if !strings.Contains(buildLog.text(), "NO-SOCKET-42") {
		t.Fatalf("the socket probe did not run:\n%s", buildLog.text())
	}
	t.Cleanup(func() { _ = c.RemoveImage(context.Background(), id) })

	project := "dop-it-" + fmt.Sprint(time.Now().UnixNano()%1_000_000)
	compose, err := Render(ComposeSpec{Project: project, Image: id, EnvKeys: []string{"GREETING", "PATH_LIKE"}, Labels: map[string]string{"io.deployops.test": "1"}})
	if err != nil {
		t.Fatal(err)
	}
	var upLog lines
	t.Cleanup(func() { _ = c.Down(context.Background(), project, nil) })
	err = c.Up(ctx, UpRequest{
		Dir: filepath.Join(t.TempDir(), project), Project: project, Compose: compose,
		Env:         ComposeEnv(map[string]string{"GREETING": "bonjour $HOME ${PATH}", "PATH_LIKE": "/x"}),
		WaitTimeout: time.Minute,
	}, upLog.sink)
	if err != nil {
		t.Fatalf("up: %v\n%s", err, upLog.text())
	}

	ct, err := c.AppContainer(ctx, project)
	if err != nil || ct.State != "running" || ct.IP == "" {
		t.Fatalf("container = %+v, %v", ct, err)
	}

	body := httpGet(t, "http://"+ct.IP+":8080/env.txt")
	if !strings.Contains(body, "GREETING=bonjour $HOME ${PATH}") {
		t.Fatalf("variable values must reach the container verbatim (no interpolation):\n%s", body)
	}
	if strings.Contains(body, "DOPENV_") {
		t.Fatal("the namespaced compose variables must not reach the container")
	}

	var logLines lines
	if err := c.Logs(ctx, ct.ID, 10, logLines.sink); err != nil {
		t.Fatal(err)
	}

	images, err := c.Images(ctx, repo)
	if err != nil || len(images) != 1 || images[0].Ref != repo+":v1" || images[0].ID != id || time.Since(images[0].Created) > time.Hour {
		t.Fatalf("images = %+v, %v", images, err)
	}
	// The image is used by the running container: removal is refused,
	// never forced (ADR-009 retention).
	if err := c.RemoveImage(ctx, repo+":v1"); err == nil {
		t.Fatal("an image used by a container must not be removed")
	}
	if !c.ImageExists(ctx, id) {
		t.Fatal("the image must still exist")
	}

	// Once the project is down, the image can be removed.
	if err := c.Down(ctx, project, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.RemoveImage(ctx, repo+":v1"); err != nil {
		t.Fatalf("remove unused image: %v", err)
	}
	if c.ImageExists(ctx, id) {
		t.Fatal("the unused image must be gone")
	}
}

func httpGet(t *testing.T, url string) string {
	t.Helper()
	client := &http.Client{Timeout: 5 * time.Second}
	var lastErr error
	for range 20 {
		resp, err := client.Get(url)
		if err == nil {
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			return string(b)
		}
		lastErr = err
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatalf("GET %s: %v", url, lastErr)
	return ""
}
