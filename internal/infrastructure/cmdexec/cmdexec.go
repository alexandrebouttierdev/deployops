// Package cmdexec runs external tools (git, docker) for the pipeline. A
// command never inherits the Worker environment, which holds secrets such
// as the encryption key: it only receives a small allow-list plus what the
// caller passes explicitly.
package cmdexec

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Sink receives output lines; stream is "stdout" or "stderr".
type Sink func(stream, line string)

// Discard ignores output.
func Discard(string, string) {}

// Command describes one process.
type Command struct {
	Name string
	Args []string
	// Env is added to the allow-listed environment.
	Env []string
	Dir string
}

// inherited lists the variables passed through from the Worker: tool
// location, Docker client settings and outbound proxy/CA settings.
var inherited = []string{
	"PATH", "HOME", "TMPDIR", "LANG",
	"DOCKER_HOST", "DOCKER_CONFIG", "DOCKER_CONTEXT", "DOCKER_CERT_PATH", "DOCKER_TLS_VERIFY", "BUILDX_CONFIG",
	"HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy", "SSL_CERT_FILE", "SSL_CERT_DIR",
}

// stopGrace is how long a cancelled process gets before SIGKILL.
const stopGrace = 10 * time.Second

// maxLine bounds one output line; longer lines are cut.
const maxLine = 64 << 10

// ExitError is returned when the process exits with a non-zero status.
type ExitError struct {
	Name string
	Code int
	// Tail holds the last stderr lines, for error summaries.
	Tail []string
}

func (e *ExitError) Error() string {
	return fmt.Sprintf("%s exited with status %d", e.Name, e.Code)
}

// Run executes c, streaming its output to sink, and waits for it. When ctx
// is cancelled the whole process group receives SIGTERM, then SIGKILL.
func Run(ctx context.Context, c Command, sink Sink) error {
	if sink == nil {
		sink = Discard
	}
	cmd := exec.CommandContext(ctx, c.Name, c.Args...)
	cmd.Dir = c.Dir
	cmd.Env = environment(c.Env)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		// Negative PID: signal the whole group (docker CLI plugins, git helpers).
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
	}
	cmd.WaitDelay = stopGrace

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s: %w", c.Name, err)
	}

	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		tail []string
	)
	emit := func(stream string) func(string) {
		return func(line string) {
			mu.Lock()
			defer mu.Unlock()
			if stream == "stderr" {
				tail = append(tail, line)
				if len(tail) > 20 {
					tail = tail[1:]
				}
			}
			sink(stream, line)
		}
	}
	wg.Add(2)
	go func() { defer wg.Done(); readLines(stdout, emit("stdout")) }()
	go func() { defer wg.Done(); readLines(stderr, emit("stderr")) }()
	wg.Wait()

	err = cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return &ExitError{Name: c.Name, Code: exitErr.ExitCode(), Tail: tail}
	}
	return err
}

// Output runs c and returns its standard output.
func Output(ctx context.Context, c Command) (string, error) {
	var b strings.Builder
	err := Run(ctx, c, func(stream, line string) {
		if stream == "stdout" {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	})
	return b.String(), err
}

func environment(extra []string) []string {
	env := make([]string, 0, len(inherited)+len(extra))
	for _, name := range inherited {
		if v, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+v)
		}
	}
	return append(env, extra...)
}

func readLines(r io.Reader, emit func(string)) {
	br := bufio.NewReaderSize(r, 32<<10)
	var line []byte
	for {
		chunk, isPrefix, err := br.ReadLine()
		if len(chunk) > 0 && len(line) < maxLine {
			line = append(line, chunk[:min(len(chunk), maxLine-len(line))]...)
		}
		if err != nil {
			if len(line) > 0 {
				emit(string(line))
			}
			return
		}
		if !isPrefix {
			emit(strings.TrimRight(string(line), "\r"))
			line = line[:0]
		}
	}
}
