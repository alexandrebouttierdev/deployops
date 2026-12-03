package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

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
	if row.PasswordHash == nil {
		return u, "", err
	}
	return u, *row.PasswordHash, err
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
			Email: email, PasswordHash: &passwordHash, Role: string(user.RoleAdministrator),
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
	return user.User{
		ID: row.ID, Email: row.Email, Role: role, Activated: row.PasswordHash != nil, DisabledAt: row.DisabledAt,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}, nil
}

func pgErrCode(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

// ListAccounts returns every account with the expiry of its pending link.
func (r *Users) ListAccounts(ctx context.Context) ([]user.Account, error) {
	rows, err := r.q.ListUsers(ctx)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	links, err := r.q.ListPendingPasswordTokens(ctx)
	if err != nil {
		return nil, fmt.Errorf("list pending links: %w", err)
	}
	expiry := make(map[uuid.UUID]time.Time, len(links))
	for _, l := range links {
		expiry[l.UserID] = l.ExpiresAt
	}
	out := make([]user.Account, 0, len(rows))
	for _, row := range rows {
		u, err := toUser(row)
		if err != nil {
			return nil, err
		}
		a := user.Account{User: u}
		if t, ok := expiry[u.ID]; ok {
			a.LinkExpiresAt = &t
		}
		out = append(out, a)
	}
	return out, nil
}

// CreateInvitedUser creates an account without password and its
// activation link, in one transaction.
func (r *Users) CreateInvitedUser(ctx context.Context, email string, role user.Role, tok user.PasswordToken) (user.User, error) {
	var created user.User
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		q := r.q.WithTx(tx)
		row, err := q.CreateInvitedUser(ctx, sqlcgen.CreateInvitedUserParams{Email: email, Role: string(role), At: tok.CreatedAt})
		if pgErrCode(err) == pgUniqueViolation {
			return user.ErrEmailTaken
		}
		if err != nil {
			return fmt.Errorf("insert user: %w", err)
		}
		if created, err = toUser(row); err != nil {
			return err
		}
		tok.UserID = created.ID
		return insertToken(ctx, q, tok)
	})
	if err != nil {
		return user.User{}, err
	}
	return created, nil
}

// ReplacePasswordToken drops the unused links of the token's user and
// stores tok.
func (r *Users) ReplacePasswordToken(ctx context.Context, tok user.PasswordToken) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		q := r.q.WithTx(tx)
		if err := q.DeleteUnusedPasswordTokens(ctx, tok.UserID); err != nil {
			return fmt.Errorf("delete unused links: %w", err)
		}
		return insertToken(ctx, q, tok)
	})
}

func insertToken(ctx context.Context, q *sqlcgen.Queries, tok user.PasswordToken) error {
	err := q.CreatePasswordToken(ctx, sqlcgen.CreatePasswordTokenParams{
		ID: tok.ID, UserID: tok.UserID, Purpose: string(tok.Purpose), TokenHash: tok.TokenHash,
		CreatedBy: nullUUID(tok.CreatedBy), CreatedAt: tok.CreatedAt, ExpiresAt: tok.ExpiresAt,
	})
	if err != nil {
		return fmt.Errorf("insert password link: %w", err)
	}
	return nil
}

// FindPasswordToken returns the link whose token hashes to hash.
func (r *Users) FindPasswordToken(ctx context.Context, hash []byte) (user.PasswordToken, error) {
	row, err := r.q.GetPasswordTokenByHash(ctx, hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return user.PasswordToken{}, user.ErrTokenNotFound
	}
	if err != nil {
		return user.PasswordToken{}, fmt.Errorf("get password link: %w", err)
	}
	return user.PasswordToken{
		ID: row.ID, UserID: row.UserID, Purpose: user.TokenPurpose(row.Purpose), TokenHash: row.TokenHash,
		CreatedBy: row.CreatedBy.UUID, CreatedAt: row.CreatedAt, ExpiresAt: row.ExpiresAt, UsedAt: row.UsedAt,
	}, nil
}

