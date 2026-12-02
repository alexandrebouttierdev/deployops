package traefik

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// Sub-directories of the managed directory (ADR-010).
const (
	DirDynamic   = "dynamic"
	DirCerts     = "certs"
	DirLastValid = "last-valid"
	DirStaging   = "staging"
)

// Checker confirms, after activation, that Traefik accepted routers.
type Checker interface {
	// CheckRouters returns an error wrapping ErrRejected when Traefik
	// reports one of the routers in error; other errors (Traefik
	// unreachable) do not trigger a rollback.
	CheckRouters(ctx context.Context, routers []string) error
}

// ErrRejected reports a configuration Traefik refused after activation.
var ErrRejected = errors.New("traefik rejected the configuration")

// Store owns the managed directory: it validates, activates atomically and
// keeps the last valid version of every file. It is safe for concurrent
// use within one process; only the Worker writes (ADR-010).
type Store struct {
	dir      string
	mountDir string
	checker  Checker
	mu       sync.Mutex
}

// NewStore returns a store on dir (host path), whose content Traefik sees
// under mountDir. checker may be nil.
func NewStore(dir, mountDir string, checker Checker) *Store {
	return &Store{dir: dir, mountDir: mountDir, checker: checker}
}

// MountDir is the managed directory as seen by Traefik.
func (s *Store) MountDir() string { return s.mountDir }

// Init creates the managed directories with strict permissions.
func (s *Store) Init() error {
	if err := os.MkdirAll(s.dir, 0o750); err != nil {
		return fmt.Errorf("create traefik directory: %w", err)
	}
	for _, d := range []string{DirDynamic, DirCerts, DirLastValid, DirStaging} {
		p := filepath.Join(s.dir, d)
		if err := os.MkdirAll(p, 0o750); err != nil {
			return fmt.Errorf("create %s: %w", p, err)
		}
		if err := os.Chmod(p, 0o750); err != nil {
			return fmt.Errorf("chmod %s: %w", p, err)
		}
	}
	return nil
}

var fileNamePattern = regexp.MustCompile(`^(deployops|dop-[a-z0-9][a-z0-9_-]{0,58})\.yaml$`)

// ManagedFile reports whether name follows the naming of generated files.
func ManagedFile(name string) bool { return fileNamePattern.MatchString(name) }

// Apply validates content and activates it as dynamic/name. An unchanged
// file is not rewritten. The previous version is restored if Traefik
// rejects the new one.
func (s *Store) Apply(ctx context.Context, name string, content []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.apply(ctx, name, content, nil)
}

// apply requires s.mu. others are the routers etc. of the other files,
// when known, to detect cross-file name conflicts.
func (s *Store) apply(ctx context.Context, name string, content []byte, others *names) error {
	if !ManagedFile(name) {
		return fmt.Errorf("invalid traefik file name %q", name)
	}
	cfg, err := Validate(content, s.mountDir)
	if err != nil {
		return fmt.Errorf("validate %s: %w", name, err)
	}
	if others == nil {
		if others, err = s.namesExcept(name); err != nil {
			return err
		}
	}
	if err := others.conflicts(cfg); err != nil {
		return fmt.Errorf("validate %s: %w", name, err)
	}

	target := filepath.Join(s.dir, DirDynamic, name)
	previous, err := os.ReadFile(target)
	switch {
	case err == nil && string(previous) == string(content):
		return s.keepLastValid(name, content)
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("read %s: %w", name, err)
	}
	exists := err == nil

	if err := s.writeAtomic(target, content, 0o640); err != nil {
		return err
	}
	if s.checker != nil {
		if err := s.checker.CheckRouters(ctx, RouterNames(cfg)); errors.Is(err, ErrRejected) {
			var restore error
			if exists {
				restore = s.writeAtomic(target, previous, 0o640)
			} else {
				restore = removeFile(target)
			}
			return errors.Join(fmt.Errorf("activate %s: %w", name, err), restore)
		}
	}
	return s.keepLastValid(name, content)
}

func (s *Store) keepLastValid(name string, content []byte) error {
	p := filepath.Join(s.dir, DirLastValid, name)
	if cur, err := os.ReadFile(p); err == nil && string(cur) == string(content) {
		return nil
	}
	return s.writeAtomic(p, content, 0o640)
}

