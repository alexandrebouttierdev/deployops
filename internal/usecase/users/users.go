// Package users implements account management by administrators and the
// password operations of every user (specification §9, ADR-015): invitation
// with a single-use activation link, reset link, role change, disabling,
// deletion and password change.
package users

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/authz"
	"deployops/internal/domain/session"
	"deployops/internal/domain/user"
)

// Store persists accounts and password links.
type Store interface {
	ListAccounts(ctx context.Context) ([]user.Account, error)
	FindUserByID(ctx context.Context, id uuid.UUID) (user.User, error)
	// FindCredentialsByEmail returns the user and its password hash ("" when
	// never activated), or user.ErrNotFound.
	FindCredentialsByEmail(ctx context.Context, email string) (user.User, string, error)
	// CreateInvitedUser creates a passwordless account and its activation
	// link; user.ErrEmailTaken if the email is used.
	CreateInvitedUser(ctx context.Context, email string, role user.Role, tok user.PasswordToken) (user.User, error)
	// ReplacePasswordToken drops the unused links of tok.UserID, stores tok.
	ReplacePasswordToken(ctx context.Context, tok user.PasswordToken) error
	// FindPasswordToken returns the link or user.ErrTokenNotFound.
	FindPasswordToken(ctx context.Context, hash []byte) (user.PasswordToken, error)
	// UsePasswordToken consumes the link, sets the password and revokes every
	// session of the user; user.ErrTokenUsed if consumed or expired meanwhile.
	UsePasswordToken(ctx context.Context, tok user.PasswordToken, passwordHash string, at time.Time) error
	// ChangePassword sets the password and revokes every session but keep.
	ChangePassword(ctx context.Context, userID uuid.UUID, passwordHash string, keep uuid.UUID, at time.Time) error
	// UpdateAccess sets role and disabled state (disabling revokes the
	// sessions); user.ErrLastAdministrator, user.ErrNotFound.
	UpdateAccess(ctx context.Context, id uuid.UUID, a user.Access, at time.Time) (user.User, error)
	// DeleteUser deletes the account; user.ErrLastAdministrator,
	// user.ErrNotFound.
	DeleteUser(ctx context.Context, id uuid.UUID) error
}

// PasswordHasher hashes and verifies passwords (Argon2id, ADR-004).
type PasswordHasher interface {
	Hash(ctx context.Context, password string) (string, error)
	Verify(ctx context.Context, password, encoded string) (bool, error)
}

// Limiter is a keyed rate limiter.
type Limiter interface {
	Allow(key string) (ok bool, retryAfter time.Duration)
}

// DefaultLinkTTL is how long an activation or reset link stays valid.
const DefaultLinkTTL = 72 * time.Hour

// LinkPath is the page of the interface that consumes a link; the token
// travels in the URL fragment, never sent to the server by the browser.
const LinkPath = "/set-password"

// Options configures a Service.
type Options struct {
	// PublicURL is the address of the console, used to build links.
	PublicURL string
	// LinkTTL defaults to DefaultLinkTTL.
	LinkTTL time.Duration
	// Limiter throttles the public link endpoints (per client IP) and
	// password changes (per user). Nil disables.
	Limiter Limiter
	// Now and Random default to time.Now and crypto/rand.Reader.
	Now    func() time.Time
	Random io.Reader
}

// Service is the user management use case.
type Service struct {
	store  Store
	hasher PasswordHasher
	logger *slog.Logger
	opts   Options
}

