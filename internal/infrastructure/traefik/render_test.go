package traefik

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite golden files")

const mount = "/etc/traefik/deployops"

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden file (run with -update): %v", err)
	}
	if string(got) != string(want) {
		t.Fatalf("%s differs from golden file:\n--- got\n%s\n--- want\n%s", name, got, want)
	}
}

func fullSite() Site {
	return Site{
		Project: "dop-shop-production",
		Routes: []Route{
			{ID: "d-primary", Hostname: "shop.example.com", Port: 8080, TLS: true, RedirectHTTPS: true, Certificate: "d-primary"},
			{ID: "d-www", Hostname: "www.shop.example.com", Port: 8080, TLS: true, RedirectHTTPS: true,
				RedirectTo: "shop.example.com", RedirectToTLS: true},
			{ID: "d-wild", Hostname: "*.preview.example.com", Port: 9000, TLS: true, Certificate: "d-wild"},
			{ID: "d-plain", Hostname: "legacy.example.org", Port: 8080},
		},
	}
}

func TestRenderSiteGolden(t *testing.T) {
	got, err := RenderSite(fullSite(), mount)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "site-full.yaml", got)
	if _, err := Validate(got, mount); err != nil {
		t.Fatalf("generated file does not validate: %v", err)
	}
	again, _ := RenderSite(fullSite(), mount)
	if string(again) != string(got) {
		t.Fatal("rendering is not deterministic")
	}
}

func TestRenderSiteEmpty(t *testing.T) {
	got, err := RenderSite(Site{Project: "dop-shop-staging"}, mount)
	if err != nil {
		t.Fatal(err)
	}
	if want := Header + "{}\n"; string(got) != want {
		t.Fatalf("got %q", got)
	}
	if _, err := Validate(got, mount); err != nil {
		t.Fatal(err)
	}
}

func TestRenderCoreGolden(t *testing.T) {
	got, err := RenderCore(Core{ACMEUpstream: "http://host.docker.internal:8080/", API: true})
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "core.yaml", got)
	if _, err := Validate(got, mount); err != nil {
		t.Fatalf("generated file does not validate: %v", err)
	}
}

