// Package encryption encrypts secrets at rest with AES-256-GCM (ADR-005).
//
// A ciphertext is: version (1 byte) ‖ key id (8) ‖ nonce (12) ‖ sealed data.
// Every value is bound to a context (additional authenticated data) naming
// its location, so a ciphertext copied elsewhere cannot be decrypted.
package encryption

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	// KeySize is the length of a master key in bytes.
	KeySize = 32

	formatV1  byte = 0x01
	keyIDSize      = 8
	nonceSize      = 12
	headerLen      = 1 + keyIDSize + nonceSize
	overhead       = headerLen + 16
)

// Errors reported by Decrypt.
var (
	ErrMalformed  = errors.New("malformed ciphertext")
	ErrUnknownKey = errors.New("ciphertext encrypted with an unknown key")
	// ErrDecrypt hides whether the key, the data or the context was wrong.
	ErrDecrypt = errors.New("cannot decrypt: wrong key, altered data or wrong context")
)

type key struct {
	id   [keyIDSize]byte
	aead cipher.AEAD
}

// Keyring encrypts with its current key and decrypts with any known key.
type Keyring struct {
	current key
	byID    map[[keyIDSize]byte]key
	random  io.Reader
}

// NewKeyring builds a keyring from the current key and previous keys kept
// for decryption during a rotation. Duplicate keys are ignored.
func NewKeyring(currentKey []byte, previousKeys ...[]byte) (*Keyring, error) {
	cur, err := newKey(currentKey)
	if err != nil {
		return nil, fmt.Errorf("current key: %w", err)
	}
	k := &Keyring{current: cur, byID: map[[keyIDSize]byte]key{cur.id: cur}, random: rand.Reader}
	for i, raw := range previousKeys {
		prev, err := newKey(raw)
		if err != nil {
			return nil, fmt.Errorf("previous key %d: %w", i+1, err)
		}
		k.byID[prev.id] = prev
	}
	return k, nil
}

func newKey(raw []byte) (key, error) {
	if len(raw) != KeySize {
		return key{}, fmt.Errorf("key must be %d bytes, got %d", KeySize, len(raw))
	}
	block, err := aes.NewCipher(raw)
	if err != nil {
		return key{}, err
	}
	aead, err := cipher.NewGCMWithNonceSize(block, nonceSize)
	if err != nil {
		return key{}, err
	}
	return key{id: KeyID(raw), aead: aead}, nil
}

// KeyID derives the public identifier of a key.
func KeyID(raw []byte) [keyIDSize]byte {
	sum := sha256.Sum256(append([]byte("deployops-key-id"), raw...))
	var id [keyIDSize]byte
	copy(id[:], sum[:keyIDSize])
	return id
}

// CurrentKeyID returns the identifier of the encryption key, in hex.
func (k *Keyring) CurrentKeyID() string { return hex.EncodeToString(k.current.id[:]) }

// Encrypt seals plaintext for the given context with the current key.
func (k *Keyring) Encrypt(plaintext []byte, context string) ([]byte, error) {
	out := make([]byte, headerLen, overhead+len(plaintext))
	out[0] = formatV1
	copy(out[1:], k.current.id[:])
	if _, err := io.ReadFull(k.random, out[1+keyIDSize:headerLen]); err != nil {
		return nil, fmt.Errorf("generate nonce: %w", err)
	}
	nonce := out[1+keyIDSize : headerLen]
	return k.current.aead.Seal(out, nonce, plaintext, aad(out[:1+keyIDSize], context)), nil
}

// Decrypt opens a ciphertext produced by Encrypt with the same context.
func (k *Keyring) Decrypt(ciphertext []byte, context string) ([]byte, error) {
	kk, err := k.keyFor(ciphertext)
	if err != nil {
		return nil, err
	}
	nonce := ciphertext[1+keyIDSize : headerLen]
	plain, err := kk.aead.Open(nil, nonce, ciphertext[headerLen:], aad(ciphertext[:1+keyIDSize], context))
	if err != nil {
		return nil, ErrDecrypt
	}
	return plain, nil
}

// NeedsReencryption reports whether ciphertext was not produced by the
// current key (rotation in progress) or uses an older format.
func (k *Keyring) NeedsReencryption(ciphertext []byte) bool {
	return len(ciphertext) < overhead || ciphertext[0] != formatV1 ||
		!bytes.Equal(ciphertext[1:1+keyIDSize], k.current.id[:])
}

func (k *Keyring) keyFor(ciphertext []byte) (key, error) {
	if len(ciphertext) < overhead || ciphertext[0] != formatV1 {
		return key{}, ErrMalformed
	}
	var id [keyIDSize]byte
	copy(id[:], ciphertext[1:1+keyIDSize])
	kk, ok := k.byID[id]
	if !ok {
		return key{}, ErrUnknownKey
	}
	return kk, nil
}

// aad authenticates the header together with the context, so neither can
// be changed independently.
func aad(header []byte, context string) []byte {
	b := make([]byte, 0, len(header)+len(context))
	b = append(b, header...)
	return append(b, context...)
}

// GenerateKey returns a new random key, base64 encoded.
func GenerateKey(r io.Reader) (string, error) {
	if r == nil {
		r = rand.Reader
	}
	b := make([]byte, KeySize)
	if _, err := io.ReadFull(r, b); err != nil {
		return "", fmt.Errorf("generate key: %w", err)
	}
	return base64.StdEncoding.EncodeToString(b), nil
}

// ParseKey decodes a base64 key (standard or URL alphabet, padded or not).
func ParseKey(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			if len(b) != KeySize {
				return nil, fmt.Errorf("key must decode to %d bytes, got %d", KeySize, len(b))
			}
			return b, nil
		}
	}
	return nil, errors.New("key is not valid base64")
}