// Remove deactivates dynamic/name; its last valid copy is kept.
func (s *Store) Remove(name string) error {
	if !ManagedFile(name) {
		return fmt.Errorf("invalid traefik file name %q", name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return removeFile(filepath.Join(s.dir, DirDynamic, name))
}

// Sync makes dynamic/ hold exactly files (name → content): changed files
// are applied, managed files absent from files are removed. Every file is
// attempted; the errors are joined.
func (s *Store) Sync(ctx context.Context, files map[string][]byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Conflicts are checked against the desired set, not the files on disk.
	parsed := map[string]Config{}
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(files)) {
		cfg, err := Validate(files[name], s.mountDir)
		if err != nil {
			errs = append(errs, fmt.Errorf("validate %s: %w", name, err))
			continue
		}
		parsed[name] = cfg
	}
	for _, name := range slices.Sorted(maps.Keys(parsed)) {
		others := newNames()
		for n, c := range parsed {
			if n != name {
				others.add(c)
			}
		}
		if err := s.apply(ctx, name, files[name], others); err != nil {
			errs = append(errs, err)
		}
	}
	current, err := s.listDynamic()
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	for _, name := range current {
		if _, keep := files[name]; !keep {
			if err := removeFile(filepath.Join(s.dir, DirDynamic, name)); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// Files returns the managed files currently active.
func (s *Store) Files() ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listDynamic()
}

func (s *Store) listDynamic() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(s.dir, DirDynamic))
	if err != nil {
		return nil, fmt.Errorf("list traefik files: %w", err)
	}
	var out []string
	for _, e := range entries {
		if e.Type().IsRegular() && ManagedFile(e.Name()) {
			out = append(out, e.Name())
		}
	}
	return out, nil
}

// namesExcept collects the names declared by the active files other than
// name. A file that no longer validates is ignored: it will be replaced.
func (s *Store) namesExcept(name string) (*names, error) {
	files, err := s.listDynamic()
	if err != nil {
		return nil, err
	}
	n := newNames()
	for _, f := range files {
		if f == name {
			continue
		}
		content, err := os.ReadFile(filepath.Join(s.dir, DirDynamic, f))
		if err != nil {
			continue
		}
		if cfg, err := Validate(content, s.mountDir); err == nil {
			n.add(cfg)
		}
	}
	return n, nil
}

// names are the routers, services and middlewares declared by a set of
// files: Traefik drops elements defined twice by one provider.
type names struct{ routers, services, middlewares map[string]bool }

func newNames() *names {
	return &names{routers: map[string]bool{}, services: map[string]bool{}, middlewares: map[string]bool{}}
}

func (n *names) add(cfg Config) {
	if cfg.HTTP == nil {
		return
	}
	for k := range cfg.HTTP.Routers {
		n.routers[k] = true
	}
	for k := range cfg.HTTP.Services {
		n.services[k] = true
	}
	for k := range cfg.HTTP.Middlewares {
		n.middlewares[k] = true
	}
}

func (n *names) conflicts(cfg Config) error {
	if cfg.HTTP == nil {
		return nil
	}
	for _, k := range slices.Sorted(maps.Keys(cfg.HTTP.Routers)) {
		if n.routers[k] {
			return fmt.Errorf("router %q already defined by another file", k)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(cfg.HTTP.Services)) {
		if n.services[k] {
			return fmt.Errorf("service %q already defined by another file", k)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(cfg.HTTP.Middlewares)) {
		if n.middlewares[k] {
			return fmt.Errorf("middleware %q already defined by another file", k)
		}
	}
	return nil
}

// WriteCertificate stores the certificate chain and private key of name
// (keys 0600, ADR-011).
func (s *Store) WriteCertificate(name string, chainPEM, keyPEM []byte) error {
	if !idPattern.MatchString(name) {
		return fmt.Errorf("invalid certificate name %q", name)
	}
	dir := filepath.Join(s.dir, DirCerts)
	if err := s.writeAtomic(filepath.Join(dir, name+".key"), keyPEM, 0o600); err != nil {
		return err
	}
	return s.writeAtomic(filepath.Join(dir, name+".crt"), chainPEM, 0o644)
}

// HasCertificate reports whether both files of name exist with content
// equal to the given chain (the key is assumed to follow the chain).
func (s *Store) HasCertificate(name string, chainPEM []byte) bool {
	if !idPattern.MatchString(name) {
		return false
	}
	dir := filepath.Join(s.dir, DirCerts)
	cur, err := os.ReadFile(filepath.Join(dir, name+".crt"))
	if err != nil || string(cur) != string(chainPEM) {
		return false
	}
	_, err = os.Stat(filepath.Join(dir, name+".key"))
	return err == nil
}

// PruneCertificates removes certificate files whose name is not in keep.
func (s *Store) PruneCertificates(keep map[string]bool) error {
	dir := filepath.Join(s.dir, DirCerts)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("list certificates: %w", err)
	}
	var errs []error
	for _, e := range entries {
		base, ok := strings.CutSuffix(e.Name(), ".crt")
		if !ok {
			base, ok = strings.CutSuffix(e.Name(), ".key")
		}
		if ok && idPattern.MatchString(base) && !keep[base] {
			errs = append(errs, removeFile(filepath.Join(dir, e.Name())))
		}
	}
	return errors.Join(errs...)
}

// writeAtomic writes content to target through a synced temporary file in
// staging/ (same file system) and a rename, then syncs the directory.
func (s *Store) writeAtomic(target string, content []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Join(s.dir, DirStaging), ".tmp-*")
	if err != nil {
		return fmt.Errorf("create temporary file: %w", err)
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temporary file: %w", err)
	}
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temporary file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temporary file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temporary file: %w", err)
	}
	if err := os.Rename(name, target); err != nil {
		return fmt.Errorf("activate %s: %w", filepath.Base(target), err)
	}
	return syncDir(filepath.Dir(target))
}

func removeFile(p string) error {
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", filepath.Base(p), err)
	}
	return syncDir(filepath.Dir(p))
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("open %s: %w", dir, err)
	}
	defer func() { _ = d.Close() }()
	if err := d.Sync(); err != nil {
		return fmt.Errorf("sync %s: %w", dir, err)
	}
	return nil
}
