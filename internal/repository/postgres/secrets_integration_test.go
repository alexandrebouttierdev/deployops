//go:build integration

package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/application"
	"deployops/internal/domain/dnsprovider"
	"deployops/internal/domain/notification"
	"deployops/internal/domain/route"
	"deployops/internal/infrastructure/encryption"
	"deployops/internal/usecase/rotation"
)

// TestKeyRotationCoversEveryEncryptedColumn rotates the key over the
// encrypted columns added after the first rotation test: a forgotten column
// would become unreadable once the previous key is removed (ADR-005).
func TestKeyRotationCoversEveryEncryptedColumn(t *testing.T) {
	ctx, domains, providers, app := domainFixture(t)
	clearUnownedSecrets(t)
	keyA, keyB := testKey(t), testKey(t)
	ringA, _ := encryption.NewKeyring(keyA)
	now := time.Now().UTC().Truncate(time.Microsecond)
	enc := func(plain, context string) []byte {
		ct, err := ringA.Encrypt([]byte(plain), context)
		if err != nil {
			t.Fatal(err)
		}
		return ct
	}

	providerID := uuid.New()
	if _, err := providers.CreateProvider(ctx, dnsprovider.Provider{ID: providerID, Kind: dnsprovider.Cloudflare, Name: "CF", CreatedAt: now},
		enc("dns-token", dnsprovider.TokenContext(providerID))); err != nil {
		t.Fatal(err)
	}
	d, err := domains.CreateDomain(ctx, newDomain(app, application.Production, "rotate.example.com"))
	if err != nil {
		t.Fatal(err)
	}
	if err := domains.EnsureCertificate(ctx, d.ID, now); err != nil {
		t.Fatal(err)
	}
	issued := route.IssuedCertificate{ChainPEM: []byte("chain"), NotBefore: now, NotAfter: now.Add(time.Hour), Issuer: "Test CA"}
	if err := domains.StoreIssuedCertificate(ctx, d.ID, issued, enc("cert-key", route.CertificateKeyContext(d.ID)), now); err != nil {
		t.Fatal(err)
	}
	accountID := uuid.New()
	if _, err := domains.CreateACMEAccount(ctx, route.ACMEAccount{ID: accountID, DirectoryURL: "https://acme.test/dir",
		EncryptedKey: enc("account-key", route.ACMEAccountKeyContext(accountID))}, now); err != nil {
		t.Fatal(err)
	}
	channelID := uuid.New()
	if _, err := NewNotifications(testPool).CreateChannel(ctx, notification.Channel{ID: channelID, Kind: notification.Webhook, Name: "CI",
		Settings: notification.Settings{URL: "https://hooks.example.com"}, Events: []notification.EventType{notification.TaskFailed}, CreatedAt: now},
		enc("hook-secret", notification.SecretContext(channelID))); err != nil {
		t.Fatal(err)
	}

	ringB, _ := encryption.NewKeyring(keyB, keyA)
	// The fixture's Git token is a dummy ciphertext: only its failure is
	// tolerated.
	if rep, _ := rotation.Reencrypt(ctx, NewSecrets(testPool), ringB); rep.Reencrypted != 4 {
		t.Fatalf("Reencrypt = %+v", rep)
	}

	onlyB, _ := encryption.NewKeyring(keyB)
	values, err := NewSecrets(testPool).ListEncrypted(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		kindDNSToken: "dns-token", kindCertKey: "cert-key", kindACMEKey: "account-key", kindNotifSecret: "hook-secret",
	}
	for _, v := range values {
		w, ok := want[v.Kind]
		if !ok {
			continue
		}
		if plain, err := onlyB.Decrypt(v.Ciphertext, v.Context); err != nil || string(plain) != w {
			t.Fatalf("%s %s with the new key alone = %q, %v", v.Kind, v.ID, plain, err)
		}
		delete(want, v.Kind)
	}
	if len(want) != 0 {
		t.Fatalf("kinds not listed: %v", want)
	}
}

// clearUnownedSecrets empties the encrypted tables that the users cascade of
// setup does not reach: rows left by other tests hold dummy ciphertexts.
func clearUnownedSecrets(t *testing.T) {
	t.Helper()
	if _, err := testPool.Exec(context.Background(), "TRUNCATE acme_accounts, dns_providers, notification_channels CASCADE"); err != nil {
		t.Fatal(err)
	}
}
