package gitconn

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/authz"
	"deployops/internal/domain/git"
	"deployops/internal/domain/user"
	"deployops/internal/infrastructure/encryption"
)

var (
	admin     = authz.Principal{UserID: uuid.New(), Role: user.RoleAdministrator}
	developer = authz.Principal{UserID: uuid.New(), Role: user.RoleDeveloper}
	viewer    = authz.Principal{UserID: uuid.New(), Role: user.RoleViewer}
	t0        = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
)

type memStore struct {
	mu     sync.Mutex
	conns  map[uuid.UUID]git.Connection
	tokens map[uuid.UUID][]byte
	inUse  map[uuid.UUID]bool
}

func newMemStore() *memStore {
	return &memStore{conns: map[uuid.UUID]git.Connection{}, tokens: map[uuid.UUID][]byte{}, inUse: map[uuid.UUID]bool{}}
}

func (m *memStore) CreateConnection(_ context.Context, c git.Connection, enc []byte) (git.Connection, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, other := range m.conns {
		if other.Provider == c.Provider && other.APIURL == c.APIURL && other.ExternalAccountID == c.ExternalAccountID {
			return git.Connection{}, git.ErrConnectionExists
		}
	}
	c.CreatedAt, c.UpdatedAt = c.LastVerifiedAt, c.LastVerifiedAt
	m.conns[c.ID], m.tokens[c.ID] = c, enc
	return c, nil
}

func (m *memStore) ListConnections(context.Context) ([]git.Connection, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []git.Connection
	for _, c := range m.conns {
		out = append(out, c)
	}
	return out, nil
}

func (m *memStore) GetConnection(ctx context.Context, id uuid.UUID) (git.Connection, error) {
	c, _, err := m.GetConnectionWithToken(ctx, id)
	return c, err
}

func (m *memStore) GetConnectionWithToken(_ context.Context, id uuid.UUID) (git.Connection, []byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.conns[id]
	if !ok {
		return git.Connection{}, nil, git.ErrConnectionNotFound
	}
	return c, m.tokens[id], nil
}

func (m *memStore) update(id uuid.UUID, f func(*git.Connection)) (git.Connection, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.conns[id]
	if !ok {
		return git.Connection{}, git.ErrConnectionNotFound
	}
	f(&c)
	m.conns[id] = c
	return c, nil
}

func (m *memStore) RenameConnection(_ context.Context, id uuid.UUID, name string, at time.Time) (git.Connection, error) {
	return m.update(id, func(c *git.Connection) { c.Name, c.UpdatedAt = name, at })
}

func (m *memStore) ReplaceToken(_ context.Context, id uuid.UUID, enc []byte, acc git.Account, at time.Time) (git.Connection, error) {
	m.mu.Lock()
	m.tokens[id] = enc
	m.mu.Unlock()
	return m.update(id, func(c *git.Connection) {
		c.Status, c.LastError, c.TokenExpiresAt, c.AccountLogin, c.LastVerifiedAt = git.ConnectionActive, "", acc.TokenExpiresAt, acc.Login, at
	})
}

func (m *memStore) RecordVerification(_ context.Context, id uuid.UUID, st git.ConnectionStatus, msg string, acc git.Account, at time.Time) (git.Connection, error) {
	return m.update(id, func(c *git.Connection) {
		c.Status, c.LastError, c.LastVerifiedAt = st, msg, at
		if acc.TokenExpiresAt != nil {
			c.TokenExpiresAt = acc.TokenExpiresAt
		}
	})
}

func (m *memStore) DeleteConnection(_ context.Context, id uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.conns[id]; !ok {
		return git.ErrConnectionNotFound
	}
	if m.inUse[id] {
		return git.ErrConnectionInUse
	}
	delete(m.conns, id)
	return nil
}

// fakeProvider answers according to the token it was built with.
type fakeProvider struct {
	token git.Token
	world *world
}

type world struct {
	mu       sync.Mutex
	accounts map[git.Token]git.Account // valid tokens
	denied   map[git.Token]bool
	down     bool
	built    []git.Token
}

func (w *world) factory(kind git.ProviderKind, apiURL string, token git.Token) (Provider, error) {
	w.mu.Lock()
	w.built = append(w.built, token)
	w.mu.Unlock()
	return &fakeProvider{token: token, world: w}, nil
}

func (f *fakeProvider) check() (git.Account, error) {
	f.world.mu.Lock()
	defer f.world.mu.Unlock()
	switch {
	case f.world.down:
		return git.Account{}, git.ErrUnavailable
	case f.world.denied[f.token]:
		return git.Account{}, git.ErrAccessDenied
	}
	acc, ok := f.world.accounts[f.token]
	if !ok {
		return git.Account{}, git.ErrInvalidCredentials
	}
	return acc, nil
}

