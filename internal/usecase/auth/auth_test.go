package auth

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/session"
	"deployops/internal/domain/user"
)

var policy = session.Policy{TTL: 24 * time.Hour, IdleTimeout: time.Hour}

type fixture struct {
	svc    *Service
	store  *memStore
	hasher *fakeHasher
	clock  *clock
	admin  user.User
}

func newFixture(t *testing.T, mutate ...func(*Options)) *fixture {
	t.Helper()
	f := &fixture{store: newMemStore(), hasher: &fakeHasher{}, clock: &clock{t: time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)}}
	f.admin = f.store.addUser("admin@example.com", user.RoleAdministrator, "hashed:correct horse battery")
	opts := Options{Policy: policy, Now: f.clock.now}
	for _, m := range mutate {
		m(&opts)
	}
	f.svc = NewService(f.store, f.store, f.hasher, discardLogger(), opts)
	return f
}

func (f *fixture) login(t *testing.T) LoginResult {
	t.Helper()
	res, err := f.svc.Login(context.Background(), LoginInput{Email: "admin@example.com", Password: "correct horse battery"})
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	return res
}

func wantKind(t *testing.T, err error, kind apperror.Kind) *apperror.Error {
	t.Helper()
	e, ok := apperror.As(err)
	if !ok || e.Kind != kind {
		t.Fatalf("error = %v, want kind %s", err, kind)
	}
	return e
}

func TestLoginSuccess(t *testing.T) {
	f := newFixture(t)
	res, err := f.svc.Login(context.Background(), LoginInput{Email: "  ADMIN@example.com ", Password: "correct horse battery"})
	if err != nil {
		t.Fatal(err)
	}
	if res.User.ID != f.admin.ID {
		t.Fatalf("user = %+v", res.User)
	}
	if _, ok := session.ParseToken(res.Token.Reveal()); !ok {
		t.Fatal("token must be well formed")
	}
	if !res.ExpiresAt.Equal(f.clock.t.Add(policy.TTL)) {
		t.Fatalf("ExpiresAt = %v", res.ExpiresAt)
	}

	stored, err := f.store.FindSessionByTokenHash(context.Background(), res.Token.Hash())
	if err != nil {
		t.Fatal("session must be stored under the token hash")
	}
	if bytes.Contains(stored.TokenHash, []byte(res.Token.Reveal())) {
		t.Fatal("the raw token must never be stored")
	}
}

func TestLoginFailuresAreIndistinguishable(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	_, errWrong := f.svc.Login(ctx, LoginInput{Email: "admin@example.com", Password: "wrong password"})
	verifiesAfterWrong := f.hasher.verifies
	_, errUnknown := f.svc.Login(ctx, LoginInput{Email: "nobody@example.com", Password: "wrong password"})

	a := wantKind(t, errWrong, apperror.KindUnauthorized)
	b := wantKind(t, errUnknown, apperror.KindUnauthorized)
	if a.Message != b.Message || a.Message != msgInvalidCredentials {
		t.Fatalf("messages differ: %q vs %q", a.Message, b.Message)
	}
	if f.hasher.verifies != verifiesAfterWrong+1 {
		t.Fatal("an unknown email must still run one password verification")
	}
	if len(f.store.sessions) != 0 {
		t.Fatal("no session may be created on failure")
	}
}

func TestLoginRefusesInactiveAccounts(t *testing.T) {
	ctx := context.Background()
	t.Run("disabled", func(t *testing.T) {
		f := newFixture(t)
		at := f.clock.now()
		u := f.store.users[f.admin.ID]
		u.DisabledAt = &at
		f.store.users[f.admin.ID] = u
		_, err := f.svc.Login(ctx, LoginInput{Email: "admin@example.com", Password: "correct horse battery"})
		if e := wantKind(t, err, apperror.KindUnauthorized); e.Message != msgInvalidCredentials {
			t.Fatalf("message = %q", e.Message)
		}
	})
	t.Run("never activated", func(t *testing.T) {
		f := newFixture(t)
		f.store.addUser("invited@example.com", user.RoleViewer, "")
		before := f.hasher.verifies
		_, err := f.svc.Login(ctx, LoginInput{Email: "invited@example.com", Password: "anything at all"})
		if e := wantKind(t, err, apperror.KindUnauthorized); e.Message != msgInvalidCredentials {
			t.Fatalf("message = %q", e.Message)
		}
		if f.hasher.verifies != before+1 {
			t.Fatal("an invited account must cost one verification, like an unknown email")
		}
	})
}

func TestWarmPreparesDummyHash(t *testing.T) {
	f := newFixture(t)
	if err := f.svc.Warm(context.Background()); err != nil {
		t.Fatal(err)
	}
	hashes := f.hasher.hashes
	_, _ = f.svc.Login(context.Background(), LoginInput{Email: "nobody@example.com", Password: "x"})
	if f.hasher.hashes != hashes {
		t.Fatal("after Warm, an unknown email must cost a verification only")
	}
}

