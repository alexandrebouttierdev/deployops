//go:build acme

// Integration test against Pebble, the ACME test authority of Let's
// Encrypt, and its DNS server pebble-challtestsrv: challenges are really
// validated (HTTP-01 fetched from a local server, DNS-01 TXT records
// resolved). Run with make test-acme.
package acme

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"deployops/internal/usecase/certificates"
)

const (
	pebbleDir   = "https://127.0.0.1:14000/dir"
	dnsAddr     = "127.0.0.1:8053"
	ctsMgmt     = "http://127.0.0.1:8055"
	http01Port  = 5002
	pebbleCADir = "test/certs"
)

func startProcess(t *testing.T, name string, env []string, args ...string) {
	t.Helper()
	bin, err := exec.LookPath(name)
	if err != nil {
		t.Fatalf("%s not found in PATH (make test-acme installs it): %v", name, err)
	}
	var out bytes.Buffer
	cmd := exec.Command(bin, args...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if t.Failed() {
			t.Logf("%s output:\n%s", name, out.String())
		}
	})
}

func waitTCP(t *testing.T, addr string) {
	t.Helper()
	for range 100 {
		if c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond); err == nil {
			_ = c.Close()
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("%s not listening", addr)
}

// httpSolver serves HTTP-01 answers like the DeployOps API does.
type httpSolver struct {
	mu      sync.Mutex
	answers map[string]string
	served  int
}

func (s *httpSolver) Present(_ context.Context, token, keyAuth string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answers[token] = keyAuth
	return nil
}

func (s *httpSolver) CleanUp(_ context.Context, token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.answers, token)
	return nil
}

func (s *httpSolver) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ka, ok := s.answers[strings.TrimPrefix(r.URL.Path, "/.well-known/acme-challenge/")]
	if !ok {
		http.NotFound(w, r)
		return
	}
	s.served++
	_, _ = w.Write([]byte(ka))
}

// dnsSolver publishes TXT records in challtestsrv, like the Cloudflare
// provider would.
type dnsSolver struct {
	mu        sync.Mutex
	published []string
}

func (s *dnsSolver) call(path, host, value string) error {
	body, _ := json.Marshal(map[string]string{"host": host + ".", "value": value})
	resp, err := http.Post(ctsMgmt+path, "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: status %d", path, resp.StatusCode)
	}
	return nil
}

func (s *dnsSolver) Present(_ context.Context, fqdn, value string) error {
	s.mu.Lock()
	s.published = append(s.published, fqdn)
	s.mu.Unlock()
	return s.call("/set-txt", fqdn, value)
}

func (s *dnsSolver) CleanUp(_ context.Context, fqdn, _ string) error {
	return s.call("/clear-txt", fqdn, "")
}

func accountKey(t *testing.T) []byte {
	t.Helper()
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, _ := x509.MarshalPKCS8PrivateKey(k)
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
}