func TestRenderCoreConsoleGolden(t *testing.T) {
	got, err := RenderCore(Core{ACMEUpstream: "http://deployops-api:8080", API: true, Console: "deploy.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "core-console.yaml", got)
	if _, err := Validate(got, mount); err != nil {
		t.Fatalf("generated file does not validate: %v", err)
	}
	for _, c := range []Core{
		{Console: "deploy.example.com"},
		{ACMEUpstream: "http://api:8080", Console: "*.example.com"},
		{ACMEUpstream: "http://api:8080", Console: "deploy.example.com`) || Host(`x"},
	} {
		if _, err := RenderCore(c); err == nil {
			t.Errorf("console %+v accepted", c)
		}
	}
}

func TestRenderCoreConsoleHTTPOnly(t *testing.T) {
	got, err := RenderCore(Core{ACMEUpstream: "http://deployops-api:8080", API: true, Console: "deploy.example.com", ConsoleHTTPOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "core-console-http.yaml", got)
	if _, err := Validate(got, mount); err != nil {
		t.Fatalf("generated file does not validate: %v", err)
	}
	for _, absent := range []string{"websecure", "certResolver", "redirect"} {
		if strings.Contains(string(got), absent) {
			t.Errorf("%s in a console behind the tunnel:\n%s", absent, got)
		}
	}
}

// On the local network (ADR-017), the console is served in HTTP and may be
// named by an IPv4 address or a single-label local name.
func TestRenderCoreConsoleLAN(t *testing.T) {
	got, err := RenderCore(Core{ACMEUpstream: "http://deployops-api:8080", API: true, Console: "192.168.1.28", ConsoleHTTPOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "core-console-lan.yaml", got)
	if _, err := Validate(got, mount); err != nil {
		t.Fatalf("generated file does not validate: %v", err)
	}
	for _, absent := range []string{"websecure", "certResolver", "redirect"} {
		if strings.Contains(string(got), absent) {
			t.Errorf("%s in a console of the local network:\n%s", absent, got)
		}
	}
	for _, host := range []string{"deployops", "deployops.lan"} {
		c, err := RenderCore(Core{ACMEUpstream: "http://deployops-api:8080", Console: host, ConsoleHTTPOnly: true})
		if err != nil {
			t.Fatalf("%s: %v", host, err)
		}
		if _, err := Validate(c, mount); err != nil {
			t.Fatalf("%s does not validate: %v", host, err)
		}
	}
	// An IP address or a single label is never accepted in HTTPS (no
	// public certificate) nor on another router than the console's.
	for _, host := range []string{"192.168.1.28", "deployops"} {
		if _, err := RenderCore(Core{ACMEUpstream: "http://deployops-api:8080", Console: host}); err == nil {
			t.Errorf("HTTPS console %s accepted", host)
		}
	}
	bad := strings.Replace(string(got), `"deployops-console-http"`, `"dop-app-http"`, 1)
	if _, err := Validate([]byte(bad), mount); err == nil {
		t.Error("IP address accepted on an application router")
	}
	for _, c := range []string{"0.0.0.0", "*.lan", "192.168.1.28:80"} {
		if _, err := RenderCore(Core{ACMEUpstream: "http://deployops-api:8080", Console: c, ConsoleHTTPOnly: true}); err == nil {
			t.Errorf("console %q accepted", c)
		}
	}
}

func TestValidateRejectsForeignResolver(t *testing.T) {
	got, err := RenderCore(Core{ACMEUpstream: "http://deployops-api:8080", Console: "deploy.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tamper := range [][2]string{
		{`"certResolver": "console"`, `"certResolver": "other"`},
		{`"deployops-console-https"`, `"dop-app-https"`},
	} {
		bad := strings.Replace(string(got), tamper[0], tamper[1], 1)
		if _, err := Validate([]byte(bad), mount); err == nil {
			t.Errorf("%s accepted", tamper[1])
		}
	}
}

func TestRenderRejectsInvalidInput(t *testing.T) {
	cases := map[string]Site{
		"project":       {Project: "shop"},
		"hostname":      {Project: "dop-a-production", Routes: []Route{{ID: "d1", Hostname: "bad_host.example.com", Port: 80}}},
		"injection":     {Project: "dop-a-production", Routes: []Route{{ID: "d1", Hostname: "a.example.com`) || Host(`b.example.com", Port: 80}}},
		"port":          {Project: "dop-a-production", Routes: []Route{{ID: "d1", Hostname: "a.example.com", Port: 70000}}},
		"id":            {Project: "dop-a-production", Routes: []Route{{ID: "D 1", Hostname: "a.example.com", Port: 80}}},
		"https no tls":  {Project: "dop-a-production", Routes: []Route{{ID: "d1", Hostname: "a.example.com", Port: 80, RedirectHTTPS: true}}},
		"wild target":   {Project: "dop-a-production", Routes: []Route{{ID: "d1", Hostname: "a.example.com", Port: 80, RedirectTo: "*.example.com"}}},
		"cert no tls":   {Project: "dop-a-production", Routes: []Route{{ID: "d1", Hostname: "a.example.com", Port: 80, Certificate: "d1"}}},
		"cert traverse": {Project: "dop-a-production", Routes: []Route{{ID: "d1", Hostname: "a.example.com", Port: 80, TLS: true, Certificate: "../x"}}},
	}
	for name, site := range cases {
		if _, err := RenderSite(site, mount); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for _, u := range []string{"ftp://api:8080", "http://user:pw@api:8080", "http://api:8080/path", "http://api:8080?x=1", "api:8080"} {
		if _, err := RenderCore(Core{ACMEUpstream: u}); err == nil {
			t.Errorf("upstream %q accepted", u)
		}
	}
}

func TestValidateRejectsTamperedFiles(t *testing.T) {
	base, err := RenderSite(fullSite(), mount)
	if err != nil {
		t.Fatal(err)
	}
	replace := func(old, repl string) []byte {
		if !strings.Contains(string(base), old) {
			t.Fatalf("fixture does not contain %q", old)
		}
		return []byte(strings.Replace(string(base), old, repl, 1))
	}
	cases := map[string][]byte{
		"no header":        base[len(Header):],
		"template":         replace(`"https://shop.example.com${1}"`, `"{{ env \"X\" }}"`),
		"unknown field":    replace(`"passHostHeader": true`, `"passHostHeader": true, "serversTransport": "x"`),
		"trailing":         append(append([]byte{}, base...), []byte("{}")...),
		"rule":             replace("Host(`shop.example.com`)", "Host(`shop.example.com`) || PathPrefix(`/`)"),
		"wildcard pattern": replace(`^[a-zA-Z0-9-]+\\.preview\\.example\\.com$`, `.*`),
		"server url":       replace(`"http://dop-shop-production:9000"`, `"http://169.254.169.254:80"`),
		"unknown service":  replace(`"service": "dop-shop-production-9000"`, `"service": "other@docker"`),
		"tls on web": replace(`"entryPoints": [
          "web"
        ],`, `"entryPoints": [
          "web"
        ], "tls": {},`),
		"entrypoint":      replace(`"websecure"`, `"admin"`),
		"cert path":       replace(`/etc/traefik/deployops/certs/d-primary.key`, `/etc/shadow`),
		"redirect target": replace(`"https://shop.example.com${1}"`, `"https://evil.example.com/${1}"`),
		"redirect regex":  replace(`"^https?://[^/]+(.*)$"`, `"(.*)"`),
		"redirect scheme": replace(`"scheme": "https"`, `"scheme": "http"`),
		"priority":        replace(`"priority": 50`, `"priority": 999999`),
	}
	for name, content := range cases {
		if _, err := Validate(content, mount); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
