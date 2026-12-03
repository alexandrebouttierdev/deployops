//go:build integration

package postgres

import (
	"errors"
	"testing"
	"time"

	"deployops/internal/domain/application"
	"deployops/internal/domain/envvar"
	"deployops/internal/domain/git"
	"deployops/internal/infrastructure/encryption"
	"deployops/internal/usecase/rotation"
)

func strp(s string) *string { return &s }

func TestEnvVarsRepository(t *testing.T) {
	ctx, apps, _, connID := appFixture(t)
	app, err := apps.CreateApplication(ctx, newApp("vars", application.Production), connID, repo42)
	if err != nil {
		t.Fatal(err)
	}
	vars := NewEnvVars(testPool)
	now := time.Now().UTC().Truncate(time.Microsecond)

	if ok, _ := vars.EnvironmentExists(ctx, app.ID, application.Production); !ok {
		t.Fatal("production must exist")
	}
	if ok, _ := vars.EnvironmentExists(ctx, app.ID, application.Staging); ok {
		t.Fatal("staging must not exist")
	}

	if _, err := vars.UpsertVariable(ctx, app.ID, application.Production, envvar.Stored{Key: "PORT", Value: strp("8080"), UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := vars.UpsertVariable(ctx, app.ID, application.Production, envvar.Stored{Key: "DB_PASSWORD", Encrypted: []byte("ct"), IsSecret: true, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	// Upsert replaces, including a switch from secret to plain.
	if _, err := vars.UpsertVariable(ctx, app.ID, application.Production, envvar.Stored{Key: "DB_PASSWORD", Value: strp("plain"), UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	list, err := vars.ListVariables(ctx, app.ID, application.Production)
	if err != nil || len(list) != 2 || list[0].Key != "DB_PASSWORD" || list[0].IsSecret || *list[0].Value != "plain" || list[0].Encrypted != nil {
		t.Fatalf("list = %+v, %v", list, err)
	}

	// Storage invariants are enforced by the database.
	bad := []envvar.Stored{
		{Key: "BOTH", Value: strp("x"), Encrypted: []byte("y"), IsSecret: true},
		{Key: "SECRET_WITHOUT_VALUE", IsSecret: true},
		{Key: "PLAIN_WITHOUT_VALUE"},
		{Key: "1INVALID", Value: strp("x")},
	}
	for _, v := range bad {
		v.UpdatedAt = now
		if _, err := vars.UpsertVariable(ctx, app.ID, application.Production, v); err == nil {
			t.Errorf("%s must be rejected by a constraint", v.Key)
		}
	}
	if _, err := vars.UpsertVariable(ctx, app.ID, application.Staging, envvar.Stored{Key: "X", Value: strp("x"), UpdatedAt: now}); !errors.Is(err, envvar.ErrEnvironmentNotFound) {
		t.Fatalf("unknown environment = %v", err)
	}

	if err := vars.DeleteVariable(ctx, app.ID, application.Production, "PORT"); err != nil {
		t.Fatal(err)
	}
	if err := vars.DeleteVariable(ctx, app.ID, application.Production, "PORT"); !errors.Is(err, envvar.ErrNotFound) {
		t.Fatalf("second delete = %v", err)
	}

	// Removing the environment removes its variables.
	if _, err := apps.PutEnvironment(ctx, app.ID, application.EnvironmentConfig{Environment: application.Staging, Branch: "main", UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := apps.DeleteEnvironment(ctx, app.ID, application.Production); err != nil {
		t.Fatal(err)
	}
	var left int
	_ = testPool.QueryRow(ctx, "SELECT count(*) FROM application_env_vars").Scan(&left)
	if left != 0 {
		t.Fatalf("%d variables left after deleting their environment", left)
	}
}

// TestKeyRotationEndToEnd rotates the key over real rows: Git token and
// secret variables.
func TestKeyRotationEndToEnd(t *testing.T) {
	ctx, apps, conns, connID := appFixture(t)
	clearUnownedSecrets(t)
	keyA, keyB := testKey(t), testKey(t)
	ringA, _ := encryption.NewKeyring(keyA)

	// Re-store the connection token encrypted with key A.
	tokenCT, _ := ringA.Encrypt([]byte("ghp_token"), git.TokenContext(connID))
	if _, err := conns.ReplaceToken(ctx, connID, tokenCT, git.Account{Login: "x"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	app, _ := apps.CreateApplication(ctx, newApp("rotate", application.Production), connID, repo42)
	vars := NewEnvVars(testPool)
	secretCT, _ := ringA.Encrypt([]byte("db-pass"), envvar.SecretContext(app.ID, "production", "DB_PASSWORD"))
	if _, err := vars.UpsertVariable(ctx, app.ID, application.Production, envvar.Stored{Key: "DB_PASSWORD", Encrypted: secretCT, IsSecret: true, UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := vars.UpsertVariable(ctx, app.ID, application.Production, envvar.Stored{Key: "PORT", Value: strp("8080"), UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}

	ringB, _ := encryption.NewKeyring(keyB, keyA)
	rep, err := rotation.Reencrypt(ctx, NewSecrets(testPool), ringB)
	if err != nil || rep.Total != 2 || rep.Reencrypted != 2 {
		t.Fatalf("Reencrypt = %+v, %v", rep, err)
	}

	onlyB, _ := encryption.NewKeyring(keyB)
	_, enc, _ := conns.GetConnectionWithToken(ctx, connID)
	if plain, err := onlyB.Decrypt(enc, git.TokenContext(connID)); err != nil || string(plain) != "ghp_token" {
		t.Fatalf("token after rotation = %q, %v", plain, err)
	}
	stored, _ := vars.ListVariables(ctx, app.ID, application.Production)
	if plain, err := onlyB.Decrypt(stored[0].Encrypted, envvar.SecretContext(app.ID, "production", "DB_PASSWORD")); err != nil || string(plain) != "db-pass" {
		t.Fatalf("secret after rotation = %q, %v", plain, err)
	}

	if rep, _ := rotation.Reencrypt(ctx, NewSecrets(testPool), ringB); rep.Reencrypted != 0 {
		t.Fatalf("second run must be a no-op: %+v", rep)
	}
}

func testKey(t *testing.T) []byte {
	t.Helper()
	s, err := encryption.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := encryption.ParseKey(s)
	return b
}
