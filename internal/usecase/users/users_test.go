package users

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/authz"
	"deployops/internal/domain/session"
	"deployops/internal/domain/user"
)

// memStore is an in-memory Store mirroring the guarantees of the
// PostgreSQL repository.
type memStore struct {
	mu       sync.Mutex
	users    map[uuid.UUID]user.User
	hashes   map[uuid.UUID]string
	tokens   map[uuid.UUID]user.PasswordToken
	revoked  map[uuid.UUID]uuid.UUID // user → kept session (uuid.Nil: none)
	failNext error
}

func newMemStore() *memStore {
	return &memStore{
		users: map[uuid.UUID]user.User{}, hashes: map[uuid.UUID]string{},
		tokens: map[uuid.UUID]user.PasswordToken{}, revoked: map[uuid.UUID]uuid.UUID{},
	}
}

func (m *memStore) add(email string, role user.Role, hash string) user.User {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := user.User{ID: uuid.New(), Email: email, Role: role, Activated: hash != ""}
	m.users[u.ID] = u
	m.hashes[u.ID] = hash
	return u
}

func (m *memStore) ListAccounts(context.Context) ([]user.Account, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []user.Account
	for _, u := range m.users {
		a := user.Account{User: u}
		for _, t := range m.tokens {
			if t.UserID == u.ID && t.UsedAt == nil {
				e := t.ExpiresAt
				a.LinkExpiresAt = &e
			}
		}
		out = append(out, a)
	}
	return out, nil
}

func (m *memStore) FindUserByID(_ context.Context, id uuid.UUID) (user.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[id]
	if !ok {
		return user.User{}, user.ErrNotFound
	}
	return u, nil
}

func (m *memStore) FindCredentialsByEmail(_ context.Context, email string) (user.User, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, u := range m.users {
		if u.Email == email {
			return u, m.hashes[id], nil
		}
	}
	return user.User{}, "", user.ErrNotFound
}

func (m *memStore) CreateInvitedUser(_ context.Context, email string, role user.Role, tok user.PasswordToken) (user.User, error) {
	m.mu.Lock()
	for _, u := range m.users {
		if u.Email == email {
			m.mu.Unlock()
			return user.User{}, user.ErrEmailTaken
		}
	}
	m.mu.Unlock()
	u := m.add(email, role, "")
	tok.UserID = u.ID
	m.mu.Lock()
	m.tokens[tok.ID] = tok
	m.mu.Unlock()
	return u, nil
}

func (m *memStore) ReplacePasswordToken(_ context.Context, tok user.PasswordToken) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, t := range m.tokens {
		if t.UserID == tok.UserID && t.UsedAt == nil {
			delete(m.tokens, id)
		}
	}
	m.tokens[tok.ID] = tok
	return nil
}

func (m *memStore) FindPasswordToken(_ context.Context, hash []byte) (user.PasswordToken, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.tokens {
		if bytes.Equal(t.TokenHash, hash) {
			return t, nil
		}
	}
	return user.PasswordToken{}, user.ErrTokenNotFound
}

func (m *memStore) UsePasswordToken(_ context.Context, tok user.PasswordToken, hash string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.failNext; err != nil {
		m.failNext = nil
		return err
	}
	cur := m.tokens[tok.ID]
	if cur.UsedAt != nil {
		return user.ErrTokenUsed
	}
	cur.UsedAt = &at
	m.tokens[tok.ID] = cur
	m.hashes[tok.UserID] = hash
	u := m.users[tok.UserID]
	u.Activated = true
	m.users[tok.UserID] = u
	m.revoked[tok.UserID] = uuid.Nil
	return nil
}

func (m *memStore) ChangePassword(_ context.Context, id uuid.UUID, hash string, keep uuid.UUID, _ time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.hashes[id] = hash
	m.revoked[id] = keep
	return nil
}

func (m *memStore) activeAdmins(except uuid.UUID) int {
	n := 0
	for id, u := range m.users {
		if id != except && u.Role == user.RoleAdministrator && u.CanSignIn() {
			n++
		}
	}
	return n
}

