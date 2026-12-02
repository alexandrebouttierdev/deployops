//go:build integration

package postgres

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/application"
	"deployops/internal/domain/dnsprovider"
	"deployops/internal/domain/route"
)

func domainFixture(t *testing.T) (context.Context, *Domains, *DNSProviders, application.Application) {
	t.Helper()
	ctx, apps, _, connID := appFixture(t)
	app, err := apps.CreateApplication(ctx, newApp("routed", application.Production, application.Staging), connID, repo42)
	if err != nil {
		t.Fatal(err)
	}
	return ctx, NewDomains(testPool), NewDNSProviders(testPool), app
}

func newDomain(app application.Application, env application.Environment, host string) route.Domain {
	now := time.Now().UTC().Truncate(time.Microsecond)
	return route.Domain{
		ID: uuid.New(), ApplicationID: app.ID, Environment: env, Hostname: host, TargetPort: 8080,
		TLS: route.TLSHTTP01, RedirectHTTPS: true, CreatedAt: now,
	}
}

func TestDomainsLifecycle(t *testing.T) {
	ctx, domains, _, app := domainFixture(t)
	primary := newDomain(app, application.Production, "shop.example.com")
	primary.IsPrimary = true
	p, err := domains.CreateDomain(ctx, primary)
	if err != nil {
		t.Fatal(err)
	}
	if p.DNSStatus != route.DNSUnknown || !p.IsPrimary || p.TLS != route.TLSHTTP01 {
		t.Fatalf("created %+v", p)
	}
	if _, err := domains.CreateDomain(ctx, newDomain(app, application.Staging, "shop.example.com")); !errors.Is(err, route.ErrHostnameTaken) {
		t.Fatalf("duplicate hostname: %v", err)
	}
	second := newDomain(app, application.Production, "www.shop.example.com")
	second.IsPrimary = true
	if _, err := domains.CreateDomain(ctx, second); !errors.Is(err, route.ErrPrimaryTaken) {
		t.Fatalf("second primary: %v", err)
	}
	second.IsPrimary, second.RedirectToPrimary = false, true
	w, err := domains.CreateDomain(ctx, second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := domains.CreateDomain(ctx, newDomain(app, application.Development, "dev.example.com")); !errors.Is(err, application.ErrEnvironmentNotFound) {
		t.Fatalf("missing environment: %v", err)
	}

	// Switching the primary clears the redirection of the new primary.
	np, err := domains.SetPrimary(ctx, w.ID, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !np.IsPrimary || np.RedirectToPrimary {
		t.Fatalf("new primary %+v", np)
	}
	if old, _ := domains.GetDomain(ctx, p.ID); old.IsPrimary {
		t.Fatal("old primary kept")
	}
	list, err := domains.ListEnvironmentDomains(ctx, app.ID, application.Production)
	if err != nil || len(list) != 2 || list[0].ID != w.ID {
		t.Fatalf("list %v %v", list, err)
	}

	checked, err := domains.RecordDNSCheck(ctx, p.ID, route.DNSMismatch, "Adresses inattendues", time.Now())
	if err != nil || checked.DNSStatus != route.DNSMismatch || checked.DNSCheckedAt == nil {
		t.Fatalf("dns check %+v %v", checked, err)
	}
	upd := checked
	upd.TargetPort, upd.TLS, upd.RedirectHTTPS = 9000, route.TLSNone, false
	upd.UpdatedAt = time.Now()
	if got, err := domains.UpdateDomain(ctx, upd); err != nil || got.TargetPort != 9000 || got.TLS != route.TLSNone {
		t.Fatalf("update %+v %v", got, err)
	}
	upd.RedirectHTTPS = true // rejected by the CHECK constraint
	if _, err := domains.UpdateDomain(ctx, upd); err == nil {
		t.Fatal("redirect without TLS accepted by the database")
	}

	targets, err := domains.ListDomainEnvironments(ctx)
	if err != nil || len(targets) != 1 || targets[0].Environment != application.Production {
		t.Fatalf("targets %v %v", targets, err)
	}
	if err := domains.DeleteDomain(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if err := domains.DeleteDomain(ctx, p.ID); !errors.Is(err, route.ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
}

func TestDomainHostnameCheckConstraint(t *testing.T) {
	ctx, domains, _, app := domainFixture(t)
	for _, h := range []string{"UPPER.example.com", "bad_host.example.com", "a.*.example.com", "example"} {
		if _, err := domains.CreateDomain(ctx, newDomain(app, application.Production, h)); err == nil {
			t.Errorf("%q accepted", h)
		}
	}
	wild := newDomain(app, application.Production, "*.example.com") // http01 on a wildcard
	if _, err := domains.CreateDomain(ctx, wild); err == nil {
		t.Error("wildcard with http01 accepted")
	}
}

func TestCertificatesAndChallenges(t *testing.T) {
	ctx, domains, _, app := domainFixture(t)
	d, err := domains.CreateDomain(ctx, newDomain(app, application.Production, "secure.example.com"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := domains.EnsureCertificate(ctx, d.ID, now); err != nil {
		t.Fatal(err)
	}
	due, err := domains.ListCertificatesToIssue(ctx, now, 30*24*time.Hour, 10)
	if err != nil || !slices.Equal(due, []uuid.UUID{d.ID}) {
		t.Fatalf("due %v %v", due, err)
	}

	n, err := domains.RecordCertificateFailure(ctx, d.ID, "défi refusé", now, func(f int) time.Time { return now.Add(route.RetryDelay(f)) })
	if err != nil || n != 1 {
		t.Fatalf("failure %d %v", n, err)
	}
	c, _ := domains.GetCertificate(ctx, d.ID)
	if c.Status != route.CertFailed || c.Failures != 1 || !c.NextAttemptAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("after failure %+v", c)
	}
	if due, _ := domains.ListCertificatesToIssue(ctx, now, 30*24*time.Hour, 10); len(due) != 0 {
		t.Fatal("back-off ignored")
	}

	issued := route.IssuedCertificate{ChainPEM: []byte("chain"), NotBefore: now, NotAfter: now.Add(90 * 24 * time.Hour), Issuer: "Test CA"}
	if err := domains.StoreIssuedCertificate(ctx, d.ID, issued, []byte{1, 2, 3}, now); err != nil {
		t.Fatal(err)
	}
	c, _ = domains.GetCertificate(ctx, d.ID)
	if c.Status != route.CertValid || c.Failures != 0 || !c.NextAttemptAt.IsZero() || c.Issuer != "Test CA" {
		t.Fatalf("after issue %+v", c)
	}
	usable, err := domains.ListUsableCertificates(ctx, now)
	if err != nil || len(usable) != 1 || string(usable[0].ChainPEM) != "chain" {
		t.Fatalf("usable %v %v", usable, err)
	}
	// A failed renewal keeps the still valid certificate.
	if _, err := domains.RecordCertificateFailure(ctx, d.ID, "x", now, func(f int) time.Time { return now.Add(route.RetryDelay(f)) }); err != nil {
		t.Fatal(err)
	}
	if c, _ = domains.GetCertificate(ctx, d.ID); c.Status != route.CertValid {
		t.Fatalf("renewal failure %+v", c)
	}
	if due, _ := domains.ListCertificatesToIssue(ctx, now.Add(80*24*time.Hour), 30*24*time.Hour, 10); len(due) != 1 {
		t.Fatal("expiring certificate not due")
	}
	states, err := domains.ListCertificates(ctx, []uuid.UUID{d.ID, uuid.New()})
	if err != nil || len(states) != 1 {
		t.Fatalf("states %v %v", states, err)
	}

	// ACME account: a second creation returns the first one.
	acc := route.ACMEAccount{ID: uuid.New(), DirectoryURL: "https://acme.test/dir", EncryptedKey: []byte{9}}
	a1, err := domains.CreateACMEAccount(ctx, acc, now)
	if err != nil {
		t.Fatal(err)
	}
	acc.ID = uuid.New()
	if a2, err := domains.CreateACMEAccount(ctx, acc, now); err != nil || a2.ID != a1.ID {
		t.Fatalf("second account %v %v", a2, err)
	}
	if err := domains.UpdateACMEAccount(ctx, a1.ID, "https://acme.test/acct/1", "ops@example.com"); err != nil {
		t.Fatal(err)
	}

	tok := "tok_ABCDEFGHIJKLMNOP"
	if err := domains.PutHTTPChallenge(ctx, tok, tok+".thumb", now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if ka, err := domains.GetHTTPChallenge(ctx, tok, now); err != nil || ka != tok+".thumb" {
		t.Fatalf("challenge %q %v", ka, err)
	}
	if _, err := domains.GetHTTPChallenge(ctx, tok, now.Add(2*time.Hour)); !errors.Is(err, route.ErrNotFound) {
		t.Fatalf("expired challenge %v", err)
	}
	if n, err := domains.PurgeHTTPChallenges(ctx, now.Add(2*time.Hour)); err != nil || n != 1 {
		t.Fatalf("purge %d %v", n, err)
	}
	if err := domains.PutHTTPChallenge(ctx, "bad token", "x", now); err == nil {
		t.Fatal("invalid token accepted")
	}
}

func TestDNSProvidersAndRecords(t *testing.T) {
	ctx, domains, providers, app := domainFixture(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	p, err := providers.CreateProvider(ctx, dnsprovider.Provider{ID: uuid.New(), Kind: dnsprovider.Cloudflare, Name: "Cloudflare", CreatedAt: now}, []byte{1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := providers.CreateProvider(ctx, dnsprovider.Provider{ID: uuid.New(), Kind: dnsprovider.Cloudflare, Name: "Cloudflare", CreatedAt: now}, []byte{1}); !errors.Is(err, dnsprovider.ErrNameTaken) {
		t.Fatalf("duplicate name: %v", err)
	}
	if _, tok, err := providers.GetProvider(ctx, p.ID); err != nil || len(tok) != 1 {
		t.Fatalf("get %v", err)
	}
	if got, err := providers.RecordVerification(ctx, p.ID, dnsprovider.StatusInvalid, "jeton révoqué", now); err != nil || got.Status != dnsprovider.StatusInvalid {
		t.Fatalf("verification %+v %v", got, err)
	}
	if got, err := providers.ReplaceToken(ctx, p.ID, []byte{2}, now); err != nil || got.Status != dnsprovider.StatusActive || got.LastError != "" {
		t.Fatalf("replace %+v %v", got, err)
	}

	d := newDomain(app, application.Production, "managed.example.com")
	d.DNSProviderID, d.ManageDNS = p.ID, true
	d, err = domains.CreateDomain(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	if err := domains.SetZone(ctx, d.ID, "zone-1"); err != nil {
		t.Fatal(err)
	}
	if err := providers.DeleteProvider(ctx, p.ID); !errors.Is(err, dnsprovider.ErrInUse) {
		t.Fatalf("delete used provider: %v", err)
	}
	rec, err := providers.CreateRecord(ctx, dnsprovider.Record{
		DomainID: d.ID, ProviderID: p.ID, ZoneID: "zone-1", ProviderRecordID: "rec-1", Type: dnsprovider.RecordA,
		Name: d.Hostname, Content: "203.0.113.10",
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := providers.UpdateRecordContent(ctx, rec.ID, "203.0.113.11", now); err != nil {
		t.Fatal(err)
	}
	if recs, _ := providers.ListDomainRecords(ctx, d.ID); len(recs) != 1 || recs[0].Content != "203.0.113.11" {
		t.Fatalf("records %v", recs)
	}
	if err := domains.DeleteDomain(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	orphans, err := providers.ListOrphanRecords(ctx, 10)
	if err != nil || len(orphans) != 1 || orphans[0].DomainID != uuid.Nil {
		t.Fatalf("orphans %v %v", orphans, err)
	}
	// The record still references the provider.
	if err := providers.DeleteProvider(ctx, p.ID); !errors.Is(err, dnsprovider.ErrInUse) {
		t.Fatalf("delete provider with records: %v", err)
	}
	if err := providers.DeleteRecord(ctx, rec.ID); err != nil {
		t.Fatal(err)
	}
	if err := providers.DeleteProvider(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
}
