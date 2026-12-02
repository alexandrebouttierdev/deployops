// Package envvar holds the environment variables injected into an
// application environment at deployment time. Secret values are encrypted
// at rest (ADR-005) and never returned by the API.
package envvar

import (
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
)

// Limits.
const (
	MaxKeyLength      = 128
	MaxValueBytes     = 32 << 10
	MaxPerEnvironment = 200
	// ReservedPrefix is kept for variables injected by DeployOps itself.
	ReservedPrefix = "DEPLOYOPS_"
)

// Variable is a variable as shown to users: Value is empty for secrets.
type Variable struct {
	Key       string
	Value     string
	IsSecret  bool
	UpdatedAt time.Time
}

// Stored is a variable as persisted.
type Stored struct {
	Key       string
	Value     *string
	Encrypted []byte
	IsSecret  bool
	UpdatedAt time.Time
}

// Errors reported by stores.
var (
	ErrNotFound            = errors.New("environment variable not found")
	ErrEnvironmentNotFound = errors.New("application environment not found")
)

var keyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ValidateKey checks a variable name (POSIX shell compatible).
func ValidateKey(key string) (string, error) {
	key = strings.TrimSpace(key)
	switch {
	case key == "" || len(key) > MaxKeyLength || !keyPattern.MatchString(key):
		return "", invalid("key", "Lettres, chiffres et _, sans commencer par un chiffre (128 caractères au plus).")
	case strings.HasPrefix(strings.ToUpper(key), ReservedPrefix):
		return "", invalid("key", "Le préfixe DEPLOYOPS_ est réservé.")
	}
	return key, nil
}

// ValidateValue checks a value.
func ValidateValue(value string) error {
	switch {
	case len(value) > MaxValueBytes:
		return invalid("value", "La valeur dépasse 32 Kio.")
	case !utf8.ValidString(value) || strings.ContainsRune(value, 0):
		return invalid("value", "La valeur contient des caractères invalides.")
	}
	return nil
}

// SecretContext is the encryption context of a secret value: it binds the
// ciphertext to its application, environment and key.
func SecretContext(appID uuid.UUID, environment, key string) string {
	return "application_env_var:" + appID.String() + ":" + environment + ":" + key
}

func invalid(field, msg string) error {
	return apperror.New(apperror.KindValidation, "La variable est invalide.", apperror.Detail{Field: field, Message: msg})
}
