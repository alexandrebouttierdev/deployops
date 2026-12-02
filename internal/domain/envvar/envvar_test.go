package envvar

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
)

func TestValidateKey(t *testing.T) {
	for _, ok := range []string{"DATABASE_URL", "_x", "port8080", " PORT "} {
		if _, err := ValidateKey(ok); err != nil {
			t.Errorf("ValidateKey(%q) = %v", ok, err)
		}
	}
	for _, bad := range []string{"", "1X", "A-B", "A B", "É", strings.Repeat("A", 129), "DEPLOYOPS_TOKEN", "deployops_x"} {
		_, err := ValidateKey(bad)
		if e, ok := apperror.As(err); !ok || e.Details[0].Field != "key" {
			t.Errorf("ValidateKey(%q) = %v", bad, err)
		}
	}
}

func TestValidateValue(t *testing.T) {
	for _, ok := range []string{"", "postgres://u:p@db/app", "multi\nline", strings.Repeat("x", MaxValueBytes)} {
		if err := ValidateValue(ok); err != nil {
			t.Errorf("ValidateValue(%d bytes) = %v", len(ok), err)
		}
	}
	for _, bad := range []string{strings.Repeat("x", MaxValueBytes+1), "a\x00b", "\xff"} {
		if e, ok := apperror.As(ValidateValue(bad)); !ok || e.Details[0].Field != "value" {
			t.Errorf("ValidateValue(%q) must fail", bad[:min(len(bad), 10)])
		}
	}
}

func TestSecretContext(t *testing.T) {
	id := uuid.MustParse("11111111-1111-4111-8111-111111111111")
	if got := SecretContext(id, "production", "DB_PASSWORD"); got != "application_env_var:11111111-1111-4111-8111-111111111111:production:DB_PASSWORD" {
		t.Fatalf("SecretContext = %q", got)
	}
}
