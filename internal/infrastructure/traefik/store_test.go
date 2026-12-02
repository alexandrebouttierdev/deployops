package traefik

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeChecker struct {
	mu     sync.Mutex
	err    error
	called [][]string
}

func (f *fakeChecker) CheckRouters(_ context.Context, routers []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.called = append(f.called, routers)
	return f.err
}

func newStore(t *testing.T, c Checker) (*Store, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "traefik")
	s := NewStore(dir, mount, c)
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	return s, dir
}

func site(t *testing.T, project string, hosts ...string) []byte {
	t.Helper()
	var routes []Route
	for i, h := range hosts {
		routes = append(routes, Route{ID: fmt.Sprintf("%s-r%d", project, i), Hostname: h, Port: 8080})
	}
	b, err := RenderSite(Site{Project: project, Routes: routes}, mount)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestStoreInitPermissions(t *testing.T) {
	_, dir := newStore(t, nil)
	for _, d := range []string{DirDynamic, DirCerts, DirLastValid, DirStaging} {
		fi, err := os.Stat(filepath.Join(dir, d))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o750 {
			t.Errorf("%s: mode %v", d, fi.Mode().Perm())
		}
	}
}

func TestStoreApplyActivatesAndKeepsLastValid(t *testing.T) {
	c := &fakeChecker{}
	s, dir := newStore(t, c)
	ctx := context.Background()
	v1 := site(t, "dop-a-production", "a.example.com")
	if err := s.Apply(ctx, "dop-a-production.yaml", v1); err != nil {
		t.Fatal(err)
	}
	active := filepath.Join(dir, DirDynamic, "dop-a-production.yaml")
	last := filepath.Join(dir, DirLastValid, "dop-a-production.yaml")
	if read(t, active) != string(v1) || read(t, last) != string(v1) {
		t.Fatal("v1 not activated and kept")
	}
	if fi, _ := os.Stat(active); fi.Mode().Perm() != 0o640 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
	if !slices.Equal(c.called[0], []string{"dop-a-production-r0-http"}) {
		t.Fatalf("checked %v", c.called)
	}

	// Unchanged: not rewritten, not checked again.
	before, _ := os.Stat(active)
	time.Sleep(10 * time.Millisecond)
	if err := s.Apply(ctx, "dop-a-production.yaml", v1); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(active)
	if !after.ModTime().Equal(before.ModTime()) || len(c.called) != 1 {
		t.Fatal("unchanged file rewritten")
	}

	v2 := site(t, "dop-a-production", "a.example.com", "b.example.com")
	if err := s.Apply(ctx, "dop-a-production.yaml", v2); err != nil {
		t.Fatal(err)
	}
	if read(t, active) != string(v2) || read(t, last) != string(v2) {
		t.Fatal("v2 not activated")
	}
	if staged, _ := os.ReadDir(filepath.Join(dir, DirStaging)); len(staged) != 0 {
		t.Fatalf("temporary files left: %v", staged)
	}
}

func TestStoreApplyRejectsInvalidWithoutTouchingActiveFile(t *testing.T) {
	s, dir := newStore(t, nil)
	ctx := context.Background()
	v1 := site(t, "dop-a-production", "a.example.com")
	if err := s.Apply(ctx, "dop-a-production.yaml", v1); err != nil {
		t.Fatal(err)
	}
	bad := []byte(strings.Replace(string(v1), "Host(`a.example.com`)", "PathPrefix(`/`)", 1))
	if err := s.Apply(ctx, "dop-a-production.yaml", bad); err == nil {
		t.Fatal("invalid file accepted")
	}
	if read(t, filepath.Join(dir, DirDynamic, "dop-a-production.yaml")) != string(v1) {
		t.Fatal("active file changed")
	}
	if err := s.Apply(ctx, "../evil.yaml", v1); err == nil {
		t.Fatal("bad name accepted")
	}
}

func TestStoreApplyRollsBackWhenTraefikRejects(t *testing.T) {
	c := &fakeChecker{}
	s, dir := newStore(t, c)
	ctx := context.Background()
	v1 := site(t, "dop-a-production", "a.example.com")
	if err := s.Apply(ctx, "dop-a-production.yaml", v1); err != nil {
		t.Fatal(err)
	}
	c.err = fmt.Errorf("%w: router x is disabled", ErrRejected)
	v2 := site(t, "dop-a-production", "a.example.com", "b.example.com")
	if err := s.Apply(ctx, "dop-a-production.yaml", v2); !errors.Is(err, ErrRejected) {
		t.Fatalf("got %v", err)
	}
	if read(t, filepath.Join(dir, DirDynamic, "dop-a-production.yaml")) != string(v1) {
		t.Fatal("previous version not restored")
	}
	if read(t, filepath.Join(dir, DirLastValid, "dop-a-production.yaml")) != string(v1) {
		t.Fatal("last valid copy replaced by a rejected version")
	}

	// A new file rejected is removed.
	if err := s.Apply(ctx, "dop-b-production.yaml", site(t, "dop-b-production", "c.example.com")); !errors.Is(err, ErrRejected) {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, DirDynamic, "dop-b-production.yaml")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("rejected new file left active")
	}

	// Traefik unreachable: the file stays.
	c.err = errors.New("connection refused")
	if err := s.Apply(ctx, "dop-a-production.yaml", v2); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(dir, DirDynamic, "dop-a-production.yaml")) != string(v2) {
		t.Fatal("not activated")
	}
}

