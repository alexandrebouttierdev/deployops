package cmdexec

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type collector struct {
	mu    sync.Mutex
	lines []string
}

func (c *collector) sink(stream, line string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lines = append(c.lines, stream+":"+line)
}

func TestRunStreamsBothOutputs(t *testing.T) {
	var c collector
	err := Run(context.Background(), Command{Name: "sh", Args: []string{"-c", "echo out; echo err >&2; printf 'no newline'"}}, c.sink)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(c.lines, "|")
	for _, want := range []string{"stdout:out", "stderr:err", "stdout:no newline"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
}

func TestExitErrorKeepsStderrTail(t *testing.T) {
	err := Run(context.Background(), Command{Name: "sh", Args: []string{"-c", "echo boom >&2; exit 3"}}, nil)
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != 3 || exitErr.Tail[0] != "boom" {
		t.Fatalf("error = %#v", err)
	}
}

func TestEnvironmentIsNotInherited(t *testing.T) {
	t.Setenv("DEPLOYOPS_ENCRYPTION_KEY", "must-not-leak")
	t.Setenv("DOCKER_HOST", "unix:///tmp/test.sock")
	out, err := Output(context.Background(), Command{Name: "sh", Args: []string{"-c", "env"}, Env: []string{"EXTRA=1"}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "must-not-leak") {
		t.Fatal("Worker secrets must not reach child processes")
	}
	if !strings.Contains(out, "DOCKER_HOST=unix:///tmp/test.sock") || !strings.Contains(out, "EXTRA=1") {
		t.Fatalf("allow-listed and explicit variables must be passed: %s", out)
	}
}

func TestCancelStopsProcessGroup(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	// The child sleeps in a subshell: the whole group must be signalled.
	err := Run(ctx, Command{Name: "sh", Args: []string{"-c", "(sleep 30); echo never"}}, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("cancellation must stop the process group promptly")
	}
}

func TestLongLinesAreCut(t *testing.T) {
	var c collector
	err := Run(context.Background(), Command{Name: "sh", Args: []string{"-c", "head -c 200000 /dev/zero | tr '\\0' x; echo; echo after"}}, c.sink)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.lines) != 2 || len(c.lines[0]) != len("stdout:")+maxLine || c.lines[1] != "stdout:after" {
		t.Fatalf("lines = %d, first %d bytes", len(c.lines), len(c.lines[0]))
	}
}
