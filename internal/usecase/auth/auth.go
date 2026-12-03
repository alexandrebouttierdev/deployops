// Package auth implements sign-in, session authentication, sign-out, session
// purge and the creation of the initial administrator (ADR-004).
package auth

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/session"
	"deployops/internal/domain/user"
)

// UserStore reads user accounts.
type UserStore interface {
	// FindCredentialsByEmail returns the user and its password hash, or
	// user.ErrNotFound. email is already normalized.
	FindCredentialsByEmail(ctx context.Context, email string) (user.User, string, error)
	// FindUserByID returns the user or user.ErrNotFound.
	FindUserByID(ctx context.Context, id uuid.UUID) (user.User, error)
}

// SessionStore persists sessions.
type SessionStore interface {
	CreateSession(ctx context.Context, s session.Session) (session.Session, error)
	// FindSessionByTokenHash returns the session, whatever its state, or
	// session.ErrNotFound.
	FindSessionByTokenHash(ctx context.Context, hash []byte) (session.Session, error)
	TouchSession(ctx context.Context, id uuid.UUID, at time.Time) error
	RevokeSession(ctx context.Context, id uuid.UUID, at time.Time) error
	RevokeUserSessions(ctx context.Context, userID uuid.UUID, at time.Time) (int64, error)
	// PurgeSessions deletes sessions expired or revoked before cutoff, or
	// not seen since idleCutoff.
	PurgeSessions(ctx context.Context, cutoff, idleCutoff time.Time) (int64, error)
}

// PasswordHasher hashes and verifies passwords.
type PasswordHasher interface {
	Hash(ctx context.Context, password string) (string, error)
	Verify(ctx context.Context, password, encoded string) (bool, error)
}

// Limiter is a keyed rate limiter.
type Limiter interface {
	Allow(key string) (ok bool, retryAfter time.Duration)
}

// PurgeRetention keeps ended sessions for a day, for diagnostics, before
// they are deleted.
const PurgeRetention = 24 * time.Hour

// Public error messages.
const (
	msgInvalidCredentials = "Adresse e-mail ou mot de passe incorrect."
	msgUnauthenticated    = "Authentification requise."
	msgRateLimited        = "Trop de tentatives de connexion. Réessayez dans quelques instants."
)

// ErrUnauthenticated is returned when a request carries no valid session.
var ErrUnauthenticated = apperror.New(apperror.KindUnauthorized, msgUnauthenticated)

// Options configures a Service.
type Options struct {
	Policy session.Policy
	// IPLimiter and EmailLimiter throttle sign-in attempts. Nil disables.
	IPLimiter    Limiter
	EmailLimiter Limiter
	// Now and Random default to time.Now and crypto/rand.Reader.
	Now    func() time.Time
	Random io.Reader
}

// Service is the authentication use case.
type Service struct {
	users    UserStore
	sessions SessionStore
	hasher   PasswordHasher
	logger   *slog.Logger
	opts     Options

	dummyOnce sync.Once
	dummyHash string
	dummyErr  error
}

// NewService assembles the use case.
func NewService(users UserStore, sessions SessionStore, hasher PasswordHasher, logger *slog.Logger, opts Options) *Service {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Random == nil {
		opts.Random = rand.Reader
	}
	return &Service{users: users, sessions: sessions, hasher: hasher, logger: logger, opts: opts}
}

func (s *Service) now() time.Time { return s.opts.Now().UTC() }

// LoginInput is a sign-in attempt.
type LoginInput struct {
	Email    string
	Password string
	// ClientIP identifies the caller for rate limiting; may be empty.
	ClientIP string
}

// LoginResult is an opened session.
type LoginResult struct {
	User      user.User
	Token     session.Token
	ExpiresAt time.Time
}

