package config

import (
	"encoding/json"
	"log/slog"
)

const redacted = "[REDACTED]"

// Secret holds a sensitive configuration value. It is redacted when
// formatted, logged or marshalled; Reveal must be called explicitly to use it.
type Secret string

// Reveal returns the actual value. Never log or display the result.
func (s Secret) Reveal() string { return string(s) }

// IsSet reports whether a value was provided.
func (s Secret) IsSet() bool { return s != "" }

func (s Secret) String() string               { return s.mask() }
func (s Secret) GoString() string             { return s.mask() }
func (s Secret) LogValue() slog.Value         { return slog.StringValue(s.mask()) }
func (s Secret) MarshalJSON() ([]byte, error) { return json.Marshal(s.mask()) }
func (s Secret) MarshalText() ([]byte, error) { return []byte(s.mask()), nil }

func (s Secret) mask() string {
	if s == "" {
		return ""
	}
	return redacted
}
