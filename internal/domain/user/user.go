// Package user holds the user account entity, its roles and the rules that
// apply to emails and passwords (specification §9).
package user

import (
	"errors"
	"net/mail"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
)

// Role is the access level of a user (specification §9.2).
type Role string

const (
	RoleAdministrator Role = "administrator"
	RoleDeveloper     Role = "developer"
	RoleViewer        Role = "viewer"
)

// Roles lists every valid role, from the most to the least privileged.
var Roles = []Role{RoleAdministrator, RoleDeveloper, RoleViewer}

// Valid reports whether r is a known role.
func (r Role) Valid() bool {
	switch r {
	case RoleAdministrator, RoleDeveloper, RoleViewer:
		return true
	}
	return false
}

// ParseRole converts s into a Role.
func ParseRole(s string) (Role, error) {
	r := Role(strings.ToLower(strings.TrimSpace(s)))
	if !r.Valid() {
		return "", apperror.New(apperror.KindValidation, "Le rôle est invalide.",
			apperror.Detail{Field: "role", Message: "Valeurs possibles : administrator, developer, viewer."})
	}
	return r, nil
}

// User is an account. The password hash is deliberately not part of the
// entity: it only travels between the store and the hasher.
type User struct {
	ID    uuid.UUID
	Email string
	Role  Role
	// Activated is false until an invited user chooses a password.
	Activated bool
	// DisabledAt is set while an administrator has disabled the account.
	DisabledAt *time.Time
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// CanSignIn reports whether the account may open a session.
func (u User) CanSignIn() bool { return u.Activated && u.DisabledAt == nil }

// Errors reported by user stores.
var (
	ErrNotFound            = errors.New("user not found")
	ErrEmailTaken          = errors.New("email already used")
	ErrAdministratorExists = errors.New("an administrator already exists")
	// ErrLastAdministrator refuses a change that would leave no active
	// administrator.
	ErrLastAdministrator = errors.New("last active administrator")
	ErrTokenNotFound     = errors.New("password token not found")
	ErrTokenUsed         = errors.New("password token already used")
)

// TokenPurpose says why a password link was issued.
type TokenPurpose string

const (
	// PurposeActivation lets an invited user choose a first password.
	PurposeActivation TokenPurpose = "activation"
	// PurposeReset lets a user replace a forgotten password.
	PurposeReset TokenPurpose = "reset"
)

// PasswordToken is a single-use link to choose a password (ADR-015). Only
// the SHA-256 of the token is stored.
type PasswordToken struct {
	ID        uuid.UUID
	UserID    uuid.UUID
	Purpose   TokenPurpose
	TokenHash []byte
	CreatedBy uuid.UUID
	CreatedAt time.Time
	ExpiresAt time.Time
	UsedAt    *time.Time
}

// Usable reports whether the token may still set a password at now.
func (t PasswordToken) Usable(now time.Time) bool {
	return t.UsedAt == nil && now.Before(t.ExpiresAt)
}

// Access is the role and disabled state an administrator sets on an account.
type Access struct {
	Role     Role
	Disabled bool
}

// Account is a user as listed for administrators.
type Account struct {
	User
	// LinkExpiresAt is the expiry of the latest unused password link.
	LinkExpiresAt *time.Time
}

// Limits on credentials.
const (
	MaxEmailLength = 254
	// MinPasswordLength and MaxPasswordLength count characters (runes).
	MinPasswordLength = 12
	MaxPasswordLength = 128
	// MaxPasswordBytes bounds the input accepted at sign-in so that hashing
	// an oversized value cannot be used to exhaust resources.
	MaxPasswordBytes = 1024
)

// NormalizeEmail trims and lower-cases an email address and checks that it
// is a bare address (no display name, no surrounding text).
func NormalizeEmail(raw string) (string, error) {
	email := strings.ToLower(strings.TrimSpace(raw))
	invalid := func(msg string) error {
		return apperror.New(apperror.KindValidation, "L'adresse e-mail est invalide.",
			apperror.Detail{Field: "email", Message: msg})
	}
	if email == "" {
		return "", invalid("L'adresse e-mail est obligatoire.")
	}
	if len(email) > MaxEmailLength {
		return "", invalid("L'adresse e-mail dépasse 254 caractères.")
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email || addr.Name != "" || !strings.Contains(email[strings.LastIndexByte(email, '@')+1:], ".") {
		return "", invalid("Le format de l'adresse e-mail n'est pas valide.")
	}
	return email, nil
}

// ValidateNewPassword applies the password policy to a password being set.
func ValidateNewPassword(password string) error {
	if !utf8.ValidString(password) {
		return passwordError("Le mot de passe contient des caractères invalides.")
	}
	n := utf8.RuneCountInString(password)
	switch {
	case n < MinPasswordLength:
		return passwordError("Le mot de passe doit contenir au moins 12 caractères.")
	case n > MaxPasswordLength:
		return passwordError("Le mot de passe ne doit pas dépasser 128 caractères.")
	case strings.TrimSpace(password) == "":
		return passwordError("Le mot de passe ne peut pas être composé uniquement d'espaces.")
	}
	return nil
}

func passwordError(msg string) error {
	return apperror.New(apperror.KindValidation, "Le mot de passe ne respecte pas la politique de sécurité.",
		apperror.Detail{Field: "password", Message: msg})
}