// Login checks credentials and opens a session. Unknown emails and wrong
// passwords produce the same error, in a comparable time.
func (s *Service) Login(ctx context.Context, in LoginInput) (LoginResult, error) {
	if err := s.throttle(in); err != nil {
		return LoginResult{}, err
	}
	if err := validateLoginInput(in); err != nil {
		return LoginResult{}, err
	}
	email, err := user.NormalizeEmail(in.Email)
	if err != nil {
		return LoginResult{}, err
	}

	u, hash, err := s.users.FindCredentialsByEmail(ctx, email)
	if err == nil && hash == "" {
		// Invited account never activated: same answer as an unknown email.
		err = user.ErrNotFound
	}
	switch {
	case errors.Is(err, user.ErrNotFound):
		if err := s.burnVerification(ctx, in.Password); err != nil {
			return LoginResult{}, err
		}
		s.logger.InfoContext(ctx, "login failed", "reason", "unknown_email", "client_ip", in.ClientIP)
		return LoginResult{}, apperror.New(apperror.KindUnauthorized, msgInvalidCredentials)
	case err != nil:
		return LoginResult{}, fmt.Errorf("find user: %w", err)
	}

	ok, err := s.hasher.Verify(ctx, in.Password, hash)
	if err != nil {
		return LoginResult{}, fmt.Errorf("verify password of user %s: %w", u.ID, err)
	}
	if !ok {
		s.logger.InfoContext(ctx, "login failed", "reason", "bad_password", "user_id", u.ID, "client_ip", in.ClientIP)
		return LoginResult{}, apperror.New(apperror.KindUnauthorized, msgInvalidCredentials)
	}
	if !u.CanSignIn() {
		// Checked after the password, with the same answer: only the owner
		// of the password learns nothing more than "refused".
		s.logger.InfoContext(ctx, "login failed", "reason", "disabled", "user_id", u.ID, "client_ip", in.ClientIP)
		return LoginResult{}, apperror.New(apperror.KindUnauthorized, msgInvalidCredentials)
	}

	token, err := session.NewToken(s.opts.Random)
	if err != nil {
		return LoginResult{}, err
	}
	created, err := s.sessions.CreateSession(ctx, s.opts.Policy.New(u.ID, token, s.now()))
	if err != nil {
		return LoginResult{}, fmt.Errorf("create session: %w", err)
	}
	s.logger.InfoContext(ctx, "login succeeded", "user_id", u.ID, "session_id", created.ID, "client_ip", in.ClientIP)
	return LoginResult{User: u, Token: token, ExpiresAt: created.ExpiresAt}, nil
}

func (s *Service) throttle(in LoginInput) error {
	check := func(l Limiter, key string) error {
		if l == nil || key == "" {
			return nil
		}
		if ok, retry := l.Allow(key); !ok {
			return apperror.RateLimited(msgRateLimited, retry)
		}
		return nil
	}
	if err := check(s.opts.IPLimiter, in.ClientIP); err != nil {
		return err
	}
	return check(s.opts.EmailLimiter, strings.ToLower(strings.TrimSpace(in.Email)))
}

func validateLoginInput(in LoginInput) error {
	var details []apperror.Detail
	if strings.TrimSpace(in.Email) == "" {
		details = append(details, apperror.Detail{Field: "email", Message: "L'adresse e-mail est obligatoire."})
	}
	switch {
	case in.Password == "":
		details = append(details, apperror.Detail{Field: "password", Message: "Le mot de passe est obligatoire."})
	case len(in.Password) > user.MaxPasswordBytes:
		details = append(details, apperror.Detail{Field: "password", Message: "Le mot de passe est trop long."})
	}
	if len(details) > 0 {
		return apperror.New(apperror.KindValidation, "La requête est invalide.", details...)
	}
	return nil
}

// Warm computes the dummy hash used for unknown emails ahead of the first
// sign-in, so that even the first failed attempt has the usual duration.
func (s *Service) Warm(ctx context.Context) error {
	s.prepareDummy(ctx)
	return s.dummyErr
}

