package rotation

import (
	"bytes"
	"context"
	"testing"

	"deployops/internal/infrastructure/encryption"
)

type memStore struct{ values []EncryptedValue }

func (m *memStore) ListEncrypted(context.Context) ([]EncryptedValue, error) {
	return append([]EncryptedValue(nil), m.values...), nil
}

func (m *memStore) Replace(_ context.Context, v EncryptedValue, fresh []byte) (bool, error) {
	for i := range m.values {
		if m.values[i].ID == v.ID {
			if !bytes.Equal(m.values[i].Ciphertext, v.Ciphertext) {
				return false, nil
			}
			m.values[i].Ciphertext = fresh
			return true, nil
		}
	}
	return false, nil
}

func key(t *testing.T) []byte {
	t.Helper()
	s, _ := encryption.GenerateKey(nil)
	b, _ := encryption.ParseKey(s)
	return b
}

func TestReencrypt(t *testing.T) {
	oldKey, newKey := key(t), key(t)
	before, _ := encryption.NewKeyring(oldKey)
	enc := func(k *encryption.Keyring, plain, ctx string) []byte {
		ct, err := k.Encrypt([]byte(plain), ctx)
		if err != nil {
			t.Fatal(err)
		}
		return ct
	}
	store := &memStore{values: []EncryptedValue{
		{Kind: "git_connection", ID: "a", Context: "ctx-a", Ciphertext: enc(before, "token-a", "ctx-a")},
		{Kind: "env_var", ID: "b", Context: "ctx-b", Ciphertext: enc(before, "secret-b", "ctx-b")},
	}}
	after, _ := encryption.NewKeyring(newKey, oldKey)
	store.values = append(store.values, EncryptedValue{Kind: "env_var", ID: "c", Context: "ctx-c", Ciphertext: enc(after, "secret-c", "ctx-c")})
	// A value nobody can decrypt (wrong context) is reported, not lost.
	store.values = append(store.values, EncryptedValue{Kind: "env_var", ID: "d", Context: "ctx-other", Ciphertext: enc(before, "x", "ctx-d")})

	rep, err := Reencrypt(context.Background(), store, after)
	if err == nil {
		t.Fatal("the undecryptable value must be reported")
	}
	if rep != (Report{Total: 4, Reencrypted: 2, Failed: 1}) {
		t.Fatalf("report = %+v", rep)
	}

	// Only the current key is needed now for the re-encrypted values.
	only, _ := encryption.NewKeyring(newKey)
	for _, v := range store.values[:3] {
		if _, err := only.Decrypt(v.Ciphertext, v.Context); err != nil {
			t.Fatalf("%s not re-encrypted: %v", v.ID, err)
		}
	}

	// Idempotent: a second run has nothing to do but the broken value.
	rep, _ = Reencrypt(context.Background(), store, after)
	if rep.Reencrypted != 0 || rep.Failed != 1 {
		t.Fatalf("second run = %+v", rep)
	}
}

func TestConcurrentWriteIsSkipped(t *testing.T) {
	oldKey, newKey := key(t), key(t)
	before, _ := encryption.NewKeyring(oldKey)
	ct, _ := before.Encrypt([]byte("v"), "ctx")
	store := &racyStore{memStore: memStore{values: []EncryptedValue{{ID: "a", Context: "ctx", Ciphertext: ct}}}}
	after, _ := encryption.NewKeyring(newKey, oldKey)

	rep, err := Reencrypt(context.Background(), store, after)
	if err != nil || rep.Skipped != 1 || rep.Reencrypted != 0 {
		t.Fatalf("report = %+v, %v", rep, err)
	}
}

// racyStore simulates a user updating the value between list and replace.
type racyStore struct{ memStore }

func (r *racyStore) Replace(ctx context.Context, v EncryptedValue, fresh []byte) (bool, error) {
	r.values[0].Ciphertext = []byte("written meanwhile")
	return r.memStore.Replace(ctx, v, fresh)
}

func TestVerify(t *testing.T) {
	good, other := key(t), key(t)
	ring, _ := encryption.NewKeyring(good)
	ct, _ := ring.Encrypt([]byte("v"), "ctx-a")
	store := &memStore{values: []EncryptedValue{{Kind: "env_var", ID: "a", Context: "ctx-a", Ciphertext: ct}}}
	if rep, err := Verify(context.Background(), store, ring); err != nil || rep != (Report{Total: 1}) {
		t.Fatalf("matching key = %+v, %v", rep, err)
	}
	wrong, _ := encryption.NewKeyring(other)
	if rep, err := Verify(context.Background(), store, wrong); err == nil || rep != (Report{Total: 1, Failed: 1}) {
		t.Fatalf("wrong key = %+v, %v", rep, err)
	}
	if !bytes.Equal(store.values[0].Ciphertext, ct) {
		t.Fatal("Verify must not write")
	}
}