func (m *memStore) UpdateAccess(_ context.Context, id uuid.UUID, a user.Access, at time.Time) (user.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[id]
	if !ok {
		return user.User{}, user.ErrNotFound
	}
	wasAdmin := u.Role == user.RoleAdministrator && u.CanSignIn()
	u.Role = a.Role
	u.DisabledAt = nil
	if a.Disabled {
		u.DisabledAt = &at
	}
	if wasAdmin && !(u.Role == user.RoleAdministrator && u.CanSignIn()) && m.activeAdmins(id) == 0 {
		return user.User{}, user.ErrLastAdministrator
	}
	m.users[id] = u
	if a.Disabled {
		m.revoked[id] = uuid.Nil
	}
	return u, nil
}

func (m *memStore) DeleteUser(_ context.Context, id uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[id]
	if !ok {
		return user.ErrNotFound
	}
	if u.Role == user.RoleAdministrator && u.CanSignIn() && m.activeAdmins(id) == 0 {
		return user.ErrLastAdministrator
	}
	delete(m.users, id)
	return nil
}

// fakeHasher "hashes" by prefixing.
type fakeHasher struct{}

func (fakeHasher) Hash(_ context.Context, p string) (string, error) { return "hashed:" + p, nil }
func (fakeHasher) Verify(_ context.Context, p, enc string) (bool, error) {
	return enc != "" && enc == "hashed:"+p, nil
}

type denyAfter struct {
	mu   sync.Mutex
	left map[string]int
	n    int
}

func (d *denyAfter) Allow(key string) (bool, time.Duration) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.left == nil {
		d.left = map[string]int{}
	}
	if _, ok := d.left[key]; !ok {
		d.left[key] = d.n
	}
	if d.left[key] == 0 {
		return false, 5 * time.Second
	}
	d.left[key]--
	return true, 0
}

type fixture struct {
	svc   *Service
	store *memStore
	now   time.Time
	admin user.User
	logs  *bytes.Buffer
}

func newFixture(t *testing.T, mutate ...func(*Options)) *fixture {
	t.Helper()
	f := &fixture{store: newMemStore(), now: time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC), logs: &bytes.Buffer{}}
	f.admin = f.store.add("admin@example.com", user.RoleAdministrator, "hashed:correct horse battery")
	opts := Options{PublicURL: "https://deploy.example.com/", Now: func() time.Time { return f.now }}
	for _, m := range mutate {
		m(&opts)
	}
	f.svc = NewService(f.store, fakeHasher{}, slog.New(slog.NewTextHandler(f.logs, nil)), opts)
	return f
}

func (f *fixture) as(u user.User) authz.Principal { return authz.PrincipalOf(u) }

func tokenOf(t *testing.T, l Link) string {
	t.Helper()
	prefix := "https://deploy.example.com" + LinkPath + "#"
	if !strings.HasPrefix(l.URL, prefix) {
		t.Fatalf("link URL = %q", l.URL)
	}
	return strings.TrimPrefix(l.URL, prefix)
}

func wantKind(t *testing.T, err error, kind apperror.Kind) *apperror.Error {
	t.Helper()
	e, ok := apperror.As(err)
	if !ok || e.Kind != kind {
		t.Fatalf("error = %v, want kind %s", err, kind)
	}
	return e
}

