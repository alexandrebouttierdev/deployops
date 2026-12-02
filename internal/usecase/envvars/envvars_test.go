package envvars

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/application"
	"deployops/internal/domain/authz"
	"deployops/internal/domain/envvar"
	"deployops/internal/domain/user"
	"deployops/internal/infrastructure/encryption"
)

var (
	dev    = authz.Principal{UserID: uuid.New(), Role: user.RoleDeveloper}
	viewer = authz.Principal{UserID: uuid.New(), Role: user.RoleViewer}
	appID  = uuid.New()
)

type key struct {
	env application.Environment
	k   string
}

type memStore struct {
	envs map[application.Environment]bool
	vars map[key]envvar.Stored
}

func (m *memStore) EnvironmentExists(_ context.Context, id uuid.UUID, env application.Environment) (bool, error) {
	return id == appID && m.envs[env], nil
}
func (m *memStore) ListVariables(_ context.Context, _ uuid.UUID, env application.Environment) ([]envvar.Stored, error) {
	var out []envvar.Stored
	for k, v := range m.vars {
		if k.env == env {
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}
func (m *memStore) UpsertVariable(_ context.Context, _ uuid.UUID, env application.Environment, v envvar.Stored) (envvar.Stored, error) {
	m.vars[key{env, v.Key}] = v
	return v, nil
}
func (m *memStore) DeleteVariable(_ context.Context, _ uuid.UUID, env application.Environment, k string) error {
	if _, ok := m.vars[key{env, k}]; !ok {
		return envvar.ErrNotFound
	}
	delete(m.vars, key{env, k})
	return nil
}

func newService(t *testing.T) (*Service, *memStore, *encryption.Keyring) {
	t.Helper()
	raw, _ := encryption.ParseKey(mustKey(t))
	keys, err := encryption.NewKeyring(raw)
	if err != nil {
		t.Fatal(err)
	}
	store := &memStore{envs: map[application.Environment]bool{application.Production: true, application.Staging: true}, vars: map[key]envvar.Stored{}}
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	return NewService(store, keys, slog.New(slog.NewTextHandler(io.Discard, nil)), func() time.Time { return now }), store, keys
}

func mustKey(t *testing.T) string {
	k, err := encryption.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestSecretsAreEncryptedAndWriteOnly(t *testing.T) {
	svc, store, keys := newService(t)
	ctx := context.Background()

	v, err := svc.Set(ctx, dev, appID, "production", "DB_PASSWORD", SetInput{Value: "s3cr3t-value", IsSecret: true})
	if err != nil {
		t.Fatal(err)
	}
	if v.Value != "" || !v.IsSecret {
		t.Fatalf("a secret must never be returned: %+v", v)
	}
	stored := store.vars[key{application.Production, "DB_PASSWORD"}]
	if stored.Value != nil || bytes.Contains(stored.Encrypted, []byte("s3cr3t")) {
		t.Fatalf("stored secret = %+v", stored)
	}
	plain, err := keys.Decrypt(stored.Encrypted, envvar.SecretContext(appID, "production", "DB_PASSWORD"))
	if err != nil || string(plain) != "s3cr3t-value" {
		t.Fatalf("decrypt = %q, %v", plain, err)
	}

	if _, err := svc.Set(ctx, dev, appID, "production", "LOG_LEVEL", SetInput{Value: "info"}); err != nil {
		t.Fatal(err)
	}
	list, err := svc.List(ctx, viewer, appID, "production")
	if err != nil || len(list) != 2 {
		t.Fatalf("List = %+v, %v", list, err)
	}
	if list[0].Key != "DB_PASSWORD" || list[0].Value != "" || list[1].Value != "info" {
		t.Fatalf("list = %+v", list)
	}
}

func TestSecretCannotBeMovedToAnotherKey(t *testing.T) {
	svc, store, _ := newService(t)
	ctx := context.Background()
	_, _ = svc.Set(ctx, dev, appID, "production", "DB_PASSWORD", SetInput{Value: "s3cr3t", IsSecret: true})
	_, _ = svc.Set(ctx, dev, appID, "production", "OTHER", SetInput{Value: "x", IsSecret: true})

	// A database writer copies the ciphertext to another key.
	other := store.vars[key{application.Production, "OTHER"}]
	other.Encrypted = store.vars[key{application.Production, "DB_PASSWORD"}].Encrypted
	store.vars[key{application.Production, "OTHER"}] = other

	if _, err := svc.Resolve(ctx, appID, application.Production); !errors.Is(err, encryption.ErrDecrypt) {
		t.Fatalf("Resolve = %v, want ErrDecrypt", err)
	}
}

func TestResolve(t *testing.T) {
	svc, _, _ := newService(t)
	ctx := context.Background()
	_, _ = svc.Set(ctx, dev, appID, "production", "DB_PASSWORD", SetInput{Value: "s3cr3t", IsSecret: true})
	_, _ = svc.Set(ctx, dev, appID, "production", "PORT", SetInput{Value: "8080"})
	_, _ = svc.Set(ctx, dev, appID, "staging", "PORT", SetInput{Value: "9090"})

	got, err := svc.Resolve(ctx, appID, application.Production)
	if err != nil || len(got) != 2 || got["DB_PASSWORD"] != "s3cr3t" || got["PORT"] != "8080" {
		t.Fatalf("Resolve = %v, %v", got, err)
	}
}

func TestSwitchingSecretness(t *testing.T) {
	svc, store, _ := newService(t)
	ctx := context.Background()
	_, _ = svc.Set(ctx, dev, appID, "production", "TOKEN", SetInput{Value: "plain"})
	_, _ = svc.Set(ctx, dev, appID, "production", "TOKEN", SetInput{Value: "now-secret", IsSecret: true})
	v := store.vars[key{application.Production, "TOKEN"}]
	if v.Value != nil || len(v.Encrypted) == 0 {
		t.Fatalf("plain value must be erased when the variable becomes secret: %+v", v)
	}
}

func TestValidationAndErrors(t *testing.T) {
	svc, _, _ := newService(t)
	ctx := context.Background()

	for _, c := range []struct {
		env, key, value string
		kind            apperror.Kind
	}{
		{"production", "1BAD", "x", apperror.KindValidation},
		{"production", "DEPLOYOPS_X", "x", apperror.KindValidation},
		{"production", "OK", "a\x00b", apperror.KindValidation},
		{"development", "OK", "x", apperror.KindNotFound}, // environment not configured
		{"prod", "OK", "x", apperror.KindNotFound},
	} {
		_, err := svc.Set(ctx, dev, appID, c.env, c.key, SetInput{Value: c.value})
		if e, ok := apperror.As(err); !ok || e.Kind != c.kind {
			t.Errorf("Set(%s, %s) = %v, want %s", c.env, c.key, err, c.kind)
		}
	}
	if _, err := svc.List(ctx, dev, uuid.New(), "production"); err == nil {
		t.Fatal("unknown application must fail")
	}
	if e, ok := apperror.As(svc.Delete(ctx, dev, appID, "production", "MISSING")); !ok || e.Kind != apperror.KindNotFound {
		t.Fatal("deleting a missing variable must be not found")
	}
}

func TestLimitPerEnvironment(t *testing.T) {
	svc, _, _ := newService(t)
	ctx := context.Background()
	for i := range envvar.MaxPerEnvironment {
		if _, err := svc.Set(ctx, dev, appID, "production", fmt.Sprintf("V%d", i), SetInput{Value: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svc.Set(ctx, dev, appID, "production", "ONE_MORE", SetInput{Value: "x"}); err == nil {
		t.Fatal("the limit must be enforced")
	}
	if _, err := svc.Set(ctx, dev, appID, "production", "V0", SetInput{Value: "updated"}); err != nil {
		t.Fatalf("updating an existing key at the limit must work: %v", err)
	}
}

func TestAuthorization(t *testing.T) {
	svc, _, _ := newService(t)
	ctx := context.Background()
	if _, err := svc.Set(ctx, viewer, appID, "production", "X", SetInput{Value: "x"}); err == nil {
		t.Fatal("viewers must not write variables")
	}
	if err := svc.Delete(ctx, viewer, appID, "production", "X"); err == nil {
		t.Fatal("viewers must not delete variables")
	}
}
