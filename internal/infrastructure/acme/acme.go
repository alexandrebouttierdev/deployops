// Package acme obtains certificates with lego (ADR-011). Challenges are
// answered by solvers given per request: DeployOps serves HTTP-01 answers
// through its API and creates DNS-01 records with the domain's provider.
package acme

import (
	"context"
	"crypto"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/go-acme/lego/v5/acme"
	"github.com/go-acme/lego/v5/certcrypto"
	"github.com/go-acme/lego/v5/certificate"
	"github.com/go-acme/lego/v5/challenge/dns01"
	"github.com/go-acme/lego/v5/lego"
	"github.com/go-acme/lego/v5/registration"

	"deployops/internal/domain/route"
	"deployops/internal/usecase/certificates"
)

// Options configures the issuer.
type Options struct {
	DirectoryURL string
	// CAFile adds a trusted authority for the ACME server (Pebble, private
	// CA).
	CAFile string
	// Nameservers overrides the resolvers used for DNS-01 checks
	// ("host:port"), mostly for tests.
	Nameservers []string
	// SkipDNSPropagation trusts the provider without checking that the TXT
	// record is visible (tests only).
	SkipDNSPropagation bool
}

// Issuer implements certificates.Issuer with lego.
type Issuer struct {
	opts Options
	http *http.Client
}

// NewIssuer returns an issuer for the directory.
func NewIssuer(o Options) (*Issuer, error) {
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if o.CAFile != "" {
		pemBytes, err := os.ReadFile(o.CAFile)
		if err != nil {
			return nil, fmt.Errorf("read ACME CA file: %w", err)
		}
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, errors.New("ACME CA file contains no certificate")
		}
	}
	client := &http.Client{
		Timeout: 2 * time.Minute,
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			TLSHandshakeTimeout:   30 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
			TLSClientConfig:       &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
		},
	}
	if len(o.Nameservers) > 0 {
		dns01.SetDefaultClient(dns01.NewClient(&dns01.Options{RecursiveNameservers: o.Nameservers, Timeout: 10 * time.Second}))
	}
	return &Issuer{opts: o, http: client}, nil
}

type user struct {
	email string
	key   crypto.Signer
	reg   *acme.ExtendedAccount
}

func (u *user) GetEmail() string                       { return u.email }
func (u *user) GetRegistration() *acme.ExtendedAccount { return u.reg }
func (u *user) GetPrivateKey() crypto.Signer           { return u.key }

func parseKey(pemBytes []byte) (crypto.Signer, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("invalid account key")
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse account key: %w", err)
	}
	signer, ok := k.(crypto.Signer)
	if !ok {
		return nil, errors.New("account key is not a signer")
	}
	return signer, nil
}

// Obtain registers the account (idempotent: an existing account is
// returned for the same key) and issues a certificate for one name.
func (i *Issuer) Obtain(ctx context.Context, req certificates.ObtainRequest) (route.IssuedCertificate, string, error) {
	key, err := parseKey(req.AccountKeyPEM)
	if err != nil {
		return route.IssuedCertificate{}, "", err
	}
	u := &user{email: req.Email, key: key}
	cfg := lego.NewConfig(u)
	cfg.CADirURL = i.opts.DirectoryURL
	cfg.HTTPClient = i.http
	cfg.UserAgent = "deployops"
	client, err := lego.NewClient(cfg)
	if err != nil {
		return route.IssuedCertificate{}, "", fmt.Errorf("acme client: %w", err)
	}
	reg, err := client.Registration.Register(ctx, registration.RegisterOptions{TermsOfServiceAgreed: true})
	if err != nil {
		return route.IssuedCertificate{}, "", fmt.Errorf("acme registration: %w", err)
	}
	u.reg = reg

	switch {
	case req.HTTP != nil:
		if err := client.Challenge.SetHTTP01Provider(httpProvider{req.HTTP}); err != nil {
			return route.IssuedCertificate{}, reg.Location, err
		}
	case req.DNS != nil:
		var opts []dns01.ChallengeOption
		if i.opts.SkipDNSPropagation {
			opts = append(opts, dns01.PropagationWait(0, true))
		}
		if err := client.Challenge.SetDNS01Provider(dnsProvider{req.DNS}, opts...); err != nil {
			return route.IssuedCertificate{}, reg.Location, err
		}
	default:
		return route.IssuedCertificate{}, reg.Location, errors.New("no challenge solver")
	}

	res, err := client.Certificate.Obtain(ctx, certificate.ObtainRequest{
		Domains: []string{req.Hostname}, Bundle: true, KeyType: certcrypto.EC256,
	})
	if err != nil {
		return route.IssuedCertificate{}, reg.Location, err
	}
	issued, err := Describe(res.Certificate)
	if err != nil {
		return route.IssuedCertificate{}, reg.Location, err
	}
	issued.ChainPEM, issued.KeyPEM = res.Certificate, res.PrivateKey
	return issued, reg.Location, nil
}

// Describe reads the validity and issuer of the leaf of a PEM chain.
func Describe(chainPEM []byte) (route.IssuedCertificate, error) {
	block, _ := pem.Decode(chainPEM)
	if block == nil || block.Type != "CERTIFICATE" {
		return route.IssuedCertificate{}, errors.New("no certificate in the chain")
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return route.IssuedCertificate{}, fmt.Errorf("parse certificate: %w", err)
	}
	issuer := leaf.Issuer.CommonName
	if issuer == "" && len(leaf.Issuer.Organization) > 0 {
		issuer = leaf.Issuer.Organization[0]
	}
	return route.IssuedCertificate{NotBefore: leaf.NotBefore, NotAfter: leaf.NotAfter, Issuer: issuer}, nil
}

type httpProvider struct{ s certificates.HTTPSolver }

func (p httpProvider) Present(ctx context.Context, _, token, keyAuth string) error {
	return p.s.Present(ctx, token, keyAuth)
}

func (p httpProvider) CleanUp(ctx context.Context, _, token, _ string) error {
	return p.s.CleanUp(ctx, token)
}

type dnsProvider struct{ s certificates.DNSSolver }

func (p dnsProvider) Present(ctx context.Context, domain, _, keyAuth string) error {
	info := dns01.GetChallengeInfo(ctx, domain, keyAuth)
	return p.s.Present(ctx, strings.TrimSuffix(info.EffectiveFQDN, "."), info.Value)
}

func (p dnsProvider) CleanUp(ctx context.Context, domain, _, keyAuth string) error {
	info := dns01.GetChallengeInfo(ctx, domain, keyAuth)
	return p.s.CleanUp(ctx, strings.TrimSuffix(info.EffectiveFQDN, "."), info.Value)
}

// Timeout lets DNS records propagate (Cloudflare is usually seconds).
func (p dnsProvider) Timeout() (timeout, interval time.Duration) {
	return 5 * time.Minute, 5 * time.Second
}
