package encryption

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func newKey32(t *testing.T) []byte {
	t.Helper()
	s, err := GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := ParseKey(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRoundTrip(t *testing.T) {
	k, err := NewKeyring(newKey32(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, plain := range [][]byte{{}, []byte("ghp_secret-token"), bytes.Repeat([]byte("x"), 1<<16)} {
		ct, err := k.Encrypt(plain, "git_connection:1:access_token")
		if err != nil {
			t.Fatal(err)
		}
		if len(plain) > 4 && bytes.Contains(ct, plain[:5]) {
			t.Fatal("ciphertext must not contain the plaintext")
		}
		if len(ct) != len(plain)+overhead {
			t.Fatalf("len = %d, want %d", len(ct), len(plain)+overhead)
		}
		got, err := k.Decrypt(ct, "git_connection:1:access_token")
		if err != nil || !bytes.Equal(got, plain) {
			t.Fatalf("Decrypt = %q, %v", got, err)
		}
	}
}

func TestNoncesDiffer(t *testing.T) {
	k, _ := NewKeyring(newKey32(t))
	a, _ := k.Encrypt([]byte("same"), "ctx")
	b, _ := k.Encrypt([]byte("same"), "ctx")
	if bytes.Equal(a, b) {
		t.Fatal("two encryptions of the same value must differ")
	}
}

func TestContextIsBound(t *testing.T) {
	k, _ := NewKeyring(newKey32(t))
	ct, _ := k.Encrypt([]byte("value"), "application_env_var:app1:production:DB_PASSWORD")
	if _, err := k.Decrypt(ct, "application_env_var:app2:production:DB_PASSWORD"); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("other context = %v, want ErrDecrypt", err)
	}
}

func TestTamperingIsDetected(t *testing.T) {
	k, _ := NewKeyring(newKey32(t))
	ct, _ := k.Encrypt([]byte("value"), "ctx")
	for i := 1 + keyIDSize; i < len(ct); i++ { // nonce and sealed data
		altered := bytes.Clone(ct)
		altered[i] ^= 0x01
		if _, err := k.Decrypt(altered, "ctx"); !errors.Is(err, ErrDecrypt) {
			t.Fatalf("flipping byte %d = %v, want ErrDecrypt", i, err)
		}
	}
}

func TestMalformedAndUnknownKey(t *testing.T) {
	k, _ := NewKeyring(newKey32(t))
	other, _ := NewKeyring(newKey32(t))
	ct, _ := other.Encrypt([]byte("v"), "ctx")

	if _, err := k.Decrypt(ct, "ctx"); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("foreign key = %v, want ErrUnknownKey", err)
	}
	for _, bad := range [][]byte{nil, {formatV1}, bytes.Repeat([]byte{0}, overhead)} {
		if _, err := k.Decrypt(bad, "ctx"); !errors.Is(err, ErrMalformed) {
			t.Fatalf("Decrypt(%x) = %v, want ErrMalformed", bad, err)
		}
	}
}

func TestRotation(t *testing.T) {
	oldKey, newKeyBytes := newKey32(t), newKey32(t)
	before, _ := NewKeyring(oldKey)
	ct, _ := before.Encrypt([]byte("token"), "ctx")

	after, err := NewKeyring(newKeyBytes, oldKey)
	if err != nil {
		t.Fatal(err)
	}
	if !after.NeedsReencryption(ct) {
		t.Fatal("value encrypted with the previous key must need re-encryption")
	}
	plain, err := after.Decrypt(ct, "ctx")
	if err != nil || string(plain) != "token" {
		t.Fatalf("previous key must still decrypt: %q, %v", plain, err)
	}
	fresh, _ := after.Encrypt(plain, "ctx")
	if after.NeedsReencryption(fresh) {
		t.Fatal("value encrypted with the current key must not need re-encryption")
	}

	// Once the previous key is removed, old values are unreadable.
	done, _ := NewKeyring(newKeyBytes)
	if _, err := done.Decrypt(ct, "ctx"); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("after rotation = %v, want ErrUnknownKey", err)
	}
	if _, err := done.Decrypt(fresh, "ctx"); err != nil {
		t.Fatal(err)
	}
}

func TestInvalidKeys(t *testing.T) {
	if _, err := NewKeyring(make([]byte, 16)); err == nil {
		t.Fatal("a 16-byte key must be rejected")
	}
	if _, err := NewKeyring(newKey32(t), []byte("short")); err == nil {
		t.Fatal("an invalid previous key must be rejected")
	}
	for _, s := range []string{"", "not base64!", "c2hvcnQ="} {
		if _, err := ParseKey(s); err == nil {
			t.Errorf("ParseKey(%q) must fail", s)
		}
	}
	s, _ := GenerateKey(nil)
	url := strings.NewReplacer("+", "-", "/", "_", "=", "").Replace(s)
	a, _ := ParseKey(s)
	b, err := ParseKey(url)
	if err != nil || !bytes.Equal(a, b) {
		t.Fatalf("URL-safe unpadded form must be accepted: %v", err)
	}
}

func TestKeyIDIsStableAndOpaque(t *testing.T) {
	raw := newKey32(t)
	k1, _ := NewKeyring(raw)
	k2, _ := NewKeyring(raw)
	if k1.CurrentKeyID() != k2.CurrentKeyID() || len(k1.CurrentKeyID()) != 16 {
		t.Fatalf("key id = %q / %q", k1.CurrentKeyID(), k2.CurrentKeyID())
	}
	if bytes.Contains(raw, []byte(k1.CurrentKeyID())) {
		t.Fatal("key id must not reveal the key")
	}
}