func TestStoreDetectsCrossFileConflicts(t *testing.T) {
	s, _ := newStore(t, nil)
	ctx := context.Background()
	a := site(t, "dop-a-production", "a.example.com")
	if err := s.Apply(ctx, "dop-a-production.yaml", a); err != nil {
		t.Fatal(err)
	}
	// Same router names in another file.
	dup := []byte(strings.ReplaceAll(string(a), "dop-a-production:8080", "dop-b-production:8080"))
	dup = []byte(strings.ReplaceAll(string(dup), `"dop-a-production-8080"`, `"dop-b-production-8080"`))
	if err := s.Apply(ctx, "dop-b-production.yaml", dup); err == nil || !strings.Contains(err.Error(), "already defined") {
		t.Fatalf("got %v", err)
	}
}

func TestStoreSync(t *testing.T) {
	s, dir := newStore(t, nil)
	ctx := context.Background()
	if err := s.Apply(ctx, "dop-old-production.yaml", site(t, "dop-old-production", "old.example.com")); err != nil {
		t.Fatal(err)
	}
	// A foreign file in dynamic/ is left alone.
	foreign := filepath.Join(dir, DirDynamic, "manual.toml")
	if err := os.WriteFile(foreign, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	core, _ := RenderCore(Core{API: true})
	files := map[string][]byte{
		CoreFile:                core,
		"dop-a-production.yaml": site(t, "dop-a-production", "a.example.com"),
		"dop-b-staging.yaml":    []byte("broken"),
	}
	err := s.Sync(ctx, files)
	if err == nil || !strings.Contains(err.Error(), "dop-b-staging.yaml") {
		t.Fatalf("got %v", err)
	}
	got, _ := s.Files()
	if !slices.Equal(got, []string{"deployops.yaml", "dop-a-production.yaml"}) {
		t.Fatalf("active files %v", got)
	}
	if _, err := os.Stat(foreign); err != nil {
		t.Fatal("foreign file removed")
	}
	if _, err := os.Stat(filepath.Join(dir, DirLastValid, "dop-old-production.yaml")); err != nil {
		t.Fatal("last valid copy of a removed file lost")
	}
	if err := s.Remove("dop-a-production.yaml"); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove("dop-a-production.yaml"); err != nil {
		t.Fatal("remove is not idempotent")
	}
}

func TestStoreSyncConflictInDesiredSet(t *testing.T) {
	s, _ := newStore(t, nil)
	a := site(t, "dop-a-production", "a.example.com")
	b := []byte(strings.ReplaceAll(string(site(t, "dop-b-production", "b.example.com")), "dop-b-production-r0", "dop-a-production-r0"))
	if err := s.Sync(context.Background(), map[string][]byte{"dop-a-production.yaml": a, "dop-b-production.yaml": b}); err == nil {
		t.Fatal("conflicting set accepted")
	}
}

func TestStoreCertificates(t *testing.T) {
	s, dir := newStore(t, nil)
	if err := s.WriteCertificate("d1", []byte("chain"), []byte("key")); err != nil {
		t.Fatal(err)
	}
	key, _ := os.Stat(filepath.Join(dir, DirCerts, "d1.key"))
	crt, _ := os.Stat(filepath.Join(dir, DirCerts, "d1.crt"))
	if key.Mode().Perm() != 0o600 || crt.Mode().Perm() != 0o644 {
		t.Fatalf("modes %v %v", key.Mode().Perm(), crt.Mode().Perm())
	}
	if !s.HasCertificate("d1", []byte("chain")) || s.HasCertificate("d1", []byte("other")) {
		t.Fatal("HasCertificate")
	}
	if err := s.WriteCertificate("../x", nil, nil); err == nil {
		t.Fatal("bad name accepted")
	}
	if err := s.WriteCertificate("d2", []byte("c"), []byte("k")); err != nil {
		t.Fatal(err)
	}
	if err := s.PruneCertificates(map[string]bool{"d2": true}); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(filepath.Join(dir, DirCerts))
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if !slices.Equal(names, []string{"d2.crt", "d2.key"}) {
		t.Fatalf("certs %v", names)
	}
}

func TestAPIChecker(t *testing.T) {
	var mu sync.Mutex
	calls := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls[r.URL.Path]++
		n := calls[r.URL.Path]
		mu.Unlock()
		switch r.URL.Path {
		case "/api/http/routers/ok@file":
			if n < 2 { // appears after a reload
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write([]byte(`{"status":"enabled"}`))
		case "/api/http/routers/bad@file":
			_, _ = w.Write([]byte(`{"status":"disabled","error":["middleware \"x@file\" does not exist"]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := NewAPIChecker(srv.URL)
	c.Wait, c.Poll = 300*time.Millisecond, 10*time.Millisecond
	ctx := context.Background()
	if err := c.CheckRouters(ctx, []string{"ok"}); err != nil {
		t.Fatal(err)
	}
	if err := c.CheckRouters(ctx, []string{"bad"}); !errors.Is(err, ErrRejected) || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("got %v", err)
	}
	if err := c.CheckRouters(ctx, []string{"missing"}); !errors.Is(err, ErrRejected) {
		t.Fatalf("got %v", err)
	}
	srv.Close()
	if err := c.CheckRouters(ctx, []string{"ok"}); err == nil || errors.Is(err, ErrRejected) {
		t.Fatalf("unreachable API must not reject: %v", err)
	}
}