func TestLoginValidation(t *testing.T) {
	f := newFixture(t)
	cases := map[string]struct {
		in     LoginInput
		fields []string
	}{
		"empty":          {LoginInput{}, []string{"email", "password"}},
		"no password":    {LoginInput{Email: "admin@example.com"}, []string{"password"}},
		"huge password":  {LoginInput{Email: "admin@example.com", Password: strings.Repeat("x", user.MaxPasswordBytes+1)}, []string{"password"}},
		"invalid format": {LoginInput{Email: "not-an-email", Password: "x"}, []string{"email"}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			e := wantKind(t, mustFail(f.svc.Login(context.Background(), c.in)), apperror.KindValidation)
			var got []string
			for _, d := range e.Details {
				got = append(got, d.Field)
			}
			if strings.Join(got, ",") != strings.Join(c.fields, ",") {
				t.Fatalf("fields = %v, want %v", got, c.fields)
			}
		})
	}
	if f.hasher.verifies != 0 {
		t.Fatal("invalid input must not reach the hasher")
	}
}

func mustFail(_ LoginResult, err error) error { return err }

func TestLoginRateLimits(t *testing.T) {
	ipLimiter := &denyLimiter{deny: map[string]bool{"203.0.113.9": true}}
	emailLimiter := &denyLimiter{deny: map[string]bool{"victim@example.com": true}}
	f := newFixture(t, func(o *Options) {
		o.IPLimiter = ipLimiter
		o.EmailLimiter = emailLimiter
	})
	ctx := context.Background()

	_, err := f.svc.Login(ctx, LoginInput{Email: "admin@example.com", Password: "correct horse battery", ClientIP: "203.0.113.9"})
	e := wantKind(t, err, apperror.KindRateLimited)
	if e.RetryAfter != 42*time.Second {
		t.Fatalf("RetryAfter = %v", e.RetryAfter)
	}

	_, err = f.svc.Login(ctx, LoginInput{Email: " Victim@Example.com", Password: "x", ClientIP: "198.51.100.1"})
	wantKind(t, err, apperror.KindRateLimited)
	if got := emailLimiter.seen[len(emailLimiter.seen)-1]; got != "victim@example.com" {
		t.Fatalf("email key = %q, must be normalized", got)
	}
	if f.hasher.verifies != 0 {
		t.Fatal("throttled attempts must not reach the hasher")
	}

	if _, err := f.svc.Login(ctx, LoginInput{Email: "admin@example.com", Password: "correct horse battery", ClientIP: "198.51.100.1"}); err != nil {
		t.Fatalf("allowed attempt: %v", err)
	}
}

func TestLoginStoreError(t *testing.T) {
	f := newFixture(t)
	f.store.failNext = errors.New("db down")
	_, err := f.svc.Login(context.Background(), LoginInput{Email: "admin@example.com", Password: "x"})
	if _, ok := apperror.As(err); ok || err == nil {
		t.Fatalf("infrastructure errors must stay internal, got %v", err)
	}
}

func TestAuthenticate(t *testing.T) {
	f := newFixture(t)
	res := f.login(t)
	ctx := context.Background()

	id, err := f.svc.Authenticate(ctx, res.Token.Reveal())
	if err != nil || id.User.ID != f.admin.ID {
		t.Fatalf("Authenticate = %+v, %v", id, err)
	}
	if f.store.touches != 0 {
		t.Fatal("a session seen less than a minute ago must not be touched")
	}

	f.clock.advance(30 * time.Minute)
	if _, err := f.svc.Authenticate(ctx, res.Token.Reveal()); err != nil {
		t.Fatal(err)
	}
	if f.store.touches != 1 {
		t.Fatalf("touches = %d, want 1", f.store.touches)
	}

	// Activity keeps the session alive past the initial idle timeout.
	f.clock.advance(45 * time.Minute)
	if _, err := f.svc.Authenticate(ctx, res.Token.Reveal()); err != nil {
		t.Fatalf("session touched 45 min ago must be active: %v", err)
	}
}

func TestAuthenticateRejections(t *testing.T) {
	ctx := context.Background()
	cases := map[string]func(*fixture, LoginResult) string{
		"empty":     func(*fixture, LoginResult) string { return "" },
		"malformed": func(*fixture, LoginResult) string { return "not-a-token" },
		"unknown": func(*fixture, LoginResult) string {
			tok, _ := session.NewToken(nil)
			return tok.Reveal()
		},
		"idle": func(f *fixture, r LoginResult) string {
			f.clock.advance(policy.IdleTimeout)
			return r.Token.Reveal()
		},
		"expired": func(f *fixture, r LoginResult) string {
			for range 25 { // stay active by activity, then hit the absolute limit
				f.clock.advance(time.Hour - time.Minute)
				if _, err := f.svc.Authenticate(ctx, r.Token.Reveal()); err != nil {
					break
				}
			}
			return r.Token.Reveal()
		},
		"revoked": func(f *fixture, r LoginResult) string {
			if err := f.svc.Logout(ctx, r.Token.Reveal()); err != nil {
				panic(err)
			}
			return r.Token.Reveal()
		},
		"deleted user": func(f *fixture, r LoginResult) string {
			delete(f.store.users, f.admin.ID)
			return r.Token.Reveal()
		},
		"disabled user": func(f *fixture, r LoginResult) string {
			at := f.clock.now()
			u := f.store.users[f.admin.ID]
			u.DisabledAt = &at
			f.store.users[f.admin.ID] = u
			return r.Token.Reveal()
		},
	}
	for name, prepare := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			token := prepare(f, f.login(t))
			_, err := f.svc.Authenticate(ctx, token)
			if !errors.Is(err, ErrUnauthenticated) {
				t.Fatalf("Authenticate = %v, want ErrUnauthenticated", err)
			}
		})
	}
}

