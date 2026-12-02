package user

import (
	"strings"
	"testing"

	"deployops/internal/domain/apperror"
)

func TestParseRole(t *testing.T) {
	for _, in := range []string{"administrator", " Developer ", "VIEWER"} {
		if _, err := ParseRole(in); err != nil {
			t.Errorf("ParseRole(%q) = %v", in, err)
		}
	}
	for _, in := range []string{"", "admin", "root"} {
		_, err := ParseRole(in)
		if e, ok := apperror.As(err); !ok || e.Kind != apperror.KindValidation {
			t.Errorf("ParseRole(%q) = %v, want validation error", in, err)
		}
	}
	for _, r := range Roles {
		if !r.Valid() {
			t.Errorf("%q must be valid", r)
		}
	}
}

func TestNormalizeEmail(t *testing.T) {
	valid := map[string]string{
		"admin@example.com":         "admin@example.com",
		"  Admin@Example.COM  ":     "admin@example.com",
		"first.last+ops@sub.org.fr": "first.last+ops@sub.org.fr",
	}
	for in, want := range valid {
		got, err := NormalizeEmail(in)
		if err != nil || got != want {
			t.Errorf("NormalizeEmail(%q) = %q, %v; want %q", in, got, err, want)
		}
	}

	invalid := []string{
		"", "   ", "admin", "admin@", "@example.com", "admin@localhost",
		"Admin <admin@example.com>", "admin@example.com, other@example.com",
		strings.Repeat("a", 250) + "@example.com",
	}
	for _, in := range invalid {
		_, err := NormalizeEmail(in)
		e, ok := apperror.As(err)
		if !ok || e.Kind != apperror.KindValidation || len(e.Details) != 1 || e.Details[0].Field != "email" {
			t.Errorf("NormalizeEmail(%q) = %v, want email validation error", in, err)
		}
	}
}

func TestValidateNewPassword(t *testing.T) {
	ok := []string{"correct horse battery", strings.Repeat("é", 12), strings.Repeat("x", 128)}
	for _, p := range ok {
		if err := ValidateNewPassword(p); err != nil {
			t.Errorf("ValidateNewPassword(%q) = %v", p, err)
		}
	}
	bad := []string{"", "short", strings.Repeat("x", 11), strings.Repeat("x", 129), strings.Repeat(" ", 20), "\xff\xfe" + strings.Repeat("x", 12)}
	for _, p := range bad {
		err := ValidateNewPassword(p)
		e, ok := apperror.As(err)
		if !ok || e.Kind != apperror.KindValidation || e.Details[0].Field != "password" {
			t.Errorf("ValidateNewPassword(%q) = %v, want password validation error", p, err)
		}
	}
}