func TestInviteActivateAndSignIn(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	l, err := f.svc.Invite(ctx, f.as(f.admin), InviteInput{Email: " Dev@Example.com ", Role: "developer"})
	if err != nil {
		t.Fatal(err)
	}
	if l.User.Email != "dev@example.com" || l.User.Role != user.RoleDeveloper || l.User.Activated {
		t.Fatalf("user = %+v", l.User)
	}
	if l.Purpose != user.PurposeActivation || !l.ExpiresAt.Equal(f.now.Add(DefaultLinkTTL)) {
		t.Fatalf("link = %+v", l)
	}
	raw := tokenOf(t, l)
	stored, err := f.store.FindPasswordToken(ctx, session.Token(raw).Hash())
	if err != nil {
		t.Fatal("the link must be stored under the hash of its token")
	}
	if bytes.Contains(stored.TokenHash, []byte(raw)) || stored.CreatedBy != f.admin.ID {
		t.Fatalf("stored token = %+v", stored)
	}

	info, err := f.svc.InspectLink(ctx, raw, "203.0.113.1")
	if err != nil || info.Email != "dev@example.com" || info.Purpose != user.PurposeActivation {
		t.Fatalf("InspectLink = %+v, %v", info, err)
	}
	if _, err := f.svc.SetPassword(ctx, SetPasswordInput{Token: raw, Password: "un mot de passe solide"}); err != nil {
		t.Fatal(err)
	}
	u, hash, _ := f.store.FindCredentialsByEmail(ctx, "dev@example.com")
	if !u.Activated || hash != "hashed:un mot de passe solide" {
		t.Fatalf("user = %+v, hash = %q", u, hash)
	}
	if _, ok := f.store.revoked[u.ID]; !ok {
		t.Fatal("setting a password must revoke the sessions of the account")
	}
	// Single use.
	_, err = f.svc.SetPassword(ctx, SetPasswordInput{Token: raw, Password: "un autre mot de passe"})
	wantKind(t, err, apperror.KindNotFound)
	if strings.Contains(f.logs.String(), raw) {
		t.Fatal("the token must never be logged")
	}
}

func TestInviteValidation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for name, in := range map[string]InviteInput{
		"bad email": {Email: "pas-un-email", Role: "viewer"},
		"bad role":  {Email: "x@example.com", Role: "root"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := f.svc.Invite(ctx, f.as(f.admin), in)
			wantKind(t, err, apperror.KindValidation)
		})
	}
	_, err := f.svc.Invite(ctx, f.as(f.admin), InviteInput{Email: "ADMIN@example.com", Role: "viewer"})
	wantKind(t, err, apperror.KindConflict)
}

func TestOnlyAdministratorsManageUsers(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for _, role := range []user.Role{user.RoleDeveloper, user.RoleViewer} {
		p := f.as(f.store.add(string(role)+"@example.com", role, "hashed:x"))
		calls := map[string]error{}
		_, calls["list"] = f.svc.List(ctx, p)
		_, calls["invite"] = f.svc.Invite(ctx, p, InviteInput{Email: "n@example.com", Role: "administrator"})
		_, calls["link"] = f.svc.IssueLink(ctx, p, f.admin.ID)
		r := "viewer"
		_, calls["access"] = f.svc.UpdateAccess(ctx, p, f.admin.ID, AccessInput{Role: &r})
		calls["delete"] = f.svc.Delete(ctx, p, f.admin.ID)
		for name, err := range calls {
			if e, ok := apperror.As(err); !ok || e.Kind != apperror.KindForbidden {
				t.Errorf("%s as %s: %v, want forbidden", name, role, err)
			}
		}
	}
}

func TestUnusableLinksGetTheSameAnswer(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	expired, _ := f.svc.Invite(ctx, f.as(f.admin), InviteInput{Email: "old@example.com", Role: "viewer"})
	f.now = f.now.Add(DefaultLinkTTL + time.Minute)
	replaced, _ := f.svc.Invite(ctx, f.as(f.admin), InviteInput{Email: "re@example.com", Role: "viewer"})
	if _, err := f.svc.IssueLink(ctx, f.as(f.admin), replaced.User.ID); err != nil {
		t.Fatal(err)
	}
	disabled, _ := f.svc.Invite(ctx, f.as(f.admin), InviteInput{Email: "off@example.com", Role: "viewer"})
	yes := true
	if _, err := f.svc.UpdateAccess(ctx, f.as(f.admin), disabled.User.ID, AccessInput{Disabled: &yes}); err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string]string{
		"malformed": "nope",
		"unknown":   strings.Repeat("A", 43),
		"expired":   tokenOf(t, expired),
		"replaced":  tokenOf(t, replaced),
		"disabled":  tokenOf(t, disabled),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := f.svc.InspectLink(ctx, raw, "")
			if e := wantKind(t, err, apperror.KindNotFound); e.Message != msgInvalidLink {
				t.Fatalf("message = %q", e.Message)
			}
			_, err = f.svc.SetPassword(ctx, SetPasswordInput{Token: raw, Password: "un mot de passe solide"})
			wantKind(t, err, apperror.KindNotFound)
		})
	}
}

