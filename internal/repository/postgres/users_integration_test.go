//go:build integration

package postgres

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/user"
	"deployops/internal/repository/postgres/sqlcgen"
)

func passwordToken(userID uuid.UUID, purpose user.TokenPurpose, secret string, at time.Time) user.PasswordToken {
	return user.PasswordToken{
		ID: uuid.New(), UserID: userID, Purpose: purpose, TokenHash: tokenHash(secret),
		CreatedAt: at, ExpiresAt: at.Add(72 * time.Hour),
	}
}

func TestInvitedUserLifecycle(t *testing.T) {
	ctx, q := setup(t)
	users := NewUsers(testPool)
	at := time.Now().UTC().Truncate(time.Microsecond)
	admin, err := users.CreateInitialAdministrator(ctx, "root@example.com", "$argon2id$root")
	if err != nil {
		t.Fatal(err)
	}

	tok := passwordToken(uuid.Nil, user.PurposeActivation, "invite-1", at)
	tok.CreatedBy = admin.ID
	invited, err := users.CreateInvitedUser(ctx, "dev@example.com", user.RoleDeveloper, tok)
	if err != nil || invited.Activated || invited.Role != user.RoleDeveloper {
		t.Fatalf("CreateInvitedUser = %+v, %v", invited, err)
	}
	if _, err := users.CreateInvitedUser(ctx, "DEV@example.com", user.RoleViewer, passwordToken(uuid.Nil, user.PurposeActivation, "dup", at)); !errors.Is(err, user.ErrEmailTaken) {
		t.Fatalf("duplicate = %v, want ErrEmailTaken", err)
	}
	if _, hash, err := users.FindCredentialsByEmail(ctx, "dev@example.com"); err != nil || hash != "" {
		t.Fatalf("an invited account has no password: %q, %v", hash, err)
	}

	accounts, err := users.ListAccounts(ctx)
	if err != nil || len(accounts) != 2 {
		t.Fatalf("ListAccounts = %+v, %v", accounts, err)
	}
	for _, a := range accounts {
		switch a.Email {
		case "dev@example.com":
			if a.LinkExpiresAt == nil || !a.LinkExpiresAt.Equal(tok.ExpiresAt) {
				t.Fatalf("pending link = %v", a.LinkExpiresAt)
			}
		case "root@example.com":
			if a.LinkExpiresAt != nil || !a.Activated {
				t.Fatalf("root = %+v", a)
			}
		}
	}

	// A new link replaces the pending one.
	next := passwordToken(invited.ID, user.PurposeActivation, "invite-2", at)
	if err := users.ReplacePasswordToken(ctx, next); err != nil {
		t.Fatal(err)
	}
	if _, err := users.FindPasswordToken(ctx, tokenHash("invite-1")); !errors.Is(err, user.ErrTokenNotFound) {
		t.Fatalf("replaced link = %v, want ErrTokenNotFound", err)
	}
	found, err := users.FindPasswordToken(ctx, tokenHash("invite-2"))
	if err != nil || found.UserID != invited.ID || found.UsedAt != nil {
		t.Fatalf("FindPasswordToken = %+v, %v", found, err)
	}

	// An expired link is refused by the database too.
	if err := users.UsePasswordToken(ctx, found, "$argon2id$late", found.ExpiresAt); !errors.Is(err, user.ErrTokenUsed) {
		t.Fatalf("expired use = %v, want ErrTokenUsed", err)
	}

	// Using the link sets the password and ends every session, once.
	sess, err := q.CreateSession(ctx, sessionParams(invited.ID, tokenHash("session-before")))
	if err != nil {
		t.Fatal(err)
	}
	if err := users.UsePasswordToken(ctx, found, "$argon2id$dev", at); err != nil {
		t.Fatal(err)
	}
	if err := users.UsePasswordToken(ctx, found, "$argon2id$again", at); !errors.Is(err, user.ErrTokenUsed) {
		t.Fatalf("second use = %v, want ErrTokenUsed", err)
	}
	u, hash, err := users.FindCredentialsByEmail(ctx, "dev@example.com")
	if err != nil || hash != "$argon2id$dev" || !u.Activated || !u.CanSignIn() {
		t.Fatalf("after activation: %+v, %q, %v", u, hash, err)
	}
	if s, _ := q.GetSessionByTokenHash(ctx, sess.TokenHash); s.RevokedAt == nil {
		t.Fatal("activating must revoke the sessions of the account")
	}
	if accounts, _ := users.ListAccounts(ctx); accounts[0].LinkExpiresAt != nil || accounts[1].LinkExpiresAt != nil {
		t.Fatal("a used link is no longer pending")
	}
}

