package auth

import (
	"context"
	"errors"
	"fmt"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/user"
)

// AdminCreator creates the first administrator atomically: it returns
// user.ErrAdministratorExists if one already exists and user.ErrEmailTaken
// if the email is used.
type AdminCreator interface {
	CreateInitialAdministrator(ctx context.Context, email, passwordHash string) (user.User, error)
}

// Bootstrapper creates the initial administrator account.
type Bootstrapper struct {
	store  AdminCreator
	hasher PasswordHasher
}

// NewBootstrapper assembles the use case.
func NewBootstrapper(store AdminCreator, hasher PasswordHasher) *Bootstrapper {
	return &Bootstrapper{store: store, hasher: hasher}
}

// CreateInitialAdmin validates the credentials and creates the first
// administrator. It refuses to run once an administrator exists.
func (b *Bootstrapper) CreateInitialAdmin(ctx context.Context, rawEmail, password string) (user.User, error) {
	email, err := user.NormalizeEmail(rawEmail)
	if err != nil {
		return user.User{}, err
	}
	if err := user.ValidateNewPassword(password); err != nil {
		return user.User{}, err
	}
	hash, err := b.hasher.Hash(ctx, password)
	if err != nil {
		return user.User{}, fmt.Errorf("hash password: %w", err)
	}

	u, err := b.store.CreateInitialAdministrator(ctx, email, hash)
	switch {
	case errors.Is(err, user.ErrAdministratorExists):
		return user.User{}, apperror.Wrap(apperror.KindConflict,
			"Un administrateur existe déjà : la création initiale n'est plus possible.", err)
	case errors.Is(err, user.ErrEmailTaken):
		return user.User{}, apperror.Wrap(apperror.KindConflict, "Cette adresse e-mail est déjà utilisée.", err)
	case err != nil:
		return user.User{}, fmt.Errorf("create administrator: %w", err)
	}
	return u, nil
}