func TestSetPasswordPolicyAndRace(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	l, _ := f.svc.Invite(ctx, f.as(f.admin), InviteInput{Email: "v@example.com", Role: "viewer"})
	_, err := f.svc.SetPassword(ctx, SetPasswordInput{Token: tokenOf(t, l), Password: "court"})
	wantKind(t, err, apperror.KindValidation)

	f.store.failNext = user.ErrTokenUsed // consumed between the check and the update
	_, err = f.svc.SetPassword(ctx, SetPasswordInput{Token: tokenOf(t, l), Password: "un mot de passe solide"})
	wantKind(t, err, apperror.KindNotFound)
}

func TestIssueLinkPurpose(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	dev := f.store.add("dev@example.com", user.RoleDeveloper, "hashed:ancien mot de passe")
	l, err := f.svc.IssueLink(ctx, f.as(f.admin), dev.ID)
	if err != nil || l.Purpose != user.PurposeReset {
		t.Fatalf("IssueLink = %+v, %v", l, err)
	}
	// The current password keeps working until the link is used.
	if _, hash, _ := f.store.FindCredentialsByEmail(ctx, "dev@example.com"); hash != "hashed:ancien mot de passe" {
		t.Fatal("issuing a link must not change the password")
	}
	if _, err := f.svc.SetPassword(ctx, SetPasswordInput{Token: tokenOf(t, l), Password: "nouveau mot de passe"}); err != nil {
		t.Fatal(err)
	}
	if _, hash, _ := f.store.FindCredentialsByEmail(ctx, "dev@example.com"); hash != "hashed:nouveau mot de passe" {
		t.Fatalf("hash = %q", hash)
	}
	_, err = f.svc.IssueLink(ctx, f.as(f.admin), uuid.New())
	wantKind(t, err, apperror.KindNotFound)
}

func TestUpdateAccess(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	dev := f.store.add("dev@example.com", user.RoleDeveloper, "hashed:x")
	viewer := "viewer"
	u, err := f.svc.UpdateAccess(ctx, f.as(f.admin), dev.ID, AccessInput{Role: &viewer})
	if err != nil || u.Role != user.RoleViewer || u.DisabledAt != nil {
		t.Fatalf("UpdateAccess = %+v, %v", u, err)
	}
	yes, no := true, false
	u, err = f.svc.UpdateAccess(ctx, f.as(f.admin), dev.ID, AccessInput{Disabled: &yes})
	if err != nil || u.DisabledAt == nil || u.Role != user.RoleViewer {
		t.Fatalf("disable = %+v, %v", u, err)
	}
	if _, ok := f.store.revoked[dev.ID]; !ok {
		t.Fatal("disabling must revoke the sessions")
	}
	_, err = f.svc.IssueLink(ctx, f.as(f.admin), dev.ID)
	wantKind(t, err, apperror.KindConflict)
	if u, _ = f.svc.UpdateAccess(ctx, f.as(f.admin), dev.ID, AccessInput{Disabled: &no}); u.DisabledAt != nil {
		t.Fatal("enable")
	}
	bad := "superuser"
	_, err = f.svc.UpdateAccess(ctx, f.as(f.admin), dev.ID, AccessInput{Role: &bad})
	wantKind(t, err, apperror.KindValidation)
	_, err = f.svc.UpdateAccess(ctx, f.as(f.admin), uuid.New(), AccessInput{Disabled: &yes})
	wantKind(t, err, apperror.KindNotFound)
}

