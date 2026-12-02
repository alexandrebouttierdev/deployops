// Package secret describes values encrypted at rest (ADR-005).
package secret

// EncryptedValue is one ciphertext stored somewhere, with the context it
// was encrypted for.
type EncryptedValue struct {
	// Kind names the encrypted column (for reports and replacement).
	Kind       string
	ID         string
	Context    string
	Ciphertext []byte
}
