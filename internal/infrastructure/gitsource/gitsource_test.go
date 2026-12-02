package gitsource

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// newRepo creates a bare repository with two commits and returns its
// file:// URL and the SHA of both commits.
func newRepo(t *testing.T) (string, string, string) {
	t.Helper()
	root := t.TempDir()
	work := filepath.Join(root, "work")
	bare := filepath.Join(root, "repo.git")
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com", "GIT_CONFIG_GLOBAL=/dev/null")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	git(work, "init", "--quiet", "-b", "main")
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(work, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("Dockerfile", "FROM scratch\n")
	git(work, "add", ".")
	git(work, "commit", "--quiet", "-m", "first")
	first := git(work, "rev-parse", "HEAD")
	write("VERSION", "2\n")
	git(work, "add", ".")
	git(work, "commit", "--quiet", "-m", "second")
	second := git(work, "rev-parse", "HEAD")
	git(root, "clone", "--quiet", "--bare", work, bare)
	// Allow fetching any commit by SHA, as GitHub and GitLab do.
	git(bare, "config", "uploadpack.allowAnySHA1InWant", "true")
	return "file://" + bare, first, second
}

func TestFetchExactCommit(t *testing.T) {
	url, first, second := newRepo(t)
	g := Git{AllowFile: true}

	dir := t.TempDir()
	if err := g.Fetch(context.Background(), Request{CloneURL: url, CommitSHA: first, Dir: dir}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "Dockerfile")); err != nil {
		t.Fatal("working tree must be checked out")
	}
	if _, err := os.Stat(filepath.Join(dir, "VERSION")); !os.IsNotExist(err) {
		t.Fatal("the first commit must be checked out, not the branch head")
	}

	dir2 := t.TempDir()
	if err := g.Fetch(context.Background(), Request{CloneURL: url, CommitSHA: second, Dir: dir2}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir2, "VERSION")); err != nil {
		t.Fatal("second commit must contain VERSION")
	}
}

func TestFetchUnknownCommitFails(t *testing.T) {
	url, _, _ := newRepo(t)
	err := Git{AllowFile: true}.Fetch(context.Background(), Request{CloneURL: url, CommitSHA: strings.Repeat("a", 40), Dir: t.TempDir()}, nil)
	if err == nil || !strings.Contains(err.Error(), "git fetch") {
		t.Fatalf("error = %v", err)
	}
}

func TestRequestValidation(t *testing.T) {
	g := Git{}
	cases := map[string]Request{
		"short sha":     {CloneURL: "https://github.com/a/b.git", CommitSHA: "abc123"},
		"file scheme":   {CloneURL: "file:///etc", CommitSHA: strings.Repeat("a", 40)},
		"ssh scheme":    {CloneURL: "ssh://git@github.com/a/b.git", CommitSHA: strings.Repeat("a", 40)},
		"credentials":   {CloneURL: "https://user:pw@github.com/a/b.git", CommitSHA: strings.Repeat("a", 40)},
		"option inject": {CloneURL: "https://github.com/a/b.git", CommitSHA: "--upload-pack=touch /tmp/x"},
	}
	for name, req := range cases {
		req.Dir = t.TempDir()
		if err := g.Fetch(context.Background(), req, nil); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: error = %v", name, err)
		}
	}
}

// TestTokenIsNotOnTheCommandLine runs a fake git that records its
// arguments and environment.
func TestTokenIsNotOnTheCommandLine(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "git")
	record := filepath.Join(t.TempDir(), "record")
	script := "#!/bin/sh\necho \"ARGS: $*\" >> " + record + "\nenv | grep GIT_CONFIG >> " + record + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	err := Git{Bin: bin}.Fetch(context.Background(), Request{
		CloneURL: "https://github.com/acme/api.git", Username: "x-access-token", Token: "ghp_SECRET", CommitSHA: strings.Repeat("a", 40), Dir: t.TempDir(),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(record)
	text := string(data)
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "ARGS:") && strings.Contains(line, "ghp_SECRET") {
			t.Fatalf("token on the command line: %s", line)
		}
	}
	if !strings.Contains(text, "GIT_CONFIG_KEY_2=http.extraHeader") || !strings.Contains(text, "GIT_CONFIG_VALUE_2=Authorization: Basic eC1hY2Nlc3MtdG9rZW46Z2hwX1NFQ1JFVA==") {
		t.Fatalf("token must be passed as an HTTP header through the environment:\n%s", text)
	}
	if !strings.Contains(text, "GIT_CONFIG_VALUE_0=/dev/null") {
		t.Fatal("hooks must be disabled")
	}
}
