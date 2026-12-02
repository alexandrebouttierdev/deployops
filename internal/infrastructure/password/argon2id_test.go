package password

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"
)

// fastParams keep unit tests quick; production uses DefaultParams.
var fastParams = Params{Memory: 64, Iterations: 1, Parallelism: 1, SaltLength: 16, KeyLength: 32}

var phc = regexp.MustCompile(`^\$argon2id\$v=19\$m=64,t=1,p=1\$[A-Za-z0-9+/]{22}\$[A-Za-z0-9+/]{43}$`)

func TestHashAndVerify(t *testing.T) {
	ctx := context.Background()
	h := NewHasher(fastParams, 2)

	encoded, err := h.Hash(ctx, "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if !phc.MatchString(encoded) {
		t.Fatalf("hash is not PHC encoded: %s", encoded)
	}
	if strings.Contains(encoded, "correct horse") {
		t.Fatal("hash must not contain the password")
	}

	if ok, err := h.Verify(ctx, "correct horse battery staple", encoded); err != nil || !ok {
		t.Fatalf("Verify(right) = %v, %v", ok, err)
	}
	if ok, err := h.Verify(ctx, "wrong password", encoded); err != nil || ok {
		t.Fatalf("Verify(wrong) = %v, %v", ok, err)
	}

	again, _ := h.Hash(ctx, "correct horse battery staple")
	if again == encoded {
		t.Fatal("salts must differ between two hashes")
	}
}

func TestVerifyUsesStoredParams(t *testing.T) {
	ctx := context.Background()
	old := NewHasher(fastParams, 1)
	encoded, _ := old.Hash(ctx, "password-from-v1")

	newer := NewHasher(Params{Memory: 128, Iterations: 2, Parallelism: 1, SaltLength: 16, KeyLength: 32}, 1)
	if ok, err := newer.Verify(ctx, "password-from-v1", encoded); err != nil || !ok {
		t.Fatalf("hash with old params must still verify: %v, %v", ok, err)
	}
	if !newer.NeedsRehash(encoded) {
		t.Fatal("hash with old params must need a rehash")
	}
	if old.NeedsRehash(encoded) {
		t.Fatal("hash with current params must not need a rehash")
	}
}

// TestKnownVector checks interoperability with the reference implementation:
// password "password", salt "somesalt", t=2, m=64, p=1, 24-byte key
// (vector 068d62b2…41f7 from the golang.org/x/crypto/argon2 test suite).
func TestKnownVector(t *testing.T) {
	const encoded = "$argon2id$v=19$m=64,t=2,p=1$c29tZXNhbHQ$Bo1ismRVk2qm6+YAYLCmWHDb+j3fjUH3"
	h := NewHasher(fastParams, 1)
	ok, err := h.Verify(context.Background(), "password", encoded)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("reference vector must verify")
	}
}

func TestMalformedHashes(t *testing.T) {
	h := NewHasher(fastParams, 1)
	bad := []string{
		"",
		"plaintext",
		"$2a$10$bcrypthashbcrypthashbcrypthashbcrypthashbcrypthashbcry",
		"$argon2i$v=19$m=64,t=1,p=1$c29tZXNhbHQ$1Xdk5EKs2Qaay4fh0DoWYQrIy0TuKQ7o+2B4mlHXhXk",
		"$argon2id$v=16$m=64,t=1,p=1$c29tZXNhbHQ$1Xdk5EKs2Qaay4fh0DoWYQrIy0TuKQ7o+2B4mlHXhXk",
		"$argon2id$v=19$m=64,t=1$c29tZXNhbHQ$1Xdk5EKs2Qaay4fh0DoWYQrIy0TuKQ7o+2B4mlHXhXk",
		"$argon2id$v=19$m=99999999,t=1,p=1$c29tZXNhbHQ$1Xdk5EKs2Qaay4fh0DoWYQrIy0TuKQ7o+2B4mlHXhXk",
		"$argon2id$v=19$m=64,t=0,p=1$c29tZXNhbHQ$1Xdk5EKs2Qaay4fh0DoWYQrIy0TuKQ7o+2B4mlHXhXk",
		"$argon2id$v=19$m=64,t=1,p=1,x=2$c29tZXNhbHQ$1Xdk5EKs2Qaay4fh0DoWYQrIy0TuKQ7o+2B4mlHXhXk",
		"$argon2id$v=19$m=64,t=1,p=1$!!$1Xdk5EKs2Qaay4fh0DoWYQrIy0TuKQ7o+2B4mlHXhXk",
		"$argon2id$v=19$m=64,t=1,p=1$c29tZXNhbHQ$c2hvcnQ",
	}
	for _, encoded := range bad {
		if _, err := h.Verify(context.Background(), "password", encoded); !errors.Is(err, ErrMalformedHash) {
			t.Errorf("Verify(%q) error = %v, want ErrMalformedHash", encoded, err)
		}
		if !h.NeedsRehash(encoded) {
			t.Errorf("NeedsRehash(%q) must be true", encoded)
		}
	}
}

func TestConcurrencyIsBounded(t *testing.T) {
	h := NewHasher(fastParams, 1)
	h.slots <- struct{}{} // occupy the only slot

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := h.Hash(ctx, "password"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Hash with no free slot = %v, want deadline exceeded", err)
	}
	h.release()
	if _, err := h.Hash(context.Background(), "password"); err != nil {
		t.Fatalf("Hash after release = %v", err)
	}
}

func BenchmarkDefaultParams(b *testing.B) {
	h := NewHasher(DefaultParams, 1)
	for b.Loop() {
		if _, err := h.Hash(context.Background(), "correct horse battery staple"); err != nil {
			b.Fatal(err)
		}
	}
}
