//go:build integration

package postgres

import (
	"bytes"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/session"
	"deployops/internal/domain/user"
)

func TestUsersRepository(t *testing.T) {
	ctx, q := setup(t)
	users := NewUsers(testPool)
	row := createUser(t, ctx, q, "Dev@Example.com")

	u, hash, err := users.FindCredentialsByEmail(ctx, "dev@example.com")
	if err != nil || u.ID != row.ID || u.Role != user.RoleViewer || !u.Activated || hash != *row.PasswordHash {
		t.Fatalf("FindCredentialsByEmail = %+v, %q, %v", u, hash, err)
	}
	if _, _, err := users.FindCredentialsByEmail(ctx, "nobody@example.com"); !errors.Is(err, user.ErrNotFound) {
		t.Fatalf("unknown email = %v, want ErrNotFound", err)
	}

	byID, err := users.FindUserByID(ctx, row.ID)
	if err != nil || byID.Email != "Dev@Example.com" {
		t.Fatalf("FindUserByID = %+v, %v", byID, err)
	}
	if _, err := users.FindUserByID(ctx, uuid.New()); !errors.Is(err, user.ErrNotFound) {
		t.Fatalf("unknown id = %v, want ErrNotFound", err)
	}
}

func TestCreateInitialAdministrator(t *testing.T) {
	ctx, q := setup(t)
	users := NewUsers(testPool)
	createUser(t, ctx, q, "taken@example.com")

	if _, err := users.CreateInitialAdministrator(ctx, "TAKEN@example.com", "$argon2id$x"); !errors.Is(err, user.ErrEmailTaken) {
		t.Fatalf("taken email = %v, want ErrEmailTaken", err)
	}

	admin, err := users.CreateInitialAdministrator(ctx, "root@example.com", "$argon2id$x")
	if err != nil || admin.Role != user.RoleAdministrator {
		t.Fatalf("CreateInitialAdministrator = %+v, %v", admin, err)
	}
	if _, err := users.CreateInitialAdministrator(ctx, "other@example.com", "$argon2id$x"); !errors.Is(err, user.ErrAdministratorExists) {
		t.Fatalf("second administrator = %v, want ErrAdministratorExists", err)
	}
}

// TestCreateInitialAdministratorIsSerialized runs concurrent bootstraps:
// exactly one must win.
func TestCreateInitialAdministratorIsSerialized(t *testing.T) {
	ctx, _ := setup(t)
	users := NewUsers(testPool)

	const n = 4
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Go(func() {
			_, errs[i] = users.CreateInitialAdministrator(ctx, uuid.NewString()+"@example.com", "$argon2id$x")
		})
	}
	wg.Wait()

	won := 0
	for _, err := range errs {
		switch {
		case err == nil:
			won++
		case !errors.Is(err, user.ErrAdministratorExists):
			t.Fatalf("unexpected error: %v", err)
		}
	}
	var admins int
	if err := testPool.QueryRow(ctx, "SELECT count(*) FROM users WHERE role = 'administrator'").Scan(&admins); err != nil {
		t.Fatal(err)
	}
	if won != 1 || admins != 1 {
		t.Fatalf("won = %d, administrators = %d; want 1 and 1", won, admins)
	}
}