func TestChangePasswordKeepsCurrentSession(t *testing.T) {
	ctx, q := setup(t)
	users := NewUsers(testPool)
	row := createUser(t, ctx, q, "v@example.com")
	keep, err := q.CreateSession(ctx, sessionParams(row.ID, tokenHash("keep")))
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.CreateSession(ctx, sessionParams(row.ID, tokenHash("other")))
	if err != nil {
		t.Fatal(err)
	}
	if err := users.ChangePassword(ctx, row.ID, "$argon2id$new", keep.ID, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if _, hash, _ := users.FindCredentialsByEmail(ctx, "v@example.com"); hash != "$argon2id$new" {
		t.Fatalf("hash = %q", hash)
	}
	k, _ := q.GetSessionByTokenHash(ctx, keep.TokenHash)
	o, _ := q.GetSessionByTokenHash(ctx, other.TokenHash)
	if k.RevokedAt != nil || o.RevokedAt == nil {
		t.Fatalf("kept revoked = %v, other revoked = %v", k.RevokedAt, o.RevokedAt)
	}
}

func TestUpdateAccessAndLastAdministrator(t *testing.T) {
	ctx, q := setup(t)
	users := NewUsers(testPool)
	at := time.Now().UTC()
	root, err := users.CreateInitialAdministrator(ctx, "root@example.com", "$argon2id$root")
	if err != nil {
		t.Fatal(err)
	}
	// An administrator that never activated its account does not count.
	if _, err := users.CreateInvitedUser(ctx, "pending@example.com", user.RoleAdministrator, passwordToken(uuid.Nil, user.PurposeActivation, "p", at)); err != nil {
		t.Fatal(err)
	}
	for name, a := range map[string]user.Access{
		"demote":  {Role: user.RoleDeveloper},
		"disable": {Role: user.RoleAdministrator, Disabled: true},
	} {
		if _, err := users.UpdateAccess(ctx, root.ID, a, at); !errors.Is(err, user.ErrLastAdministrator) {
			t.Fatalf("%s the last administrator = %v, want ErrLastAdministrator", name, err)
		}
	}
	if err := users.DeleteUser(ctx, root.ID); !errors.Is(err, user.ErrLastAdministrator) {
		t.Fatalf("delete the last administrator = %v", err)
	}
	if u, _ := users.FindUserByID(ctx, root.ID); u.Role != user.RoleAdministrator || u.DisabledAt != nil {
		t.Fatalf("a refused change must roll back: %+v", u)
	}

	// With a second active administrator, the first can be disabled: its
	// sessions end, and enabling it back keeps the original date cleared.
	second := createUser(t, ctx, q, "second@example.com")
	if _, err := users.UpdateAccess(ctx, second.ID, user.Access{Role: user.RoleAdministrator}, at); err != nil {
		t.Fatal(err)
	}
	sess, err := q.CreateSession(ctx, sessionParams(root.ID, tokenHash("root-session")))
	if err != nil {
		t.Fatal(err)
	}
	disabled, err := users.UpdateAccess(ctx, root.ID, user.Access{Role: user.RoleAdministrator, Disabled: true}, at)
	if err != nil || disabled.DisabledAt == nil || disabled.CanSignIn() {
		t.Fatalf("disable = %+v, %v", disabled, err)
	}
	if s, _ := q.GetSessionByTokenHash(ctx, sess.TokenHash); s.RevokedAt == nil {
		t.Fatal("disabling must revoke the sessions")
	}
	again, err := users.UpdateAccess(ctx, root.ID, user.Access{Role: user.RoleAdministrator, Disabled: true}, at.Add(time.Hour))
	if err != nil || !again.DisabledAt.Equal(*disabled.DisabledAt) {
		t.Fatalf("disabling twice must keep the first date: %v, %v", again.DisabledAt, err)
	}
	// Now second is the last active administrator.
	if _, err := users.UpdateAccess(ctx, second.ID, user.Access{Role: user.RoleViewer}, at); !errors.Is(err, user.ErrLastAdministrator) {
		t.Fatalf("demote the remaining administrator = %v", err)
	}
	enabled, err := users.UpdateAccess(ctx, root.ID, user.Access{Role: user.RoleAdministrator}, at)
	if err != nil || enabled.DisabledAt != nil {
		t.Fatalf("enable = %+v, %v", enabled, err)
	}
	if err := users.DeleteUser(ctx, second.ID); err != nil {
		t.Fatal(err)
	}
	if err := users.DeleteUser(ctx, second.ID); !errors.Is(err, user.ErrNotFound) {
		t.Fatalf("delete twice = %v", err)
	}
	if _, err := users.UpdateAccess(ctx, uuid.New(), user.Access{Role: user.RoleViewer}, at); !errors.Is(err, user.ErrNotFound) {
		t.Fatalf("unknown user = %v", err)
	}
}

// TestConcurrentDemotionsKeepOneAdministrator demotes two administrators
// at once: the advisory lock lets exactly one succeed.
func TestConcurrentDemotionsKeepOneAdministrator(t *testing.T) {
	ctx, q := setup(t)
	users := NewUsers(testPool)
	var ids []uuid.UUID
	for _, email := range []string{"a@example.com", "b@example.com"} {
		row, err := q.CreateUser(ctx, sqlcgen.CreateUserParams{Email: email, PasswordHash: ptr("$argon2id$x"), Role: "administrator"})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, row.ID)
	}
	var wg sync.WaitGroup
	errs := make([]error, len(ids))
	for i, id := range ids {
		wg.Go(func() {
			_, errs[i] = users.UpdateAccess(ctx, id, user.Access{Role: user.RoleViewer}, time.Now().UTC())
		})
	}
	wg.Wait()
	failed := 0
	for _, err := range errs {
		if errors.Is(err, user.ErrLastAdministrator) {
			failed++
		} else if err != nil {
			t.Fatal(err)
		}
	}
	if failed != 1 {
		t.Fatalf("errors = %v, want exactly one ErrLastAdministrator", errs)
	}
}