func (f *fakeProvider) Verify(context.Context) (git.Account, error) { return f.check() }
func (f *fakeProvider) ListRepositories(context.Context, git.PageRequest) (git.Page[git.Repository], error) {
	if _, err := f.check(); err != nil {
		return git.Page[git.Repository]{}, err
	}
	return git.Page[git.Repository]{Items: []git.Repository{{ExternalID: "1", FullName: "acme/api"}}, NextPage: 2}, nil
}
func (f *fakeProvider) GetRepository(context.Context, string) (git.Repository, error) {
	return git.Repository{}, nil
}
func (f *fakeProvider) ListBranches(_ context.Context, repoID string, _ git.PageRequest) (git.Page[git.Branch], error) {
	if _, err := f.check(); err != nil {
		return git.Page[git.Branch]{}, err
	}
	if repoID != "1" {
		return git.Page[git.Branch]{}, git.ErrNotFound
	}
	return git.Page[git.Branch]{Items: []git.Branch{{Name: "main"}}}, nil
}
func (f *fakeProvider) GetCommit(context.Context, string, string) (git.Commit, error) {
	return git.Commit{}, nil
}
func (f *fakeProvider) CloneCredentials() (string, git.Token) { return "x-access-token", f.token }

type fixture struct {
	svc   *Service
	store *memStore
	world *world
	keys  *encryption.Keyring
	clock *time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	key, _ := encryption.GenerateKey(nil)
	raw, _ := encryption.ParseKey(key)
	keys, err := encryption.NewKeyring(raw)
	if err != nil {
		t.Fatal(err)
	}
	expiry := t0.Add(90 * 24 * time.Hour)
	f := &fixture{
		store: newMemStore(),
		world: &world{
			accounts: map[git.Token]git.Account{
				"ghp_valid":   {ExternalID: "100", Login: "octocat", TokenExpiresAt: &expiry},
				"ghp_renewed": {ExternalID: "100", Login: "octocat"},
				"ghp_other":   {ExternalID: "200", Login: "someone"},
			},
			denied: map[git.Token]bool{"ghp_readonly": true},
		},
		keys:  keys,
		clock: &t0,
	}
	now := t0
	f.clock = &now
	f.svc = NewService(f.store, keys, f.world.factory, slog.New(slog.NewTextHandler(io.Discard, nil)),
		Options{Now: func() time.Time { return *f.clock }})
	return f
}

