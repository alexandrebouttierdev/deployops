//go:build integration

package postgres

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/git"
	"deployops/internal/repository/postgres/sqlcgen"
)

func newConnection(owner uuid.UUID, account string) git.Connection {
	return git.Connection{
		ID: uuid.New(), Provider: git.GitHub, Name: "GitHub " + account, APIURL: "https://api.github.com",
		ExternalAccountID: account, AccountLogin: "login-" + account, Status: git.ConnectionActive,
		LastVerifiedAt: time.Now().UTC().Truncate(time.Microsecond), CreatedBy: owner,
	}
}

func TestGitConnectionsRepository(t *testing.T) {
	ctx, q := setup(t)
	repo := NewGitConnections(testPool)
	owner := createUser(t, ctx, q, "git@example.com")

	in := newConnection(owner.ID, "100")
	expiry := in.LastVerifiedAt.Add(30 * 24 * time.Hour)
	in.TokenExpiresAt = &expiry
	created, err := repo.CreateConnection(ctx, in, []byte("ciphertext-1"))
	if err != nil {
		t.Fatal(err)
	}
	if created.ID != in.ID || created.CreatedBy != owner.ID || !created.TokenExpiresAt.Equal(expiry) || created.Status != git.ConnectionActive {
		t.Fatalf("created = %+v", created)
	}

	if _, err := repo.CreateConnection(ctx, newConnection(owner.ID, "100"), []byte("x")); !errors.Is(err, git.ErrConnectionExists) {
		t.Fatalf("same account = %v, want ErrConnectionExists", err)
	}

	got, enc, err := repo.GetConnectionWithToken(ctx, in.ID)
	if err != nil || got.AccountLogin != "login-100" || !bytes.Equal(enc, []byte("ciphertext-1")) {
		t.Fatalf("GetConnectionWithToken = %+v, %q, %v", got, enc, err)
	}
	if _, err := repo.GetConnection(ctx, uuid.New()); !errors.Is(err, git.ErrConnectionNotFound) {
		t.Fatalf("unknown = %v", err)
	}

	renamed, err := repo.RenameConnection(ctx, in.ID, "Renamed", time.Now())
	if err != nil || renamed.Name != "Renamed" {
		t.Fatalf("rename = %+v, %v", renamed, err)
	}

	// An invalid verification keeps the known expiry and login.
	at := time.Now().UTC()
	v, err := repo.RecordVerification(ctx, in.ID, git.ConnectionInvalid, "Token refusé.", git.Account{}, at)
	if err != nil || v.Status != git.ConnectionInvalid || v.LastError != "Token refusé." || v.TokenExpiresAt == nil || v.AccountLogin != "login-100" {
		t.Fatalf("RecordVerification = %+v, %v", v, err)
	}

	r, err := repo.ReplaceToken(ctx, in.ID, []byte("ciphertext-2"), git.Account{Login: "new-login"}, at)
	if err != nil || r.Status != git.ConnectionActive || r.LastError != "" || r.TokenExpiresAt != nil || r.AccountLogin != "new-login" {
		t.Fatalf("ReplaceToken = %+v, %v", r, err)
	}
	_, enc, _ = repo.GetConnectionWithToken(ctx, in.ID)
	if !bytes.Equal(enc, []byte("ciphertext-2")) {
		t.Fatal("token must be replaced")
	}

	list, err := repo.ListConnections(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %d, %v", len(list), err)
	}
}

func TestGitConnectionDeletion(t *testing.T) {
	ctx, q := setup(t)
	repo := NewGitConnections(testPool)
	owner := createUser(t, ctx, q, "del@example.com")
	c, err := repo.CreateConnection(ctx, newConnection(owner.ID, "1"), []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.UpsertRepository(ctx, sqlcgen.UpsertRepositoryParams{
		GitConnectionID: c.ID, ExternalID: "42", FullName: "acme/api", DefaultBranch: "main",
		CloneUrl: "https://github.com/acme/api.git", WebUrl: "https://github.com/acme/api",
	}); err != nil {
		t.Fatal(err)
	}

	if err := repo.DeleteConnection(ctx, c.ID); !errors.Is(err, git.ErrConnectionInUse) {
		t.Fatalf("delete in use = %v, want ErrConnectionInUse", err)
	}
	if _, err := testPool.Exec(ctx, "DELETE FROM repositories"); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeleteConnection(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeleteConnection(ctx, c.ID); !errors.Is(err, git.ErrConnectionNotFound) {
		t.Fatalf("second delete = %v", err)
	}
}

func TestDeletingCreatorKeepsConnection(t *testing.T) {
	ctx, q := setup(t)
	repo := NewGitConnections(testPool)
	owner := createUser(t, ctx, q, "gone@example.com")
	c, _ := repo.CreateConnection(ctx, newConnection(owner.ID, "7"), []byte("x"))

	if _, err := testPool.Exec(ctx, "DELETE FROM users WHERE id = $1", owner.ID); err != nil {
		t.Fatal(err)
	}
	got, err := repo.GetConnection(ctx, c.ID)
	if err != nil || got.CreatedBy != uuid.Nil {
		t.Fatalf("connection after creator deletion = %+v, %v", got, err)
	}
}

func TestUpsertRepository(t *testing.T) {
	ctx, q := setup(t)
	owner := createUser(t, ctx, q, "up@example.com")
	c, _ := NewGitConnections(testPool).CreateConnection(ctx, newConnection(owner.ID, "9"), []byte("x"))
	params := sqlcgen.UpsertRepositoryParams{
		GitConnectionID: c.ID, ExternalID: "42", FullName: "acme/api", DefaultBranch: "main",
		CloneUrl: "https://github.com/acme/api.git", WebUrl: "https://github.com/acme/api",
	}
	first, err := q.UpsertRepository(ctx, params)
	if err != nil {
		t.Fatal(err)
	}
	params.FullName, params.DefaultBranch = "acme/api-renamed", "develop"
	second, err := q.UpsertRepository(ctx, params)
	if err != nil || second.ID != first.ID || second.FullName != "acme/api-renamed" || second.DefaultBranch != "develop" {
		t.Fatalf("upsert = %+v, %v", second, err)
	}
}