// UsePasswordToken marks the link used, sets the password of its user and
// revokes every session of that user, atomically. A link already used
// yields user.ErrTokenUsed.
func (r *Users) UsePasswordToken(ctx context.Context, tok user.PasswordToken, passwordHash string, at time.Time) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		q := r.q.WithTx(tx)
		n, err := q.UsePasswordToken(ctx, sqlcgen.UsePasswordTokenParams{ID: tok.ID, UsedAt: at})
		if err != nil {
			return fmt.Errorf("use password link: %w", err)
		}
		if n == 0 {
			return user.ErrTokenUsed
		}
		if err := q.SetUserPassword(ctx, sqlcgen.SetUserPasswordParams{ID: tok.UserID, PasswordHash: &passwordHash, At: at}); err != nil {
			return fmt.Errorf("set password: %w", err)
		}
		if _, err := q.RevokeOtherUserSessions(ctx, sqlcgen.RevokeOtherUserSessionsParams{UserID: tok.UserID, RevokedAt: at}); err != nil {
			return fmt.Errorf("revoke sessions: %w", err)
		}
		return nil
	})
}

// ChangePassword sets the password of a user and revokes every other
// session than keep.
func (r *Users) ChangePassword(ctx context.Context, userID uuid.UUID, passwordHash string, keep uuid.UUID, at time.Time) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		q := r.q.WithTx(tx)
		if err := q.SetUserPassword(ctx, sqlcgen.SetUserPasswordParams{ID: userID, PasswordHash: &passwordHash, At: at}); err != nil {
			return fmt.Errorf("set password: %w", err)
		}
		if _, err := q.RevokeOtherUserSessions(ctx, sqlcgen.RevokeOtherUserSessionsParams{
			UserID: userID, RevokedAt: at, Keep: nullUUID(keep),
		}); err != nil {
			return fmt.Errorf("revoke other sessions: %w", err)
		}
		return nil
	})
}

// UpdateAccess changes the role and disabled state of a user. Disabling
// revokes its sessions. A change that would leave no active administrator
// yields user.ErrLastAdministrator.
func (r *Users) UpdateAccess(ctx context.Context, id uuid.UUID, ch user.Access, at time.Time) (user.User, error) {
	var updated user.User
	err := r.guardAdministrators(ctx, id, func(q *sqlcgen.Queries, current user.User) (bool, error) {
		var disabledAt *time.Time
		switch {
		case ch.Disabled && current.DisabledAt != nil:
			disabledAt = current.DisabledAt
		case ch.Disabled:
			disabledAt = &at
		}
		next := current
		next.Role, next.DisabledAt = ch.Role, disabledAt
		row, err := q.UpdateUserAccess(ctx, sqlcgen.UpdateUserAccessParams{ID: id, Role: string(ch.Role), DisabledAt: disabledAt, At: at})
		if err != nil {
			return false, fmt.Errorf("update user: %w", err)
		}
		if updated, err = toUser(row); err != nil {
			return false, err
		}
		if ch.Disabled {
			if _, err := q.RevokeOtherUserSessions(ctx, sqlcgen.RevokeOtherUserSessionsParams{UserID: id, RevokedAt: at}); err != nil {
				return false, fmt.Errorf("revoke sessions: %w", err)
			}
		}
		return isActiveAdministrator(current) && !isActiveAdministrator(next), nil
	})
	if err != nil {
		return user.User{}, err
	}
	return updated, nil
}

// DeleteUser deletes an account; it refuses to delete the last active
// administrator.
func (r *Users) DeleteUser(ctx context.Context, id uuid.UUID) error {
	return r.guardAdministrators(ctx, id, func(q *sqlcgen.Queries, current user.User) (bool, error) {
		if _, err := q.DeleteUser(ctx, id); err != nil {
			return false, fmt.Errorf("delete user: %w", err)
		}
		return isActiveAdministrator(current), nil
	})
}

// guardAdministrators runs change on the locked user id. When change
// reports that the user stops being an active administrator, the
// transaction is rolled back unless another active administrator remains.
// The bootstrap advisory lock serializes these checks.
func (r *Users) guardAdministrators(ctx context.Context, id uuid.UUID, change func(*sqlcgen.Queries, user.User) (bool, error)) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		q := r.q.WithTx(tx)
		if err := q.LockAdministratorBootstrap(ctx); err != nil {
			return fmt.Errorf("lock administrators: %w", err)
		}
		row, err := q.GetUserByIDForUpdate(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return user.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("get user: %w", err)
		}
		current, err := toUser(row)
		if err != nil {
			return err
		}
		removesAdministrator, err := change(q, current)
		if err != nil || !removesAdministrator {
			return err
		}
		others, err := q.CountOtherActiveAdministrators(ctx, id)
		if err != nil {
			return fmt.Errorf("count administrators: %w", err)
		}
		if others == 0 {
			return user.ErrLastAdministrator
		}
		return nil
	})
}

func isActiveAdministrator(u user.User) bool {
	return u.Role == user.RoleAdministrator && u.CanSignIn()
}