func TestLogoutIsIdempotent(t *testing.T) {
	f := newFixture(t)
	res := f.login(t)
	ctx := context.Background()

	for i := range 2 {
		if err := f.svc.Logout(ctx, res.Token.Reveal()); err != nil {
			t.Fatalf("logout %d: %v", i+1, err)
		}
	}
	for _, s := range f.store.sessions {
		if s.RevokedAt == nil || !s.RevokedAt.Equal(f.clock.t) {
			t.Fatalf("session must be revoked once at %v: %+v", f.clock.t, s.RevokedAt)
		}
	}
	for _, tok := range []string{"", "garbage"} {
		if err := f.svc.Logout(ctx, tok); err != nil {
			t.Fatalf("Logout(%q) = %v", tok, err)
		}
	}
}

func TestRevokeUserSessions(t *testing.T) {
	f := newFixture(t)
	a, b := f.login(t), f.login(t)
	n, err := f.svc.RevokeUserSessions(context.Background(), f.admin.ID)
	if err != nil || n != 2 {
		t.Fatalf("RevokeUserSessions = %d, %v", n, err)
	}
	for _, r := range []LoginResult{a, b} {
		if _, err := f.svc.Authenticate(context.Background(), r.Token.Reveal()); !errors.Is(err, ErrUnauthenticated) {
			t.Fatal("revoked sessions must not authenticate")
		}
	}
}

func TestPurgeSessions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	active := f.login(t)
	revoked := f.login(t)
	_ = f.svc.Logout(ctx, revoked.Token.Reveal())

	// Within the retention, nothing is deleted.
	f.clock.advance(PurgeRetention - time.Minute)
	if _, err := f.svc.Authenticate(ctx, active.Token.Reveal()); err == nil {
		t.Fatal("precondition: session idle for a day")
	}
	if n, _ := f.svc.PurgeSessions(ctx); n != 0 {
		t.Fatalf("purged %d sessions within retention", n)
	}

	f.clock.advance(policy.IdleTimeout + 2*time.Minute)
	n, err := f.svc.PurgeSessions(ctx)
	if err != nil || n != 2 {
		t.Fatalf("PurgeSessions = %d, %v; want 2", n, err)
	}
}

func TestLoginDoesNotLogSecrets(t *testing.T) {
	var logs bytes.Buffer
	f := newFixture(t)
	f.svc.logger = slog.New(slog.NewJSONHandler(&logs, nil))
	res := f.login(t)
	_, _ = f.svc.Login(context.Background(), LoginInput{Email: "admin@example.com", Password: "wrong password"})

	for _, secret := range []string{"correct horse", "wrong password", res.Token.Reveal()} {
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("logs contain a secret %q: %s", secret, logs.String())
		}
	}
	if !strings.Contains(logs.String(), "login failed") || !strings.Contains(logs.String(), "login succeeded") {
		t.Fatalf("sign-in outcomes must be logged: %s", logs.String())
	}
}

func TestBootstrap(t *testing.T) {
	ctx := context.Background()
	store := newMemStore()
	hasher := &fakeHasher{}
	b := NewBootstrapper(store, hasher)

	wantKind(t, errOf(b.CreateInitialAdmin(ctx, "bad", "correct horse battery")), apperror.KindValidation)
	wantKind(t, errOf(b.CreateInitialAdmin(ctx, "root@example.com", "short")), apperror.KindValidation)
	if hasher.hashes != 0 {
		t.Fatal("invalid input must not be hashed")
	}

	u, err := b.CreateInitialAdmin(ctx, " Root@Example.com ", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if u.Email != "root@example.com" || u.Role != user.RoleAdministrator || u.ID == uuid.Nil {
		t.Fatalf("admin = %+v", u)
	}
	if store.hashes[u.ID] != "hashed:correct horse battery" {
		t.Fatal("the stored value must be the hash")
	}

	e := wantKind(t, errOf(b.CreateInitialAdmin(ctx, "second@example.com", "correct horse battery")), apperror.KindConflict)
	if !errors.Is(e, user.ErrAdministratorExists) {
		t.Fatal("cause must be kept for logs")
	}
}

func errOf(_ user.User, err error) error { return err }