func TestSessionsRepository(t *testing.T) {
	ctx, q := setup(t)
	sessions := NewSessions(testPool)
	owner := createUser(t, ctx, q, "s@example.com")

	t0 := time.Now().UTC().Truncate(time.Microsecond)
	tok, _ := session.NewToken(nil)
	policy := session.Policy{TTL: time.Hour, IdleTimeout: 10 * time.Minute}

	created, err := sessions.CreateSession(ctx, policy.New(owner.ID, tok, t0))
	if err != nil {
		t.Fatal(err)
	}
	if created.ID == uuid.Nil || !created.CreatedAt.Equal(t0) || !created.ExpiresAt.Equal(t0.Add(time.Hour)) {
		t.Fatalf("created = %+v", created)
	}

	found, err := sessions.FindSessionByTokenHash(ctx, tok.Hash())
	if err != nil || found.ID != created.ID || !bytes.Equal(found.TokenHash, tok.Hash()) {
		t.Fatalf("FindSessionByTokenHash = %+v, %v", found, err)
	}
	if _, err := sessions.FindSessionByTokenHash(ctx, tokenHash("unknown")); !errors.Is(err, session.ErrNotFound) {
		t.Fatalf("unknown hash = %v, want ErrNotFound", err)
	}

	// Touch only moves forward.
	if err := sessions.TouchSession(ctx, created.ID, t0.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := sessions.TouchSession(ctx, created.ID, t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	found, _ = sessions.FindSessionByTokenHash(ctx, tok.Hash())
	if !found.LastSeenAt.Equal(t0.Add(5 * time.Minute)) {
		t.Fatalf("LastSeenAt = %v, want %v", found.LastSeenAt, t0.Add(5*time.Minute))
	}

	// Revocation is recorded once.
	if err := sessions.RevokeSession(ctx, created.ID, t0.Add(6*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := sessions.RevokeSession(ctx, created.ID, t0.Add(7*time.Minute)); err != nil {
		t.Fatal(err)
	}
	found, _ = sessions.FindSessionByTokenHash(ctx, tok.Hash())
	if found.RevokedAt == nil || !found.RevokedAt.Equal(t0.Add(6*time.Minute)) {
		t.Fatalf("RevokedAt = %v", found.RevokedAt)
	}
	if policy.Active(found, t0.Add(8*time.Minute)) {
		t.Fatal("revoked session must be inactive")
	}
}

func TestRevokeUserSessions(t *testing.T) {
	ctx, q := setup(t)
	sessions := NewSessions(testPool)
	a := createUser(t, ctx, q, "a@example.com")
	b := createUser(t, ctx, q, "b@example.com")
	now := time.Now().UTC()
	policy := session.Policy{TTL: time.Hour, IdleTimeout: time.Hour}
	for _, owner := range []uuid.UUID{a.ID, a.ID, b.ID} {
		tok, _ := session.NewToken(nil)
		if _, err := sessions.CreateSession(ctx, policy.New(owner, tok, now)); err != nil {
			t.Fatal(err)
		}
	}

	n, err := sessions.RevokeUserSessions(ctx, a.ID, now)
	if err != nil || n != 2 {
		t.Fatalf("RevokeUserSessions = %d, %v; want 2", n, err)
	}
	if n, _ := sessions.RevokeUserSessions(ctx, a.ID, now); n != 0 {
		t.Fatalf("second revocation affected %d sessions", n)
	}
	var active int
	if err := testPool.QueryRow(ctx, "SELECT count(*) FROM sessions WHERE revoked_at IS NULL").Scan(&active); err != nil {
		t.Fatal(err)
	}
	if active != 1 {
		t.Fatalf("active sessions = %d, want b's only", active)
	}
}

func TestPurgeSessions(t *testing.T) {
	ctx, q := setup(t)
	sessions := NewSessions(testPool)
	owner := createUser(t, ctx, q, "p@example.com")
	now := time.Now().UTC()
	cutoff := now.Add(-24 * time.Hour)
	idleCutoff := cutoff.Add(-time.Hour)

	insert := func(name string, created, lastSeen, expires time.Time, revoked *time.Time) {
		t.Helper()
		s, err := sessions.CreateSession(ctx, session.Session{
			UserID: owner.ID, TokenHash: tokenHash(name), CreatedAt: created, LastSeenAt: lastSeen, ExpiresAt: expires,
		})
		if err != nil {
			t.Fatal(err)
		}
		if revoked != nil {
			if err := sessions.RevokeSession(ctx, s.ID, *revoked); err != nil {
				t.Fatal(err)
			}
		}
	}
	old := now.Add(-72 * time.Hour)
	revokedLongAgo := now.Add(-48 * time.Hour)
	revokedRecently := now.Add(-time.Hour)

	insert("keep-active", now, now, now.Add(time.Hour), nil)
	insert("keep-recently-revoked", now.Add(-2*time.Hour), now.Add(-2*time.Hour), now.Add(time.Hour), &revokedRecently)
	insert("purge-expired", old, now.Add(-30*time.Hour), now.Add(-30*time.Hour), nil)
	insert("purge-revoked", old, old.Add(time.Hour), now.Add(time.Hour), &revokedLongAgo)
	insert("purge-idle", old, now.Add(-26*time.Hour), now.Add(time.Hour), nil)

	n, err := sessions.PurgeSessions(ctx, cutoff, idleCutoff)
	if err != nil || n != 3 {
		t.Fatalf("PurgeSessions = %d, %v; want 3", n, err)
	}
	for _, name := range []string{"keep-active", "keep-recently-revoked"} {
		if _, err := sessions.FindSessionByTokenHash(ctx, tokenHash(name)); err != nil {
			t.Errorf("%s must be kept: %v", name, err)
		}
	}
}