func TestPasswordTokenConstraints(t *testing.T) {
	ctx, q := setup(t)
	row := createUser(t, ctx, q, "c@example.com")
	at := time.Now().UTC()
	base := sqlcgen.CreatePasswordTokenParams{
		ID: uuid.New(), UserID: row.ID, Purpose: "activation", TokenHash: tokenHash("t"), CreatedAt: at, ExpiresAt: at.Add(time.Hour),
	}
	bad := map[string]func(*sqlcgen.CreatePasswordTokenParams){
		"purpose": func(p *sqlcgen.CreatePasswordTokenParams) { p.Purpose = "login" },
		"hash":    func(p *sqlcgen.CreatePasswordTokenParams) { p.TokenHash = []byte("short") },
		"expiry":  func(p *sqlcgen.CreatePasswordTokenParams) { p.ExpiresAt = at },
	}
	for name, mutate := range bad {
		t.Run(name, func(t *testing.T) {
			p := base
			p.ID = uuid.New()
			mutate(&p)
			if err := q.CreatePasswordToken(ctx, p); pgCode(err) != checkViolation {
				t.Fatalf("error = %v, want check violation", err)
			}
		})
	}
	if err := q.CreatePasswordToken(ctx, base); err != nil {
		t.Fatal(err)
	}
	// Deleting the user deletes its links.
	if _, err := q.DeleteUser(ctx, row.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := q.GetPasswordTokenByHash(ctx, base.TokenHash); err == nil {
		t.Fatal("links must be deleted with their user")
	}
}
