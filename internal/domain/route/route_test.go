package route

import (
	"errors"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
)

func TestNormalizeHostname(t *testing.T) {
	ok := map[string]string{
		"App.Example.COM.":       "app.example.com",
		" shop.example.com ":     "shop.example.com",
		"*.preview.example.com":  "*.preview.example.com",
		"xn--caf-dma.example.fr": "xn--caf-dma.example.fr",
		"a-b.c1.io":              "a-b.c1.io",
	}
	for in, want := range ok {
		got, err := NormalizeHostname(in)
		if err != nil || got != want {
			t.Errorf("%q: got %q, %v", in, got, err)
		}
	}
	bad := []string{
		"", "example", "localhost", "app.localhost", "192.168.1.10", "[::1]", "::1", "1.2.3.4.5",
		"café.example.fr", "-a.example.com", "a-.example.com", "a_b.example.com", "a..example.com",
		"*.com", "a.*.example.com", "**.example.com", "*example.com", "app.example.com`)",
		strings.Repeat("a", 64) + ".example.com", strings.Repeat("abcdefghi.", 26) + "com",
	}
	for _, in := range bad {
		if got, err := NormalizeHostname(in); err == nil {
			t.Errorf("%q accepted as %q", in, got)
		}
	}
}

func TestDomainValidate(t *testing.T) {
	provider := uuid.New()
	base := Domain{Hostname: "app.example.com", TargetPort: 8080, TLS: TLSHTTP01, RedirectHTTPS: true}
	if err := base.Validate(); err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(d *Domain){
		"port":            func(d *Domain) { d.TargetPort = 0 },
		"tls":             func(d *Domain) { d.TLS = "acme" },
		"https no tls":    func(d *Domain) { d.TLS = TLSNone },
		"wildcard http01": func(d *Domain) { d.Hostname = "*.example.com" },
		"wildcard primary": func(d *Domain) {
			d.Hostname, d.TLS, d.DNSProviderID, d.IsPrimary = "*.example.com", TLSDNS01, provider, true
		},
		"dns01 provider":  func(d *Domain) { d.TLS = TLSDNS01 },
		"manage provider": func(d *Domain) { d.ManageDNS = true },
		"self redirect":   func(d *Domain) { d.IsPrimary, d.RedirectToPrimary = true, true },
	}
	for name, mut := range cases {
		d := base
		mut(&d)
		if err := d.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	w := Domain{Hostname: "*.example.com", TargetPort: 80, TLS: TLSDNS01, DNSProviderID: provider}
	if err := w.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestCheckName(t *testing.T) {
	if CheckName("*.example.com") != "deployops-dns-check.example.com" || CheckName("a.example.com") != "a.example.com" {
		t.Fatal("CheckName")
	}
}

func TestEvaluateDNS(t *testing.T) {
	a := netip.MustParseAddr
	expected := []netip.Addr{a("203.0.113.10"), a("2001:db8::10")}
	cases := []struct {
		found    []netip.Addr
		expected []netip.Addr
		want     DNSStatus
	}{
		{nil, expected, DNSUnresolved},
		{[]netip.Addr{a("203.0.113.10")}, expected, DNSOK},
		{[]netip.Addr{a("::ffff:203.0.113.10"), a("2001:db8::10")}, expected, DNSOK},
		{[]netip.Addr{a("203.0.113.10"), a("198.51.100.7")}, expected, DNSMismatch},
		{[]netip.Addr{a("198.51.100.7")}, nil, DNSOK},
	}
	for i, c := range cases {
		got, detail := EvaluateDNS(c.found, c.expected)
		if got != c.want || detail == "" {
			t.Errorf("case %d: got %s (%s)", i, got, detail)
		}
	}
	_, detail := EvaluateDNS([]netip.Addr{a("198.51.100.7")}, expected)
	if !strings.Contains(detail, "198.51.100.7") || !strings.Contains(detail, "203.0.113.10") {
		t.Fatalf("detail %q", detail)
	}
}

func TestCertificateSchedule(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	renew := 30 * 24 * time.Hour
	var none Certificate
	if !none.NeedsIssue(now, renew) || none.HasUsable(now) || !none.Due(now) {
		t.Fatal("empty certificate")
	}
	fresh := Certificate{NotAfter: now.Add(60 * 24 * time.Hour)}
	if fresh.NeedsIssue(now, renew) || !fresh.HasUsable(now) {
		t.Fatal("fresh certificate")
	}
	soon := Certificate{NotAfter: now.Add(10 * 24 * time.Hour)}
	if !soon.NeedsIssue(now, renew) || !soon.HasUsable(now) {
		t.Fatal("expiring certificate")
	}
	later := Certificate{NextAttemptAt: now.Add(time.Minute)}
	if later.Due(now) {
		t.Fatal("back-off ignored")
	}
	if RetryDelay(1) != time.Hour || RetryDelay(2) != 6*time.Hour || RetryDelay(9) != 24*time.Hour {
		t.Fatal("RetryDelay")
	}
}

func TestValidConsoleHost(t *testing.T) {
	for _, ok := range []string{"192.168.1.28", "10.0.0.5", "deployops.lan", "nas.home.arpa", "deployops", "srv-01"} {
		if !ValidConsoleHost(ok) {
			t.Errorf("%q refused", ok)
		}
	}
	for _, bad := range []string{"", "0.0.0.0", "192.168.1", "192.168.001.028", "::1", "fd00::1", "*.lan", "1234",
		"-bad", "bad-", "deploy ops", "Host(`x`)", "deployops.lan:80"} {
		if ValidConsoleHost(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}

// On the local network (ADR-017), domains are plain HTTP: no certificate,
// no redirection to HTTPS, no record managed by a DNS provider; a wildcard
// needs no DNS-01 challenge.
func TestDomainValidateLAN(t *testing.T) {
	provider := uuid.New()
	for _, ok := range []Domain{
		{Hostname: "app.lan", TargetPort: 8080, TLS: TLSNone, IsPrimary: true},
		{Hostname: "*.apps.lan", TargetPort: 8080, TLS: TLSNone},
	} {
		if err := ok.ValidateLAN(); err != nil {
			t.Errorf("%s: %v", ok.Hostname, err)
		}
	}
	for field, d := range map[string]Domain{
		"tls":            {Hostname: "app.lan", TargetPort: 80, TLS: TLSHTTP01},
		"redirect_https": {Hostname: "app.lan", TargetPort: 80, TLS: TLSNone, RedirectHTTPS: true},
		"manage_dns":     {Hostname: "app.lan", TargetPort: 80, TLS: TLSNone, ManageDNS: true, DNSProviderID: provider},
	} {
		err := d.ValidateLAN()
		var e *apperror.Error
		if !errors.As(err, &e) || len(e.Details) != 1 || e.Details[0].Field != field || !strings.Contains(e.Details[0].Message, "réseau local") {
			t.Errorf("%s: %v", field, err)
		}
	}
}
