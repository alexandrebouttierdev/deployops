// Package rotation re-encrypts every secret stored with a previous key
// after a key rotation (ADR-005). It is idempotent and can be re-run.
package rotation

import (
	"context"
	"errors"
	"fmt"

	"deployops/internal/domain/secret"
)

// EncryptedValue is one stored ciphertext.
type EncryptedValue = secret.EncryptedValue

// Store lists and replaces encrypted values.
type Store interface {
	ListEncrypted(ctx context.Context) ([]EncryptedValue, error)
	// Replace swaps old for new only if the stored value is still old;
	// it reports whether a row changed.
	Replace(ctx context.Context, v EncryptedValue, newCiphertext []byte) (bool, error)
}

// Keyring decrypts with any known key and encrypts with the current one.
type Keyring interface {
	Encrypt(plaintext []byte, context string) ([]byte, error)
	Decrypt(ciphertext []byte, context string) ([]byte, error)
	NeedsReencryption(ciphertext []byte) bool
}

// Report summarizes a run.
type Report struct {
	Total       int
	Reencrypted int
	// Skipped values changed concurrently; they were written with the
	// current key by the writer.
	Skipped int
	Failed  int
}

// Reencrypt re-encrypts the values not produced by the current key. It
// continues after a failure and returns every error at the end.
func Reencrypt(ctx context.Context, store Store, keys Keyring) (Report, error) {
	values, err := store.ListEncrypted(ctx)
	if err != nil {
		return Report{}, err
	}
	var rep Report
	var errs []error
	for _, v := range values {
		rep.Total++
		if !keys.NeedsReencryption(v.Ciphertext) {
			continue
		}
		plain, err := keys.Decrypt(v.Ciphertext, v.Context)
		if err != nil {
			rep.Failed++
			errs = append(errs, fmt.Errorf("%s %s: %w", v.Kind, v.ID, err))
			continue
		}
		fresh, err := keys.Encrypt(plain, v.Context)
		clear(plain)
		if err != nil {
			rep.Failed++
			errs = append(errs, fmt.Errorf("%s %s: %w", v.Kind, v.ID, err))
			continue
		}
		changed, err := store.Replace(ctx, v, fresh)
		switch {
		case err != nil:
			rep.Failed++
			errs = append(errs, fmt.Errorf("%s %s: %w", v.Kind, v.ID, err))
		case changed:
			rep.Reencrypted++
		default:
			rep.Skipped++
		}
	}
	return rep, errors.Join(errs...)
}

// Verify decrypts every stored value without writing anything: after a
// restore it proves that the configured keys match the database. Report
// counts the values (Total) and those that could not be decrypted (Failed).
func Verify(ctx context.Context, store Store, keys Keyring) (Report, error) {
	values, err := store.ListEncrypted(ctx)
	if err != nil {
		return Report{}, err
	}
	var rep Report
	var errs []error
	for _, v := range values {
		rep.Total++
		plain, err := keys.Decrypt(v.Ciphertext, v.Context)
		clear(plain)
		if err != nil {
			rep.Failed++
			errs = append(errs, fmt.Errorf("%s %s: %w", v.Kind, v.ID, err))
		}
	}
	return rep, errors.Join(errs...)
}
