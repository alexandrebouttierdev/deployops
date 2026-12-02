package acme

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"testing"
	"time"
)

func TestDescribeAndParseKey(t *testing.T) {
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	nb := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "app.example.com"},
		Issuer: pkix.Name{CommonName: "Test CA"}, NotBefore: nb, NotAfter: nb.Add(90 * 24 * time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	chain := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	got, err := Describe(chain)
	if err != nil || !got.NotBefore.Equal(nb) || !got.NotAfter.Equal(nb.Add(90*24*time.Hour)) || got.Issuer != "app.example.com" {
		// Self-signed: the issuer is the subject.
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := Describe([]byte("garbage")); err == nil {
		t.Fatal("garbage accepted")
	}

	pk, _ := x509.MarshalPKCS8PrivateKey(k)
	if _, err := parseKey(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pk})); err != nil {
		t.Fatal(err)
	}
	if _, err := parseKey([]byte("nope")); err == nil {
		t.Fatal("invalid key accepted")
	}
	if _, err := NewIssuer(Options{DirectoryURL: "https://ca.test/dir", CAFile: "/nonexistent"}); err == nil {
		t.Fatal("missing CA file accepted")
	}
}
