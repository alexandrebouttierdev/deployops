//go:build docker

// Integration test with a real Traefik (ADR-010): the generated files are
// loaded by the File Provider, HTTP is redirected to HTTPS, the declared
// certificate is served, and requests reach an application container only
// through the network Traefik is attached to. Run with make test-docker.
package traefik

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"deployops/internal/infrastructure/docker"
)

const (
	traefikImage = "traefik:v3.7.18"
	whoamiImage  = "traefik/whoami:v1.12.0"
)

func dockerRun(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func hostPort(t *testing.T, container, port string) string {
	t.Helper()
	out := dockerRun(t, "port", container, port)
	line := strings.Split(out, "\n")[0]
	_, p, err := net.SplitHostPort(line)
	if err != nil {
		t.Fatalf("port %q: %v", out, err)
	}
	return "127.0.0.1:" + p
}

func selfSigned(t *testing.T, host string) (chain, key []byte) {
	t.Helper()
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: host}, DNSNames: []string{host},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	pk, _ := x509.MarshalPKCS8PrivateKey(k)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pk})
}

// client sends requests to Traefik with a chosen Host/SNI, never through
// the environment proxy, without following redirects.
func client(addr string) *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	return &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, network, addr)
			},
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // the served certificate is checked by hand
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func TestTraefikServesGeneratedConfiguration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	suffix := strings.ToLower(strings.ReplaceAll(t.Name(), "/", "-"))[:12] + "-" + time.Now().Format("150405")
	project := "dop-itest-production"
	tr := "deployops-traefik-" + suffix
	app := "whoami-" + suffix

	dir := filepath.Join(t.TempDir(), "traefik")
	const mount = "/etc/traefik/deployops"
	staticPath, err := filepath.Abs("../../../deploy/traefik/traefik.yaml")
	if err != nil {
		t.Fatal(err)
	}

	_ = exec.Command("docker", "network", "rm", project).Run()
	dockerRun(t, "network", "create", project)
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "-f", tr, app).Run()
		_ = exec.Command("docker", "network", "rm", project).Run()
	})

	store := NewStore(dir, mount, nil)
	if err := store.Init(); err != nil {
		t.Fatal(err)
	}
	// The container user must read the files (ADR-010: same UID as the Worker).
	uid := os.Getuid()
	dockerRun(t, "run", "-d", "--name", tr,
		"--user", strconv.Itoa(uid)+":"+strconv.Itoa(os.Getgid()),
		"--cap-drop", "ALL", "--security-opt", "no-new-privileges:true", "--read-only",
		"-p", "127.0.0.1::80", "-p", "127.0.0.1::443", "-p", "127.0.0.1::8082",
		"-v", staticPath+":/etc/traefik/traefik.yaml:ro",
		"-v", filepath.Join(dir, DirDynamic)+":"+mount+"/dynamic:ro",
		"-v", filepath.Join(dir, DirCerts)+":"+mount+"/certs:ro",
		traefikImage)
	dockerRun(t, "run", "-d", "--name", app, "--network", project, "--network-alias", project, whoamiImage, "--port", "8080")

	web, websecure, api := hostPort(t, tr, "80"), hostPort(t, tr, "443"), hostPort(t, tr, "8082")
	checker := NewAPIChecker("http://" + api)
	checker.Client.Transport = &http.Transport{Proxy: nil}
	// /ping is static; the API router comes with the generated shared file.
	pingClient := &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: time.Second}
	for i := 0; ; i++ {
		resp, err := pingClient.Get("http://" + api + "/ping")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
		if i > 60 {
			t.Fatalf("traefik not ready: %v\n%s", err, dockerRun(t, "logs", tr))
		}
		time.Sleep(500 * time.Millisecond)
	}
	store.checker = checker

	// Traefik is attached to the application network like the Worker does.
	dc := docker.Client{}
	if err := dc.ConnectNetwork(ctx, project, tr); err != nil {
		t.Fatal(err)
	}
	if err := dc.ConnectNetwork(ctx, project, tr); err != nil {
		t.Fatal("connect is not idempotent:", err)
	}
	if err := dc.ConnectNetwork(ctx, "dop-missing-network", tr); err != nil {
		t.Fatal("missing network must be a no-op:", err)
	}

	host := "app.deployops.test"
	chain, key := selfSigned(t, host)
	if err := store.WriteCertificate("d-app", chain, key); err != nil {
		t.Fatal(err)
	}
	core, _ := RenderCore(Core{API: true})
	site, err := RenderSite(Site{Project: project, Routes: []Route{
		{ID: "d-app", Hostname: host, Port: 8080, TLS: true, RedirectHTTPS: true, Certificate: "d-app"},
		{ID: "d-www", Hostname: "www.deployops.test", Port: 8080, TLS: true, RedirectTo: host, RedirectToTLS: true},
		{ID: "d-plain", Hostname: "plain.deployops.test", Port: 8080},
	}}, mount)
	if err != nil {
		t.Fatal(err)
	}
	// Sync activates both files and checks the routers through the API.
	if err := store.Sync(ctx, map[string][]byte{CoreFile: core, FileName(project): site}); err != nil {
		t.Fatalf("sync: %v\n%s", err, dockerRun(t, "logs", tr))
	}

	get := func(c *http.Client, url, host string) *http.Response {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		req.Host = host
		resp, err := c.Do(req)
		if err != nil {
			t.Fatalf("GET %s (%s): %v", url, host, err)
		}
		t.Cleanup(func() { _ = resp.Body.Close() })
		return resp
	}

	// HTTP → HTTPS, path and query kept.
	resp := get(client(web), "http://"+host+"/a/b?c=1", host)
	if resp.StatusCode != http.StatusMovedPermanently && resp.StatusCode != http.StatusPermanentRedirect {
		t.Fatalf("http status %d", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != "https://"+host+"/a/b?c=1" {
		t.Fatalf("location %q", loc)
	}

	// HTTPS reaches the application with the declared certificate.
	resp = get(client(websecure), "https://"+host+"/", host)
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "Hostname:") {
		t.Fatalf("https status %d body %s", resp.StatusCode, body)
	}
	if peer := resp.TLS.PeerCertificates; len(peer) == 0 || peer[0].Subject.CommonName != host {
		t.Fatalf("served certificate %v", peer)
	}

	// Secondary name redirected to the primary one.
	resp = get(client(websecure), "https://www.deployops.test/x?y=2", "www.deployops.test")
	if loc := resp.Header.Get("Location"); resp.StatusCode/100 != 3 || loc != "https://"+host+"/x?y=2" {
		t.Fatalf("to primary %d %q", resp.StatusCode, loc)
	}
	// Plain HTTP route without TLS.
	if resp := get(client(web), "http://plain.deployops.test/", "plain.deployops.test"); resp.StatusCode != http.StatusOK {
		t.Fatalf("plain status %d", resp.StatusCode)
	}

	// Removing the file removes the routes.
	if err := store.Remove(FileName(project)); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		if resp := get(client(web), "http://plain.deployops.test/", "plain.deployops.test"); resp.StatusCode == http.StatusNotFound {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("route still served after removal")
		}
		time.Sleep(300 * time.Millisecond)
	}
}
