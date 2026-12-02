package httpapi

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/application"
	"deployops/internal/domain/authz"
	"deployops/internal/domain/dnsprovider"
	"deployops/internal/domain/route"
	"deployops/internal/usecase/certificates"
	"deployops/internal/usecase/domains"
)

type stubDomains struct {
	lastEnv string
	lastIn  domains.Input
	calls   []string
}

func view() domains.View {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	return domains.View{
		Domain: route.Domain{
			ID: uuid.New(), ApplicationID: appID, Environment: application.Production, Hostname: "shop.example.com",
			TargetPort: 8080, TLS: route.TLSHTTP01, RedirectHTTPS: true, IsPrimary: true, DNSStatus: route.DNSOK,
			DNSCheckedAt: &now, CreatedAt: now, UpdatedAt: now,
		},
		Certificate: &route.Certificate{Status: route.CertValid, NotAfter: now.Add(90 * 24 * time.Hour), Issuer: "R12"},
	}
}

func (s *stubDomains) List(context.Context, authz.Principal, uuid.UUID) ([]domains.View, error) {
	return []domains.View{view()}, nil
}
func (s *stubDomains) Create(_ context.Context, _ authz.Principal, _ uuid.UUID, env string, in domains.Input) (domains.View, error) {
	s.lastEnv, s.lastIn = env, in
	if in.Hostname == "taken.example.com" {
		return domains.View{}, apperror.New(apperror.KindConflict, "Ce nom de domaine est déjà utilisé.")
	}
	return view(), nil
}
func (s *stubDomains) Update(_ context.Context, _ authz.Principal, _ uuid.UUID, in domains.Input) (domains.View, error) {
	s.lastIn = in
	return view(), nil
}
func (s *stubDomains) SetPrimary(context.Context, authz.Principal, uuid.UUID) (domains.View, error) {
	s.calls = append(s.calls, "primary")
	return view(), nil
}
func (s *stubDomains) Delete(context.Context, authz.Principal, uuid.UUID) error {
	s.calls = append(s.calls, "delete")
	return nil
}
func (s *stubDomains) CheckDNS(context.Context, authz.Principal, uuid.UUID) (domains.View, error) {
	s.calls = append(s.calls, "dns")
	return view(), nil
}
func (s *stubDomains) RequestCertificate(context.Context, authz.Principal, uuid.UUID) (domains.View, error) {
	s.calls = append(s.calls, "certificate")
	return view(), nil
}

type stubProviders struct{ lastToken string }

func (s *stubProviders) List(context.Context, authz.Principal) ([]dnsprovider.Provider, error) {
	return []dnsprovider.Provider{{ID: uuid.New(), Kind: dnsprovider.Cloudflare, Name: "CF", Status: dnsprovider.StatusActive}}, nil
}
func (s *stubProviders) Create(_ context.Context, _ authz.Principal, name, token string) (dnsprovider.Provider, error) {
	s.lastToken = token
	return dnsprovider.Provider{ID: uuid.New(), Kind: dnsprovider.Cloudflare, Name: name, Status: dnsprovider.StatusActive}, nil
}
func (s *stubProviders) Update(_ context.Context, _ authz.Principal, id uuid.UUID, name, token string) (dnsprovider.Provider, error) {
	s.lastToken = token
	return dnsprovider.Provider{ID: id, Name: name}, nil
}
func (s *stubProviders) Verify(_ context.Context, _ authz.Principal, id uuid.UUID) (dnsprovider.Provider, error) {
	return dnsprovider.Provider{ID: id, Status: dnsprovider.StatusInvalid}, nil
}
func (s *stubProviders) Delete(context.Context, authz.Principal, uuid.UUID) error { return nil }

type stubChallenges map[string]string

func (s stubChallenges) HTTPChallengeAnswer(_ context.Context, token string) (string, error) {
	ka, ok := s[token]
	if !ok {
		return "", certificates.ErrUnknownChallenge
	}
	return ka, nil
}

