package session

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/google/uuid"
)

func TestNewTokenAndParse(t *testing.T) {
	tok, err := NewToken(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tok.Reveal()) != TokenLength || TokenLength != 43 {
		t.Fatalf("token length = %d, want 43", len(tok.Reveal()))
	}
	if got, ok := ParseToken(tok.Reveal()); !ok || got != tok {
		t.Fatalf("ParseToken(own token) = %q, %v", got, ok)
	}
	other, _ := NewToken(nil)
	if other == tok {
		t.Fatal("two tokens must differ")
	}

	deterministic, err := NewToken(bytes.NewReader(make([]byte, 32)))
	if err != nil || deterministic.Reveal() != strings.Repeat("A", 43) {
		t.Fatalf("token from zero bytes = %q, %v", deterministic.Reveal(), err)
	}
	if _, err := NewToken(iotest.ErrReader(errors.New("no entropy"))); err == nil {
		t.Fatal("entropy failure must be reported")
	}
}

func TestParseTokenRejectsMalformed(t *testing.T) {
	for _, in := range []string{"", "abc", strings.Repeat("A", 42), strings.Repeat("A", 44), strings.Repeat("+", 43), strings.Repeat("A", 42) + "B"} {
		if _, ok := ParseToken(in); ok {
			t.Errorf("ParseToken(%q) must fail", in)
		}
	}
}

func TestTokenHashAndRedaction(t *testing.T) {
	tok := Token(strings.Repeat("A", 43))
	want := sha256.Sum256([]byte(tok.Reveal()))
	if !bytes.Equal(tok.Hash(), want[:]) {
		t.Fatal("hash must be SHA-256 of the encoded token")
	}
	if s := fmt.Sprintf("%v %s", tok, tok); strings.Contains(s, "AAAA") {
		t.Fatalf("token leaked through formatting: %s", s)
	}
}

func TestPolicyLifetime(t *testing.T) {
	p := Policy{TTL: 24 * time.Hour, IdleTimeout: time.Hour}
	t0 := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	s := p.New(uuid.New(), Token(strings.Repeat("A", 43)), t0)

	if !s.ExpiresAt.Equal(t0.Add(24*time.Hour)) || !s.LastSeenAt.Equal(t0) {
		t.Fatalf("unexpected session times: %+v", s)
	}
	cases := []struct {
		name   string
		mutate func(*Session)
		at     time.Time
		active bool
	}{
		{"fresh", nil, t0.Add(time.Minute), true},
		{"idle", nil, t0.Add(time.Hour), false},
		{"recently seen", func(s *Session) { s.LastSeenAt = t0.Add(23 * time.Hour) }, t0.Add(23*time.Hour + 30*time.Minute), true},
		{"expired", func(s *Session) { s.LastSeenAt = t0.Add(24 * time.Hour) }, t0.Add(24 * time.Hour), false},
		{"revoked", func(s *Session) { r := t0; s.RevokedAt = &r }, t0.Add(time.Minute), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cp := s
			if c.mutate != nil {
				c.mutate(&cp)
			}
			if got := p.Active(cp, c.at); got != c.active {
				t.Fatalf("Active = %v, want %v", got, c.active)
			}
		})
	}
}

func TestNeedsTouch(t *testing.T) {
	t0 := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	s := Session{LastSeenAt: t0}
	if NeedsTouch(s, t0.Add(59*time.Second)) {
		t.Fatal("must not touch within the interval")
	}
	if !NeedsTouch(s, t0.Add(TouchInterval)) {
		t.Fatal("must touch after the interval")
	}
}