func TestObtainWithPebble(t *testing.T) {
	src := os.Getenv("DEPLOYOPS_PEBBLE_DIR")
	if src == "" {
		t.Fatal("DEPLOYOPS_PEBBLE_DIR must point to the Pebble module (test/certs)")
	}
	t.Setenv("NO_PROXY", "127.0.0.1,localhost")
	t.Setenv("no_proxy", "127.0.0.1,localhost")

	dir := t.TempDir()
	cfg := map[string]any{"pebble": map[string]any{
		"listenAddress":                  "127.0.0.1:14000",
		"managementListenAddress":        "127.0.0.1:15000",
		"certificate":                    filepath.Join(src, pebbleCADir, "localhost/cert.pem"),
		"privateKey":                     filepath.Join(src, pebbleCADir, "localhost/key.pem"),
		"httpPort":                       http01Port,
		"tlsPort":                        5001,
		"externalAccountBindingRequired": false,
		"profiles":                       map[string]any{"default": map[string]any{"description": "test", "validityPeriod": 7776000}},
	}}
	b, _ := json.Marshal(cfg)
	cfgPath := filepath.Join(dir, "pebble.json")
	if err := os.WriteFile(cfgPath, b, 0o600); err != nil {
		t.Fatal(err)
	}

	startProcess(t, "pebble-challtestsrv", nil,
		"-defaultIPv4", "127.0.0.1", "-defaultIPv6", "", "-dnsserver", dnsAddr, "-management", "127.0.0.1:8055",
		"-http01", "", "-https01", "", "-tlsalpn01", "", "-doh", "")
	waitTCP(t, "127.0.0.1:8055")
	startProcess(t, "pebble", []string{"PEBBLE_VA_NOSLEEP=1", "PEBBLE_WFE_NONCEREJECT=0", "PEBBLE_AUTHZREUSE=0"},
		"-config", cfgPath, "-dnsserver", dnsAddr, "-strict=false")
	waitTCP(t, "127.0.0.1:14000")

	solver := &httpSolver{answers: map[string]string{}}
	srv := &http.Server{Addr: fmt.Sprintf("127.0.0.1:%d", http01Port), Handler: solver, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.ListenAndServe() }()
	t.Cleanup(func() { _ = srv.Close() })
	waitTCP(t, srv.Addr)

	issuer, err := NewIssuer(Options{
		DirectoryURL: pebbleDir, CAFile: filepath.Join(src, pebbleCADir, "pebble.minica.pem"),
		Nameservers: []string{dnsAddr}, SkipDNSPropagation: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	key := accountKey(t)

	// HTTP-01: Pebble fetches the answer from the local server.
	cert, uri, err := issuer.Obtain(ctx, certificates.ObtainRequest{AccountKeyPEM: key, Email: "ops@example.com", Hostname: "app.deployops.test", HTTP: solver})
	if err != nil {
		t.Fatal(err)
	}
	if uri == "" || solver.served == 0 || len(solver.answers) != 0 {
		t.Fatalf("uri %q, served %d, left %v", uri, solver.served, solver.answers)
	}
	leaf := parseLeaf(t, cert.ChainPEM)
	if leaf.Subject.CommonName != "app.deployops.test" && (len(leaf.DNSNames) == 0 || leaf.DNSNames[0] != "app.deployops.test") {
		t.Fatalf("names %v", leaf.DNSNames)
	}
	if !cert.NotAfter.Equal(leaf.NotAfter) || cert.NotAfter.Before(time.Now().Add(80*24*time.Hour)) || cert.Issuer == "" {
		t.Fatalf("validity %+v", cert)
	}
	if bytes.Count(cert.ChainPEM, []byte("BEGIN CERTIFICATE")) < 2 {
		t.Fatal("chain without intermediate")
	}
	if !bytes.Contains(cert.KeyPEM, []byte("PRIVATE KEY")) {
		t.Fatal("no private key")
	}
	if _, err := tlsPair(cert.ChainPEM, cert.KeyPEM); err != nil {
		t.Fatalf("key does not match certificate: %v", err)
	}

	// Same key: same account (idempotent registration).
	_, uri2, err := issuer.Obtain(ctx, certificates.ObtainRequest{AccountKeyPEM: key, Hostname: "www.deployops.test", HTTP: solver})
	if err != nil || uri2 != uri {
		t.Fatalf("second issuance: %q %v", uri2, err)
	}

	// DNS-01 wildcard: the TXT record is resolved by Pebble.
	dns := &dnsSolver{}
	wild, _, err := issuer.Obtain(ctx, certificates.ObtainRequest{AccountKeyPEM: key, Hostname: "*.preview.deployops.test", DNS: dns})
	if err != nil {
		t.Fatal(err)
	}
	if len(dns.published) != 1 || dns.published[0] != "_acme-challenge.preview.deployops.test" {
		t.Fatalf("published %v", dns.published)
	}
	if names := parseLeaf(t, wild.ChainPEM).DNSNames; len(names) != 1 || names[0] != "*.preview.deployops.test" {
		t.Fatalf("wildcard names %v", names)
	}

	// A challenge nobody answers fails with the CA's explanation.
	_, _, err = issuer.Obtain(ctx, certificates.ObtainRequest{AccountKeyPEM: key, Hostname: "nobody.deployops.test", HTTP: brokenSolver{}})
	if err == nil || !strings.Contains(err.Error(), "urn:ietf:params:acme:error") {
		t.Fatalf("broken challenge: %v", err)
	}
}

type brokenSolver struct{}

func (brokenSolver) Present(context.Context, string, string) error { return nil }
func (brokenSolver) CleanUp(context.Context, string) error         { return nil }

func parseLeaf(t *testing.T, chain []byte) *x509.Certificate {
	t.Helper()
	block, _ := pem.Decode(chain)
	c, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func tlsPair(chain, key []byte) (tls.Certificate, error) { return tls.X509KeyPair(chain, key) }