func TestDomainRoutes(t *testing.T) {
	stub := &stubDomains{}
	h, ck := newFeatureRouter(t, Dependencies{Domains: stub})
	app := "/api/v1/applications/" + appID.String()

	rec := send(h, authed(req{method: "GET", path: app + "/domains"}, ck))
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, `"hostname":"shop.example.com"`) ||
		!strings.Contains(body, `"dns":{"status":"ok"`) || !strings.Contains(body, `"certificate":{"status":"valid"`) ||
		!strings.Contains(body, `"dns_provider_id":null`) || !strings.Contains(body, `"not_before":null`) {
		t.Fatalf("list = %d %s", rec.Code, body)
	}

	provider := uuid.New()
	rec = send(h, authed(req{method: "POST", path: app + "/environments/production/domains",
		body: `{"hostname":"*.preview.example.com","tls":"dns01","target_port":9000,"dns_provider_id":"` + provider.String() + `","manage_dns":true}`}, ck))
	if rec.Code != http.StatusCreated || stub.lastEnv != "production" || stub.lastIn.Hostname != "*.preview.example.com" ||
		stub.lastIn.TLS != route.TLSDNS01 || *stub.lastIn.TargetPort != 9000 || stub.lastIn.DNSProviderID != provider || !stub.lastIn.ManageDNS ||
		stub.lastIn.RedirectHTTPS != nil {
		t.Fatalf("create = %d %s %+v", rec.Code, rec.Body.String(), stub.lastIn)
	}
	rec = send(h, authed(req{method: "POST", path: app + "/environments/production/domains", body: `{"hostname":"x.example.com","dns_provider_id":"nope"}`}, ck))
	if rec.Code != http.StatusUnprocessableEntity && rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid provider id = %d", rec.Code)
	}
	rec = send(h, authed(req{method: "POST", path: app + "/environments/production/domains", body: `{"hostname":"taken.example.com"}`}, ck))
	if rec.Code != http.StatusConflict {
		t.Fatalf("conflict = %d", rec.Code)
	}

	id := uuid.New().String()
	rec = send(h, authed(req{method: "PATCH", path: "/api/v1/domains/" + id, body: `{"tls":"none","redirect_https":false,"dns_provider_id":null}`}, ck))
	if rec.Code != http.StatusOK || stub.lastIn.TLS != route.TLSNone || *stub.lastIn.RedirectHTTPS || stub.lastIn.DNSProviderID != uuid.Nil {
		t.Fatalf("update = %d %+v", rec.Code, stub.lastIn)
	}
	for _, path := range []string{"/primary", "/dns-check", "/certificate"} {
		if rec := send(h, authed(req{method: "POST", path: "/api/v1/domains/" + id + path}, ck)); rec.Code != http.StatusOK {
			t.Fatalf("%s = %d", path, rec.Code)
		}
	}
	if rec := send(h, authed(req{method: "DELETE", path: "/api/v1/domains/" + id}, ck)); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d", rec.Code)
	}
	if strings.Join(stub.calls, ",") != "primary,dns,certificate,delete" {
		t.Fatalf("calls %v", stub.calls)
	}
	if rec := send(h, req{method: "GET", path: app + "/domains"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous = %d", rec.Code)
	}
}

func TestDNSProviderRoutesNeverReturnTokens(t *testing.T) {
	stub := &stubProviders{}
	h, ck := newFeatureRouter(t, Dependencies{DNSProviders: stub})
	rec := send(h, authed(req{method: "POST", path: "/api/v1/dns-providers", body: `{"name":"CF","token":"cf-secret-token-0123456789"}`}, ck))
	if rec.Code != http.StatusCreated || strings.Contains(rec.Body.String(), "cf-secret-token") || stub.lastToken != "cf-secret-token-0123456789" {
		t.Fatalf("create = %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"kind":"cloudflare"`) {
		t.Fatalf("body %s", rec.Body.String())
	}
	id := uuid.New().String()
	for _, r := range []req{
		{method: "GET", path: "/api/v1/dns-providers"},
		{method: "PATCH", path: "/api/v1/dns-providers/" + id, body: `{"name":"CF2"}`},
		{method: "POST", path: "/api/v1/dns-providers/" + id + "/verify"},
	} {
		if rec := send(h, authed(r, ck)); rec.Code != http.StatusOK {
			t.Fatalf("%s %s = %d", r.method, r.path, rec.Code)
		}
	}
	if rec := send(h, authed(req{method: "DELETE", path: "/api/v1/dns-providers/" + id}, ck)); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d", rec.Code)
	}
}

func TestACMEChallengeRouteIsPublic(t *testing.T) {
	h, _ := newFeatureRouter(t, Dependencies{Challenges: stubChallenges{"tok_abcdefghijklmnop": "tok_abcdefghijklmnop.thumb"}})
	rec := send(h, req{method: "GET", path: "/.well-known/acme-challenge/tok_abcdefghijklmnop"})
	if rec.Code != http.StatusOK || rec.Body.String() != "tok_abcdefghijklmnop.thumb" ||
		!strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("answer = %d %q %v", rec.Code, rec.Body.String(), rec.Header())
	}
	if rec := send(h, req{method: "GET", path: "/.well-known/acme-challenge/unknown_token_xxxxxxxx"}); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown = %d", rec.Code)
	}
}
