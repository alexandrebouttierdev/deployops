package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"deployops/internal/domain/user"
	"deployops/internal/repository/postgres/sqlcgen"
)

const pgUniqueViolation = "23505"

// Users persists user accounts.
type Users struct {
	pool *pgxpool.Pool
	q    *sqlcgen.Queries
}

// NewUsers returns the user repository.
func NewUsers(pool *pgxpool.Pool) *Users {
	return &Users{pool: pool, q: sqlcgen.New(pool)}
}

// FindCredentialsByEmail returns the user and its password hash.
func (r *Users) FindCredentialsByEmail(ctx context.Context, email string) (user.User, string, error) {
	row, err := r.q.GetUserByEmail(ctx, email)
	if errors.Is(err, pgx.ErrNoRows) {
		return user.User{}, "", user.ErrNotFound
	}
	if err != nil {
		return user.User{}, "", fmt.Errorf("get user by email: %w", err)
	}
	u, err := toUser(row)
	return u, row.PasswordHash, err
}

// FindUserByID returns the user identified by id.
func (r *Users) FindUserByID(ctx context.Context, id uuid.UUID) (user.User, error) {
	row, err := r.q.GetUserByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return user.User{}, user.ErrNotFound
	}
	if err != nil {
		return user.User{}, fmt.Errorf("get user by id: %w", err)
	}
	return toUser(row)
}

// CreateInitialAdministrator creates the first administrator. The check and
// the insert run in one transaction serialized by an advisory lock, so two
// concurrent calls cannot both succeed.
func (r *Users) CreateInitialAdministrator(ctx context.Context, email, passwordHash string) (user.User, error) {
	var created user.User
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		q := r.q.WithTx(tx)
		if err := q.LockAdministratorBootstrap(ctx); err != nil {
			return fmt.Errorf("lock bootstrap: %w", err)
		}
		exists, err := q.AdministratorExists(ctx)
		if err != nil {
			return fmt.Errorf("check administrators: %w", err)
		}
		if exists {
			return user.ErrAdministratorExists
		}
		row, err := q.CreateUser(ctx, sqlcgen.CreateUserParams{
			Email: email, PasswordHash: passwordHash, Role: string(user.RoleAdministrator),
		})
		if pgErrCode(err) == pgUniqueViolation {
			return user.ErrEmailTaken
		}
		if err != nil {
			return fmt.Errorf("insert administrator: %w", err)
		}
		created, err = toUser(row)
		return err
	})
	if err != nil {
		return user.User{}, err
	}
	return created, nil
}

func toUser(row sqlcgen.User) (user.User, error) {
	role := user.Role(row.Role)
	if !role.Valid() {
		return user.User{}, fmt.Errorf("user %s has unknown role %q", row.ID, row.Role)
	}
	return user.User{ID: row.ID, Email: row.Email, Role: role, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}, nil
}

func pgErrCode(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}
