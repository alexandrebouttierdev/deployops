//go:build integration

package postgres

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"deployops/internal/repository/postgres/sqlcgen"
	"deployops/migrations"
)

// testPool is connected to a dedicated test database whose schema is rebuilt
// by TestMain. The database name must end with "_test" so that a
// misconfiguration can never wipe a development database.
var testPool *pgxpool.Pool

func TestMain(m *testing.M) {
	os.Exit(runMain(m))
}

func runMain(m *testing.M) int {
	url := os.Getenv("DEPLOYOPS_TEST_DATABASE_URL")
	if url == "" {
		fmt.Fprintln(os.Stderr, "DEPLOYOPS_TEST_DATABASE_URL is required for integration tests")
		return 1
	}
	ctx := context.Background()
	pool, err := NewPool(ctx, Options{URL: url, MaxConns: 4})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer pool.Close()

	if db := pool.Config().ConnConfig.Database; !strings.HasSuffix(db, "_test") {
		fmt.Fprintf(os.Stderr, "refusing to run against database %q: name must end with _test\n", db)
		return 1
	}
	if err := resetSchema(ctx, pool); err != nil {
		fmt.Fprintln(os.Stderr, "migrations:", err)
		return 1
	}
	testPool = pool
	return m.Run()
}

// resetSchema migrates down to zero then up, which also verifies that every
// Down section works.
func resetSchema(ctx context.Context, pool *pgxpool.Pool) error {
	db := stdlib.OpenDBFromPool(pool)
	defer db.Close()

	provider, err := goose.NewProvider(goose.DialectPostgres, db, migrations.FS)
	if err != nil {
		return err
	}
	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("first up: %w", err)
	}
	if _, err := provider.DownTo(ctx, 0); err != nil {
		return fmt.Errorf("down to 0: %w", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("second up: %w", err)
	}
	return nil
}

func setup(t *testing.T) (context.Context, *sqlcgen.Queries) {
	t.Helper()
	ctx := context.Background()
	if _, err := testPool.Exec(ctx, "TRUNCATE users CASCADE"); err != nil {
		t.Fatal(err)
	}
	return ctx, sqlcgen.New(testPool)
}

func pgCode(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

const (
	uniqueViolation = "23505"
	checkViolation  = "23514"
)

func createUser(t *testing.T, ctx context.Context, q *sqlcgen.Queries, email string) sqlcgen.User {
	t.Helper()
	u, err := q.CreateUser(ctx, sqlcgen.CreateUserParams{Email: email, PasswordHash: ptr("$argon2id$placeholder"), Role: "viewer"})
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func ptr[T any](v T) *T { return &v }

func tokenHash(s string) []byte {
	h := sha256.Sum256([]byte(s))
	return h[:]
}

func sessionParams(userID uuid.UUID, hash []byte) sqlcgen.CreateSessionParams {
	now := time.Now().UTC()
	return sqlcgen.CreateSessionParams{UserID: userID, TokenHash: hash, CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(time.Hour)}
}

func TestCheckerReachesDatabase(t *testing.T) {
	if err := (Checker{Pool: testPool}).Check(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestUserEmailLookupIsCaseInsensitive(t *testing.T) {
	ctx, q := setup(t)
	created := createUser(t, ctx, q, "Admin@Example.com")

	got, err := q.GetUserByEmail(ctx, "admin@EXAMPLE.com")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != created.ID {
		t.Fatalf("got user %s, want %s", got.ID, created.ID)
	}
	if created.CreatedAt.IsZero() {
		t.Fatal("created_at must be set")
	}
}

func TestUserEmailIsUniqueIgnoringCase(t *testing.T) {
	ctx, q := setup(t)
	createUser(t, ctx, q, "dev@example.com")

	_, err := q.CreateUser(ctx, sqlcgen.CreateUserParams{Email: "DEV@example.com", PasswordHash: ptr("x"), Role: "viewer"})
	if pgCode(err) != uniqueViolation {
		t.Fatalf("duplicate email error = %v, want unique violation", err)
	}
}

func TestUserConstraints(t *testing.T) {
	ctx, q := setup(t)
	tests := map[string]sqlcgen.CreateUserParams{
		"unknown role": {Email: "a@example.com", PasswordHash: ptr("x"), Role: "root"},
		"blank email":  {Email: "  ", PasswordHash: ptr("x"), Role: "viewer"},
		"empty hash":   {Email: "b@example.com", PasswordHash: ptr(""), Role: "viewer"},
	}
	for name, params := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := q.CreateUser(ctx, params); pgCode(err) != checkViolation {
				t.Fatalf("error = %v, want check violation", err)
			}
		})
	}
}

func TestSessionConstraints(t *testing.T) {
	ctx, q := setup(t)
	user := createUser(t, ctx, q, "c@example.com")

	_, err := q.CreateSession(ctx, sessionParams(user.ID, []byte("too-short")))
	if pgCode(err) != checkViolation {
		t.Fatalf("short token hash error = %v, want check violation", err)
	}

	hash := tokenHash("dup")
	params := sessionParams(user.ID, hash)
	if _, err := q.CreateSession(ctx, params); err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateSession(ctx, params); pgCode(err) != uniqueViolation {
		t.Fatalf("duplicate token hash error = %v, want unique violation", err)
	}
}

func TestDeletingUserCascadesSessions(t *testing.T) {
	ctx, q := setup(t)
	user := createUser(t, ctx, q, "d@example.com")
	if _, err := q.CreateSession(ctx, sessionParams(user.ID, tokenHash("d"))); err != nil {
		t.Fatal(err)
	}

	if _, err := testPool.Exec(ctx, "DELETE FROM users WHERE id = $1", user.ID); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := testPool.QueryRow(ctx, "SELECT count(*) FROM sessions").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("%d sessions left after deleting their user", count)
	}
}