func TestAdministratorsCannotLockThemselvesOut(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	yes, dev := true, "developer"
	admin := f.as(f.admin)
	_, err := f.svc.UpdateAccess(ctx, admin, f.admin.ID, AccessInput{Role: &dev})
	if e := wantKind(t, err, apperror.KindConflict); e.Message != msgSelf {
		t.Fatalf("message = %q", e.Message)
	}
	_, err = f.svc.UpdateAccess(ctx, admin, f.admin.ID, AccessInput{Disabled: &yes})
	wantKind(t, err, apperror.KindConflict)
	wantKind(t, f.svc.Delete(ctx, admin, f.admin.ID), apperror.KindConflict)
	// Keeping one's own role and state is allowed.
	same := "administrator"
	if _, err := f.svc.UpdateAccess(ctx, admin, f.admin.ID, AccessInput{Role: &same}); err != nil {
		t.Fatal(err)
	}

	// Another administrator cannot remove the last active one.
	other := f.store.add("second@example.com", user.RoleAdministrator, "")
	if _, err := f.svc.UpdateAccess(ctx, f.as(other), f.admin.ID, AccessInput{Role: &dev}); err == nil ||
		wantKind(t, err, apperror.KindConflict).Message != msgLastAdmin {
		t.Fatalf("demoting the last active administrator: %v", err)
	}
	wantKind(t, f.svc.Delete(ctx, f.as(other), f.admin.ID), apperror.KindConflict)
}

func TestDelete(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	v := f.store.add("v@example.com", user.RoleViewer, "hashed:x")
	if err := f.svc.Delete(ctx, f.as(f.admin), v.ID); err != nil {
		t.Fatal(err)
	}
	wantKind(t, f.svc.Delete(ctx, f.as(f.admin), v.ID), apperror.KindNotFound)
}

func TestChangePassword(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	sess := uuid.New()
	p := f.as(f.admin)
	err := f.svc.ChangePassword(ctx, p, ChangePasswordInput{Current: "faux", New: "nouveau mot de passe", SessionID: sess})
	if e := wantKind(t, err, apperror.KindValidation); e.Details[0].Field != "current_password" {
		t.Fatalf("details = %+v", e.Details)
	}
	err = f.svc.ChangePassword(ctx, p, ChangePasswordInput{Current: "correct horse battery", New: "court", SessionID: sess})
	wantKind(t, err, apperror.KindValidation)
	if err := f.svc.ChangePassword(ctx, p, ChangePasswordInput{Current: "correct horse battery", New: "nouveau mot de passe", SessionID: sess}); err != nil {
		t.Fatal(err)
	}
	if f.store.hashes[f.admin.ID] != "hashed:nouveau mot de passe" || f.store.revoked[f.admin.ID] != sess {
		t.Fatal("the password must change and every other session be revoked")
	}
	err = f.svc.ChangePassword(ctx, authz.Principal{}, ChangePasswordInput{Current: "x", New: "nouveau mot de passe"})
	wantKind(t, err, apperror.KindUnauthorized)
}

func TestRateLimits(t *testing.T) {
	f := newFixture(t, func(o *Options) { o.Limiter = &denyAfter{n: 2} })
	ctx := context.Background()
	for range 2 {
		_, err := f.svc.InspectLink(ctx, "nope", "198.51.100.7")
		wantKind(t, err, apperror.KindNotFound)
	}
	_, err := f.svc.InspectLink(ctx, "nope", "198.51.100.7")
	wantKind(t, err, apperror.KindRateLimited)
	_, err = f.svc.SetPassword(ctx, SetPasswordInput{Token: "nope", Password: "x", ClientIP: "198.51.100.7"})
	wantKind(t, err, apperror.KindRateLimited)

	p := f.as(f.admin)
	for range 2 {
		_ = f.svc.ChangePassword(ctx, p, ChangePasswordInput{Current: "faux", New: "nouveau mot de passe"})
	}
	err = f.svc.ChangePassword(ctx, p, ChangePasswordInput{Current: "correct horse battery", New: "nouveau mot de passe"})
	wantKind(t, err, apperror.KindRateLimited)
}

func TestRandomFailure(t *testing.T) {
	f := newFixture(t, func(o *Options) { o.Random = io.LimitReader(strings.NewReader(""), 0) })
	_, err := f.svc.Invite(context.Background(), f.as(f.admin), InviteInput{Email: "x@example.com", Role: "viewer"})
	if err == nil || errors.Is(err, user.ErrEmailTaken) {
		t.Fatalf("err = %v", err)
	}
}