// NewService assembles the use case.
func NewService(store Store, hasher PasswordHasher, logger *slog.Logger, opts Options) *Service {
	if opts.LinkTTL <= 0 {
		opts.LinkTTL = DefaultLinkTTL
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Random == nil {
		opts.Random = rand.Reader
	}
	opts.PublicURL = strings.TrimRight(opts.PublicURL, "/")
	return &Service{store: store, hasher: hasher, logger: logger, opts: opts}
}

func (s *Service) now() time.Time { return s.opts.Now().UTC() }

// Public messages.
const (
	msgInvalidLink  = "Ce lien est invalide, déjà utilisé ou expiré. Demandez-en un nouveau à un administrateur."
	msgRateLimited  = "Trop de tentatives. Réessayez dans quelques instants."
	msgSelf         = "Vous ne pouvez ni changer votre propre rôle, ni désactiver ou supprimer votre compte."
	msgLastAdmin    = "Il doit rester au moins un administrateur actif."
	msgNotFound     = "Utilisateur introuvable."
	msgEmailTaken   = "Cette adresse e-mail est déjà utilisée."
	msgDisabled     = "Le compte est désactivé : réactivez-le avant de créer un lien."
	msgWrongCurrent = "Le mot de passe actuel est incorrect."
)

// Link is a password link shown once to the administrator.
type Link struct {
	User      user.User
	Purpose   user.TokenPurpose
	URL       string
	ExpiresAt time.Time
}

// List returns every account.
func (s *Service) List(ctx context.Context, p authz.Principal) ([]user.Account, error) {
	if err := authz.Require(p, authz.UsersManage); err != nil {
		return nil, err
	}
	return s.store.ListAccounts(ctx)
}

// InviteInput describes a new account.
type InviteInput struct {
	Email string
	Role  string
}

// Invite creates an account without password and returns its activation
// link. The administrator passes the link to the person out of band.
func (s *Service) Invite(ctx context.Context, p authz.Principal, in InviteInput) (Link, error) {
	if err := authz.Require(p, authz.UsersManage); err != nil {
		return Link{}, err
	}
	email, err := user.NormalizeEmail(in.Email)
	if err != nil {
		return Link{}, err
	}
	role, err := user.ParseRole(in.Role)
	if err != nil {
		return Link{}, err
	}
	tok, raw, err := s.newToken(uuid.Nil, user.PurposeActivation, p.UserID)
	if err != nil {
		return Link{}, err
	}
	u, err := s.store.CreateInvitedUser(ctx, email, role, tok)
	switch {
	case errors.Is(err, user.ErrEmailTaken):
		return Link{}, apperror.Wrap(apperror.KindConflict, msgEmailTaken, err)
	case err != nil:
		return Link{}, fmt.Errorf("create invited user: %w", err)
	}
	s.logger.InfoContext(ctx, "user invited", "user_id", u.ID, "role", role, "by", p.UserID)
	return s.link(u, tok, raw), nil
}

// IssueLink replaces the pending links of a user with a new one: an
// activation link if the account was never activated, a reset link
// otherwise. The current password keeps working until the link is used.
func (s *Service) IssueLink(ctx context.Context, p authz.Principal, id uuid.UUID) (Link, error) {
	if err := authz.Require(p, authz.UsersManage); err != nil {
		return Link{}, err
	}
	u, err := s.find(ctx, id)
	if err != nil {
		return Link{}, err
	}
	if u.DisabledAt != nil {
		return Link{}, apperror.New(apperror.KindConflict, msgDisabled)
	}
	purpose := user.PurposeReset
	if !u.Activated {
		purpose = user.PurposeActivation
	}
	tok, raw, err := s.newToken(u.ID, purpose, p.UserID)
	if err != nil {
		return Link{}, err
	}
	if err := s.store.ReplacePasswordToken(ctx, tok); err != nil {
		return Link{}, fmt.Errorf("store password link: %w", err)
	}
	s.logger.InfoContext(ctx, "password link issued", "user_id", u.ID, "purpose", purpose, "by", p.UserID)
	return s.link(u, tok, raw), nil
}

// AccessInput changes the role and/or the disabled state; nil keeps.
type AccessInput struct {
	Role     *string
	Disabled *bool
}

// UpdateAccess changes the role or disabled state of another account.
func (s *Service) UpdateAccess(ctx context.Context, p authz.Principal, id uuid.UUID, in AccessInput) (user.User, error) {
	if err := authz.Require(p, authz.UsersManage); err != nil {
		return user.User{}, err
	}
	current, err := s.find(ctx, id)
	if err != nil {
		return user.User{}, err
	}
	next := user.Access{Role: current.Role, Disabled: current.DisabledAt != nil}
	if in.Role != nil {
		if next.Role, err = user.ParseRole(*in.Role); err != nil {
			return user.User{}, err
		}
	}
	if in.Disabled != nil {
		next.Disabled = *in.Disabled
	}
	if id == p.UserID && (next.Role != current.Role || next.Disabled) {
		return user.User{}, apperror.New(apperror.KindConflict, msgSelf)
	}
	u, err := s.store.UpdateAccess(ctx, id, next, s.now())
	if err != nil {
		return user.User{}, s.storeError(err)
	}
	s.logger.InfoContext(ctx, "user access updated", "user_id", id, "role", u.Role, "disabled", u.DisabledAt != nil, "by", p.UserID)
	return u, nil
}

// Delete deletes another account. Its past actions stay in the audit log
// with its email.
func (s *Service) Delete(ctx context.Context, p authz.Principal, id uuid.UUID) error {
	if err := authz.Require(p, authz.UsersManage); err != nil {
		return err
	}
	if id == p.UserID {
		return apperror.New(apperror.KindConflict, msgSelf)
	}
	if err := s.store.DeleteUser(ctx, id); err != nil {
		return s.storeError(err)
	}
	s.logger.InfoContext(ctx, "user deleted", "user_id", id, "by", p.UserID)
	return nil
}

// LinkInfo describes a usable link to the person who opened it.
type LinkInfo struct {
	Email     string
	Purpose   user.TokenPurpose
	ExpiresAt time.Time
}

// InspectLink checks a link before the person chooses a password. Every
// unusable link gets the same answer.
func (s *Service) InspectLink(ctx context.Context, rawToken, clientIP string) (LinkInfo, error) {
	if err := s.throttle("ip:" + clientIP); err != nil {
		return LinkInfo{}, err
	}
	tok, u, err := s.usableLink(ctx, rawToken)
	if err != nil {
		return LinkInfo{}, err
	}
	return LinkInfo{Email: u.Email, Purpose: tok.Purpose, ExpiresAt: tok.ExpiresAt}, nil
}

// SetPasswordInput uses a link.
type SetPasswordInput struct {
	Token    string
	Password string
	ClientIP string
}

// SetPassword sets the password chosen with a link, consumes the link and
// ends every session of the account, which it returns.
func (s *Service) SetPassword(ctx context.Context, in SetPasswordInput) (user.User, error) {
	if err := s.throttle("ip:" + in.ClientIP); err != nil {
		return user.User{}, err
	}
	tok, u, err := s.usableLink(ctx, in.Token)
	if err != nil {
		return user.User{}, err
	}
	if err := user.ValidateNewPassword(in.Password); err != nil {
		return user.User{}, err
	}
	hash, err := s.hasher.Hash(ctx, in.Password)
	if err != nil {
		return user.User{}, fmt.Errorf("hash password: %w", err)
	}
	err = s.store.UsePasswordToken(ctx, tok, hash, s.now())
	switch {
	case errors.Is(err, user.ErrTokenUsed):
		return user.User{}, apperror.Wrap(apperror.KindNotFound, msgInvalidLink, err)
	case err != nil:
		return user.User{}, fmt.Errorf("use password link: %w", err)
	}
	s.logger.InfoContext(ctx, "password set with link", "user_id", u.ID, "purpose", tok.Purpose)
	u.Activated = true
	return u, nil
}

// ChangePasswordInput is a password change by the signed-in user.
type ChangePasswordInput struct {
	Current string
	New     string
	// SessionID is the session kept open; every other one is revoked.
	SessionID uuid.UUID
}

// ChangePassword replaces the password of the signed-in user after
// checking the current one.
func (s *Service) ChangePassword(ctx context.Context, p authz.Principal, in ChangePasswordInput) error {
	if p.UserID == uuid.Nil {
		return apperror.New(apperror.KindUnauthorized, "Authentification requise.")
	}
	if err := s.throttle("user:" + p.UserID.String()); err != nil {
		return err
	}
	if in.Current == "" || len(in.Current) > user.MaxPasswordBytes {
		return wrongCurrent()
	}
	if err := user.ValidateNewPassword(in.New); err != nil {
		return err
	}
	u, err := s.find(ctx, p.UserID)
	if err != nil {
		return err
	}
	_, hash, err := s.store.FindCredentialsByEmail(ctx, u.Email)
	if err != nil {
		return fmt.Errorf("find credentials: %w", err)
	}
	ok, err := s.hasher.Verify(ctx, in.Current, hash)
	if err != nil {
		return fmt.Errorf("verify current password: %w", err)
	}
	if !ok {
		s.logger.InfoContext(ctx, "password change refused", "user_id", u.ID, "reason", "bad_current_password")
		return wrongCurrent()
	}
	newHash, err := s.hasher.Hash(ctx, in.New)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	if err := s.store.ChangePassword(ctx, u.ID, newHash, in.SessionID, s.now()); err != nil {
		return fmt.Errorf("change password: %w", err)
	}
	s.logger.InfoContext(ctx, "password changed", "user_id", u.ID)
	return nil
}

func wrongCurrent() error {
	return apperror.New(apperror.KindValidation, msgWrongCurrent,
		apperror.Detail{Field: "current_password", Message: msgWrongCurrent})
}

// usableLink resolves a raw token into a link that may still set the
// password of an enabled account.
func (s *Service) usableLink(ctx context.Context, rawToken string) (user.PasswordToken, user.User, error) {
	invalid := apperror.New(apperror.KindNotFound, msgInvalidLink)
	token, ok := session.ParseToken(rawToken)
	if !ok {
		return user.PasswordToken{}, user.User{}, invalid
	}
	tok, err := s.store.FindPasswordToken(ctx, token.Hash())
	switch {
	case errors.Is(err, user.ErrTokenNotFound):
		return user.PasswordToken{}, user.User{}, invalid
	case err != nil:
		return user.PasswordToken{}, user.User{}, fmt.Errorf("find password link: %w", err)
	}
	if !tok.Usable(s.now()) {
		return user.PasswordToken{}, user.User{}, invalid
	}
	u, err := s.store.FindUserByID(ctx, tok.UserID)
	switch {
	case errors.Is(err, user.ErrNotFound):
		return user.PasswordToken{}, user.User{}, invalid
	case err != nil:
		return user.PasswordToken{}, user.User{}, fmt.Errorf("find link user: %w", err)
	}
	if u.DisabledAt != nil {
		return user.PasswordToken{}, user.User{}, invalid
	}
	return tok, u, nil
}

func (s *Service) newToken(userID uuid.UUID, purpose user.TokenPurpose, by uuid.UUID) (user.PasswordToken, session.Token, error) {
	raw, err := session.NewToken(s.opts.Random)
	if err != nil {
		return user.PasswordToken{}, "", err
	}
	id, err := uuid.NewRandomFromReader(s.opts.Random)
	if err != nil {
		return user.PasswordToken{}, "", fmt.Errorf("token id: %w", err)
	}
	now := s.now()
	return user.PasswordToken{
		ID: id, UserID: userID, Purpose: purpose, TokenHash: raw.Hash(), CreatedBy: by,
		CreatedAt: now, ExpiresAt: now.Add(s.opts.LinkTTL),
	}, raw, nil
}

func (s *Service) link(u user.User, tok user.PasswordToken, raw session.Token) Link {
	return Link{User: u, Purpose: tok.Purpose, URL: s.opts.PublicURL + LinkPath + "#" + raw.Reveal(), ExpiresAt: tok.ExpiresAt}
}

func (s *Service) find(ctx context.Context, id uuid.UUID) (user.User, error) {
	u, err := s.store.FindUserByID(ctx, id)
	if err != nil {
		return user.User{}, s.storeError(err)
	}
	return u, nil
}

func (s *Service) storeError(err error) error {
	switch {
	case errors.Is(err, user.ErrNotFound):
		return apperror.Wrap(apperror.KindNotFound, msgNotFound, err)
	case errors.Is(err, user.ErrLastAdministrator):
		return apperror.Wrap(apperror.KindConflict, msgLastAdmin, err)
	}
	return err
}

func (s *Service) throttle(key string) error {
	if s.opts.Limiter == nil {
		return nil
	}
	if ok, retry := s.opts.Limiter.Allow(key); !ok {
		return apperror.RateLimited(msgRateLimited, retry)
	}
	return nil
}
