// Package session models server-side authentication sessions (ADR-004).
// The opaque token is only ever known by the client; stores keep its
// SHA-256 hash.
package session

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/google/uuid"
)

// tokenBytes is the entropy of a session token.
const tokenBytes = 32

// TokenLength is the length of an encoded token (unpadded base64url).
var TokenLength = base64.RawURLEncoding.EncodedLen(tokenBytes)

// TouchInterval is the minimum delay between two updates of LastSeenAt.
const TouchInterval = time.Minute

// ErrNotFound is reported by stores when no session matches.
var ErrNotFound = errors.New("session not found")

// Token is the secret handed to the client in the session cookie.
type Token string

// NewToken draws a token from r, normally crypto/rand.Reader.
func NewToken(r io.Reader) (Token, error) {
	if r == nil {
		r = rand.Reader
	}
	b := make([]byte, tokenBytes)
	if _, err := io.ReadFull(r, b); err != nil {
		return "", fmt.Errorf("generate session token: %w", err)
	}
	return Token(base64.RawURLEncoding.EncodeToString(b)), nil
}

// ParseToken validates the shape of a token received from a client. A
// malformed value is rejected without touching the store.
func ParseToken(s string) (Token, bool) {
	if len(s) != TokenLength {
		return "", false
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(s)
	if err != nil || len(b) != tokenBytes {
		return "", false
	}
	return Token(s), true
}

// Hash returns the value stored in place of the token.
func (t Token) Hash() []byte {
	sum := sha256.Sum256([]byte(t))
	return sum[:]
}

// String never reveals the token, so it cannot leak through logs.
func (Token) String() string { return "[REDACTED]" }

// Reveal returns the token itself, for the cookie only.
func (t Token) Reveal() string { return string(t) }

// Session is a server-side authentication session.
type Session struct {
	ID         uuid.UUID
	UserID     uuid.UUID
	TokenHash  []byte
	CreatedAt  time.Time
	LastSeenAt time.Time
	ExpiresAt  time.Time
	RevokedAt  *time.Time
}

// Policy holds the lifetime rules of sessions.
type Policy struct {
	// TTL is the absolute lifetime, counted from creation.
	TTL time.Duration
	// IdleTimeout ends a session not used for this long.
	IdleTimeout time.Duration
}

// New returns a session for userID created at now, identified by token.
func (p Policy) New(userID uuid.UUID, token Token, now time.Time) Session {
	return Session{
		UserID:     userID,
		TokenHash:  token.Hash(),
		CreatedAt:  now,
		LastSeenAt: now,
		ExpiresAt:  now.Add(p.TTL),
	}
}

// Active reports whether s can authenticate a request at now.
func (p Policy) Active(s Session, now time.Time) bool {
	return s.RevokedAt == nil &&
		now.Before(s.ExpiresAt) &&
		now.Before(s.LastSeenAt.Add(p.IdleTimeout))
}

// NeedsTouch reports whether LastSeenAt should be refreshed at now.
func NeedsTouch(s Session, now time.Time) bool {
	return now.Sub(s.LastSeenAt) >= TouchInterval
}