func (s *Service) prepareDummy(ctx context.Context) {
	s.dummyOnce.Do(func() {
		var seed [16]byte
		if _, err := io.ReadFull(s.opts.Random, seed[:]); err != nil {
			s.dummyErr = fmt.Errorf("seed dummy hash: %w", err)
			return
		}
		s.dummyHash, s.dummyErr = s.hasher.Hash(ctx, fmt.Sprintf("%x", seed))
	})
}

// burnVerification spends the time of a real verification so that response
// times do not reveal whether an account exists.
func (s *Service) burnVerification(ctx context.Context, password string) error {
	s.prepareDummy(ctx)
	if s.dummyErr != nil {
		return fmt.Errorf("dummy hash: %w", s.dummyErr)
	}
	if _, err := s.hasher.Verify(ctx, password, s.dummyHash); err != nil {
		return fmt.Errorf("dummy verification: %w", err)
	}
	return nil
}

// Identity is the authenticated user of a request and its session.
type Identity struct {
	User    user.User
	Session session.Session
}

// Authenticate resolves the session token of a request. Any invalid,
// expired, idle or revoked session yields ErrUnauthenticated.
func (s *Service) Authenticate(ctx context.Context, rawToken string) (Identity, error) {
	token, ok := session.ParseToken(rawToken)
	if !ok {
		return Identity{}, ErrUnauthenticated
	}
	sess, err := s.sessions.FindSessionByTokenHash(ctx, token.Hash())
	switch {
	case errors.Is(err, session.ErrNotFound):
		return Identity{}, ErrUnauthenticated
	case err != nil:
		return Identity{}, fmt.Errorf("find session: %w", err)
	}

	now := s.now()
	if !s.opts.Policy.Active(sess, now) {
		return Identity{}, ErrUnauthenticated
	}
	u, err := s.users.FindUserByID(ctx, sess.UserID)
	switch {
	case errors.Is(err, user.ErrNotFound), err == nil && !u.CanSignIn():
		return Identity{}, ErrUnauthenticated
	case err != nil:
		return Identity{}, fmt.Errorf("find session user: %w", err)
	}

	if session.NeedsTouch(sess, now) {
		if err := s.sessions.TouchSession(ctx, sess.ID, now); err != nil {
			return Identity{}, fmt.Errorf("touch session: %w", err)
		}
		sess.LastSeenAt = now
	}
	return Identity{User: u, Session: sess}, nil
}

// Logout revokes the session identified by rawToken. It succeeds when the
// token is unknown or already revoked, so that it can always clear a cookie.
func (s *Service) Logout(ctx context.Context, rawToken string) error {
	token, ok := session.ParseToken(rawToken)
	if !ok {
		return nil
	}
	sess, err := s.sessions.FindSessionByTokenHash(ctx, token.Hash())
	switch {
	case errors.Is(err, session.ErrNotFound):
		return nil
	case err != nil:
		return fmt.Errorf("find session: %w", err)
	}
	if sess.RevokedAt != nil {
		return nil
	}
	if err := s.sessions.RevokeSession(ctx, sess.ID, s.now()); err != nil {
		return fmt.Errorf("revoke session: %w", err)
	}
	s.logger.InfoContext(ctx, "logout", "user_id", sess.UserID, "session_id", sess.ID)
	return nil
}

// RevokeUserSessions ends every session of a user, for instance after a
// password change.
func (s *Service) RevokeUserSessions(ctx context.Context, userID uuid.UUID) (int64, error) {
	n, err := s.sessions.RevokeUserSessions(ctx, userID, s.now())
	if err != nil {
		return 0, fmt.Errorf("revoke sessions of user %s: %w", userID, err)
	}
	return n, nil
}

// PurgeSessions deletes sessions that ended more than PurgeRetention ago.
func (s *Service) PurgeSessions(ctx context.Context) (int64, error) {
	now := s.now()
	cutoff := now.Add(-PurgeRetention)
	idleCutoff := cutoff.Add(-s.opts.Policy.IdleTimeout)
	n, err := s.sessions.PurgeSessions(ctx, cutoff, idleCutoff)
	if err != nil {
		return 0, fmt.Errorf("purge sessions: %w", err)
	}
	return n, nil
}