func (f *fixture) create(t *testing.T) git.Connection {
	t.Helper()
	c, err := f.svc.Create(context.Background(), admin, CreateInput{Provider: "github", Name: "GitHub perso", Token: "ghp_valid"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	return c
}

func kindOf(err error) apperror.Kind {
	if e, ok := apperror.As(err); ok {
		return e.Kind
	}
	return ""
}

func TestCreate(t *testing.T) {
	f := newFixture(t)
	c := f.create(t)

	if c.Provider != git.GitHub || c.APIURL != "https://api.github.com" || c.ExternalAccountID != "100" ||
		c.AccountLogin != "octocat" || c.Status != git.ConnectionActive || c.CreatedBy != admin.UserID || c.TokenExpiresAt == nil {
		t.Fatalf("connection = %+v", c)
	}

	enc := f.store.tokens[c.ID]
	if bytes.Contains(enc, []byte("ghp_valid")) {
		t.Fatal("the token must be stored encrypted")
	}
	plain, err := f.keys.Decrypt(enc, git.TokenContext(c.ID))
	if err != nil || string(plain) != "ghp_valid" {
		t.Fatalf("stored token = %q, %v", plain, err)
	}

	_, err = f.svc.Create(context.Background(), admin, CreateInput{Provider: "github", Name: "Doublon", Token: "ghp_renewed"})
	if kindOf(err) != apperror.KindConflict {
		t.Fatalf("same account twice = %v, want conflict", err)
	}
}

func TestCreateValidation(t *testing.T) {
	f := newFixture(t)
	cases := map[string]struct {
		in    CreateInput
		field string
	}{
		"provider":      {CreateInput{Provider: "svn", Name: "x", Token: "ghp_valid"}, "provider"},
		"name":          {CreateInput{Provider: "github", Name: " ", Token: "ghp_valid"}, "name"},
		"http api":      {CreateInput{Provider: "gitlab", Name: "x", APIURL: "http://gitlab.local/api/v4", Token: "ghp_valid"}, "api_url"},
		"empty token":   {CreateInput{Provider: "github", Name: "x", Token: ""}, "token"},
		"bad token":     {CreateInput{Provider: "github", Name: "x", Token: "ghp_revoked"}, "token"},
		"no read scope": {CreateInput{Provider: "github", Name: "x", Token: "ghp_readonly"}, "token"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := f.svc.Create(context.Background(), admin, c.in)
			e, ok := apperror.As(err)
			if !ok || e.Kind != apperror.KindValidation || e.Details[0].Field != c.field {
				t.Fatalf("error = %v, want validation on %s", err, c.field)
			}
		})
	}
	if len(f.store.conns) != 0 {
		t.Fatal("nothing may be stored")
	}
}

func TestCreateWhenProviderDown(t *testing.T) {
	f := newFixture(t)
	f.world.down = true
	_, err := f.svc.Create(context.Background(), admin, CreateInput{Provider: "gitlab", Name: "x", Token: "ghp_valid"})
	if e, ok := apperror.As(err); !ok || e.Kind != apperror.KindUnavailable || e.Message != "GitLab ne répond pas. Réessayez plus tard." {
		t.Fatalf("error = %v", err)
	}
}

func TestAuthorization(t *testing.T) {
	f := newFixture(t)
	c := f.create(t)
	ctx := context.Background()

	if _, err := f.svc.List(ctx, developer); err != nil {
		t.Fatalf("developers must list connections: %v", err)
	}
	if _, err := f.svc.ListRepositories(ctx, developer, c.ID, git.PageRequest{}); err != nil {
		t.Fatalf("developers must browse repositories: %v", err)
	}

	denied := map[string]func(authz.Principal) error{
		"create": func(p authz.Principal) error {
			_, err := f.svc.Create(ctx, p, CreateInput{Provider: "github", Name: "x", Token: "ghp_other"})
			return err
		},
		"rename": func(p authz.Principal) error { _, err := f.svc.Rename(ctx, p, c.ID, "y"); return err },
		"token":  func(p authz.Principal) error { _, err := f.svc.ReplaceToken(ctx, p, c.ID, "ghp_renewed"); return err },
		"verify": func(p authz.Principal) error { _, err := f.svc.Verify(ctx, p, c.ID); return err },
		"delete": func(p authz.Principal) error { return f.svc.Delete(ctx, p, c.ID) },
	}
	for name, call := range denied {
		if err := call(developer); kindOf(err) != apperror.KindForbidden {
			t.Errorf("developer %s = %v, want forbidden", name, err)
		}
	}
	for name, call := range map[string]func() error{
		"list":  func() error { _, err := f.svc.List(ctx, viewer); return err },
		"get":   func() error { _, err := f.svc.Get(ctx, viewer, c.ID); return err },
		"repos": func() error { _, err := f.svc.ListRepositories(ctx, viewer, c.ID, git.PageRequest{}); return err },
	} {
		if err := call(); kindOf(err) != apperror.KindForbidden {
			t.Errorf("viewer %s = %v, want forbidden", name, err)
		}
	}
}

func TestReplaceToken(t *testing.T) {
	f := newFixture(t)
	c := f.create(t)
	ctx := context.Background()

	_, err := f.svc.ReplaceToken(ctx, admin, c.ID, "ghp_other")
	if e, ok := apperror.As(err); !ok || e.Kind != apperror.KindValidation || e.Details[0].Field != "token" {
		t.Fatalf("token of another account = %v", err)
	}

	*f.clock = t0.Add(time.Hour)
	updated, err := f.svc.ReplaceToken(ctx, admin, c.ID, "ghp_renewed")
	if err != nil || updated.Status != git.ConnectionActive || !updated.LastVerifiedAt.Equal(t0.Add(time.Hour)) {
		t.Fatalf("ReplaceToken = %+v, %v", updated, err)
	}
	plain, _ := f.keys.Decrypt(f.store.tokens[c.ID], git.TokenContext(c.ID))
	if string(plain) != "ghp_renewed" {
		t.Fatalf("stored token = %q", plain)
	}

	if _, err := f.svc.ReplaceToken(ctx, admin, uuid.New(), "ghp_renewed"); kindOf(err) != apperror.KindNotFound {
		t.Fatalf("unknown connection = %v", err)
	}
}

func TestVerifyMarksRevokedTokens(t *testing.T) {
	f := newFixture(t)
	c := f.create(t)
	ctx := context.Background()

	delete(f.world.accounts, "ghp_valid") // revoked at the provider
	v, err := f.svc.Verify(ctx, admin, c.ID)
	if err != nil || v.Status != git.ConnectionInvalid || v.LastError == "" {
		t.Fatalf("Verify = %+v, %v", v, err)
	}

	// A provider outage says nothing about the token: status unchanged.
	f.world.accounts["ghp_valid"] = git.Account{ExternalID: "100", Login: "octocat"}
	if v, _ = f.svc.Verify(ctx, admin, c.ID); v.Status != git.ConnectionActive {
		t.Fatalf("restored token must be active again, got %s", v.Status)
	}
	f.world.down = true
	if _, err := f.svc.Verify(ctx, admin, c.ID); kindOf(err) != apperror.KindUnavailable {
		t.Fatalf("outage = %v", err)
	}
	if f.store.conns[c.ID].Status != git.ConnectionActive {
		t.Fatal("an outage must not invalidate the connection")
	}
}

func TestVerifyAll(t *testing.T) {
	f := newFixture(t)
	f.create(t)
	other, err := f.svc.Create(context.Background(), admin, CreateInput{Provider: "github", Name: "Autre", Token: "ghp_other"})
	if err != nil {
		t.Fatal(err)
	}
	delete(f.world.accounts, "ghp_other")

	invalid, err := f.svc.VerifyAll(context.Background())
	if err != nil || invalid != 1 || f.store.conns[other.ID].Status != git.ConnectionInvalid {
		t.Fatalf("VerifyAll = %d, %v", invalid, err)
	}
}

func TestBrowsing(t *testing.T) {
	f := newFixture(t)
	c := f.create(t)
	ctx := context.Background()

	repos, err := f.svc.ListRepositories(ctx, developer, c.ID, git.PageRequest{})
	if err != nil || len(repos.Items) != 1 || repos.NextPage != 2 {
		t.Fatalf("ListRepositories = %+v, %v", repos, err)
	}
	if got := f.world.built[len(f.world.built)-1]; got != "ghp_valid" {
		t.Fatal("the provider client must use the decrypted token")
	}
	branches, err := f.svc.ListBranches(ctx, developer, c.ID, "1", git.PageRequest{})
	if err != nil || branches.Items[0].Name != "main" {
		t.Fatalf("ListBranches = %+v, %v", branches, err)
	}
	if _, err := f.svc.ListBranches(ctx, developer, c.ID, "999", git.PageRequest{}); kindOf(err) != apperror.KindNotFound {
		t.Fatalf("unknown repository = %v", err)
	}
	if _, err := f.svc.ListRepositories(ctx, developer, uuid.New(), git.PageRequest{}); kindOf(err) != apperror.KindNotFound {
		t.Fatalf("unknown connection = %v", err)
	}

	// The provider rejects the token while browsing: the connection is flagged.
	delete(f.world.accounts, "ghp_valid")
	_, err = f.svc.ListRepositories(ctx, developer, c.ID, git.PageRequest{})
	if kindOf(err) != apperror.KindConflict || f.store.conns[c.ID].Status != git.ConnectionInvalid {
		t.Fatalf("rejected token = %v, status %s", err, f.store.conns[c.ID].Status)
	}
}

func TestTamperedTokenIsNotUsed(t *testing.T) {
	f := newFixture(t)
	a := f.create(t)
	b, _ := f.svc.Create(context.Background(), admin, CreateInput{Provider: "github", Name: "B", Token: "ghp_other"})

	// Someone with database write access copies a's token into b.
	f.store.tokens[b.ID] = f.store.tokens[a.ID]
	_, err := f.svc.ListRepositories(context.Background(), admin, b.ID, git.PageRequest{})
	if err == nil || !errors.Is(err, encryption.ErrDecrypt) {
		t.Fatalf("copied ciphertext must not decrypt: %v", err)
	}
}

func TestDelete(t *testing.T) {
	f := newFixture(t)
	c := f.create(t)
	ctx := context.Background()

	f.store.inUse[c.ID] = true
	if err := f.svc.Delete(ctx, admin, c.ID); kindOf(err) != apperror.KindConflict {
		t.Fatalf("delete in use = %v", err)
	}
	f.store.inUse[c.ID] = false
	if err := f.svc.Delete(ctx, admin, c.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Delete(ctx, admin, c.ID); kindOf(err) != apperror.KindNotFound {
		t.Fatalf("second delete = %v", err)
	}
}

func TestRateLimitedProvider(t *testing.T) {
	err := ProviderError(git.GitHub, git.ErrRateLimited)
	e, ok := apperror.As(err)
	if !ok || e.Kind != apperror.KindRateLimited || e.RetryAfter != time.Minute || !errors.Is(err, git.ErrRateLimited) {
		t.Fatalf("providerError = %v", err)
	}
}
