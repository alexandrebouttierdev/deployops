package auth

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/session"
	"deployops/internal/domain/user"
)

// memStore implements UserStore, SessionStore and AdminCreator in memory.
type memStore struct {
	mu       sync.Mutex
	users    map[uuid.UUID]user.User
	hashes   map[uuid.UUID]string
	sessions map[uuid.UUID]session.Session
	touches  int
	failNext error
}

func newMemStore() *memStore {
	return &memStore{users: map[uuid.UUID]user.User{}, hashes: map[uuid.UUID]string{}, sessions: map[uuid.UUID]session.Session{}}
}

func (m *memStore) fail() error {
	err := m.failNext
	m.failNext = nil
	return err
}

func (m *memStore) addUser(email string, role user.Role, hash string) user.User {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := user.User{ID: uuid.New(), Email: email, Role: role, Activated: hash != ""}
	m.users[u.ID] = u
	m.hashes[u.ID] = hash
	return u
}

func (m *memStore) FindCredentialsByEmail(_ context.Context, email string) (user.User, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.fail(); err != nil {
		return user.User{}, "", err
	}
	for id, u := range m.users {
		if strings.EqualFold(u.Email, email) {
			return u, m.hashes[id], nil
		}
	}
	return user.User{}, "", user.ErrNotFound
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

func (m *memStore) CreateSession(_ context.Context, s session.Session) (session.Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.fail(); err != nil {
		return session.Session{}, err
	}
	s.ID = uuid.New()
	m.sessions[s.ID] = s
	return s, nil
}

func (m *memStore) FindSessionByTokenHash(_ context.Context, hash []byte) (session.Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.fail(); err != nil {
		return session.Session{}, err
	}
	for _, s := range m.sessions {
		if bytes.Equal(s.TokenHash, hash) {
			return s, nil
		}
	}
	return session.Session{}, session.ErrNotFound
}

func (m *memStore) TouchSession(_ context.Context, id uuid.UUID, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[id]
	s.LastSeenAt = at
	m.sessions[id] = s
	m.touches++
	return nil
}

func (m *memStore) RevokeSession(_ context.Context, id uuid.UUID, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[id]
	if s.RevokedAt == nil {
		s.RevokedAt = &at
	}
	m.sessions[id] = s
	return nil
}

func (m *memStore) RevokeUserSessions(_ context.Context, userID uuid.UUID, at time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for id, s := range m.sessions {
		if s.UserID == userID && s.RevokedAt == nil {
			s.RevokedAt = &at
			m.sessions[id] = s
			n++
		}
	}
	return n, nil
}

func (m *memStore) PurgeSessions(_ context.Context, cutoff, idleCutoff time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for id, s := range m.sessions {
		if !s.ExpiresAt.After(cutoff) || (s.RevokedAt != nil && !s.RevokedAt.After(cutoff)) || !s.LastSeenAt.After(idleCutoff) {
			delete(m.sessions, id)
			n++
		}
	}
	return n, nil
}

func (m *memStore) CreateInitialAdministrator(_ context.Context, email, hash string) (user.User, error) {
	m.mu.Lock()
	for _, u := range m.users {
		if u.Role == user.RoleAdministrator {
			m.mu.Unlock()
			return user.User{}, user.ErrAdministratorExists
		}
		if u.Email == email {
			m.mu.Unlock()
			return user.User{}, user.ErrEmailTaken
		}
	}
	m.mu.Unlock()
	return m.addUser(email, user.RoleAdministrator, hash), nil
}

// fakeHasher "hashes" by prefixing, and counts verifications.
type fakeHasher struct {
	mu       sync.Mutex
	verifies int
	hashes   int
}

func (h *fakeHasher) Hash(_ context.Context, password string) (string, error) {
	h.mu.Lock()
	h.hashes++
	h.mu.Unlock()
	return "hashed:" + password, nil
}

func (h *fakeHasher) Verify(_ context.Context, password, encoded string) (bool, error) {
	h.mu.Lock()
	h.verifies++
	h.mu.Unlock()
	return encoded == "hashed:"+password, nil
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time          { return c.t }
func (c *clock) advance(d time.Duration) { c.t = c.t.Add(d) }

// denyLimiter refuses every key listed in deny.
type denyLimiter struct {
	deny map[string]bool
	seen []string
}

func (l *denyLimiter) Allow(key string) (bool, time.Duration) {
	l.seen = append(l.seen, key)
	if l.deny[key] {
		return false, 42 * time.Second
	}
	return true, 0
}

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
