// Package gitconn manages Git connections and browses the repositories and
// branches they give access to (ADR-006). Tokens are encrypted at rest
// (ADR-005) and never leave this package in clear, except towards the
// provider client.
package gitconn

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"deployops/internal/domain/apperror"
	"deployops/internal/domain/authz"
	"deployops/internal/domain/git"
)

// Store persists connections.
type Store interface {
	CreateConnection(ctx context.Context, c git.Connection, encryptedToken []byte) (git.Connection, error)
	ListConnections(ctx context.Context) ([]git.Connection, error)
	GetConnection(ctx context.Context, id uuid.UUID) (git.Connection, error)
	GetConnectionWithToken(ctx context.Context, id uuid.UUID) (git.Connection, []byte, error)
	RenameConnection(ctx context.Context, id uuid.UUID, name string, at time.Time) (git.Connection, error)
	ReplaceToken(ctx context.Context, id uuid.UUID, encryptedToken []byte, acc git.Account, at time.Time) (git.Connection, error)
	RecordVerification(ctx context.Context, id uuid.UUID, status git.ConnectionStatus, lastError string, acc git.Account, at time.Time) (git.Connection, error)
	DeleteConnection(ctx context.Context, id uuid.UUID) error
}

// Cipher encrypts secrets at rest, bound to a context.
type Cipher interface {
	Encrypt(plaintext []byte, context string) ([]byte, error)
	Decrypt(ciphertext []byte, context string) ([]byte, error)
}

// Provider is a client of one Git hosting account.
type Provider interface {
	Verify(ctx context.Context) (git.Account, error)
	ListRepositories(ctx context.Context, p git.PageRequest) (git.Page[git.Repository], error)
	GetRepository(ctx context.Context, id string) (git.Repository, error)
	ListBranches(ctx context.Context, repoID string, p git.PageRequest) (git.Page[git.Branch], error)
	GetCommit(ctx context.Context, repoID, ref string) (git.Commit, error)
}

// ProviderFactory builds a provider client.
type ProviderFactory func(kind git.ProviderKind, apiURL string, token git.Token) (Provider, error)

// Options configures the service.
type Options struct {
	// AllowInsecureHTTP accepts http:// API URLs (tests, lab setups).
	AllowInsecureHTTP bool
	Now               func() time.Time
}

// Service is the Git connection use case.
type Service struct {
	store    Store
	cipher   Cipher
	provider ProviderFactory
	logger   *slog.Logger
	opts     Options
}

// NewService assembles the use case.
func NewService(store Store, cipher Cipher, provider ProviderFactory, logger *slog.Logger, opts Options) *Service {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Service{store: store, cipher: cipher, provider: provider, logger: logger, opts: opts}
}

func (s *Service) now() time.Time { return s.opts.Now().UTC() }

// TokenContext is the encryption context of a connection token.
func TokenContext(id uuid.UUID) string { return "git_connection:" + id.String() + ":token" }

var errConnectionNotFound = apperror.New(apperror.KindNotFound, "Connexion Git introuvable.")

// CreateInput describes a new connection.
type CreateInput struct {
	Provider string
	Name     string
	APIURL   string
	Token    string
}

// Create verifies the token with the provider, then stores the connection
// with its token encrypted.
func (s *Service) Create(ctx context.Context, p authz.Principal, in CreateInput) (git.Connection, error) {
	if err := authz.Require(p, authz.GitConnectionsManage); err != nil {
		return git.Connection{}, err
	}
	kind, err := git.ParseProviderKind(in.Provider)
	if err != nil {
		return git.Connection{}, err
	}
	name, err := git.ValidateName(in.Name)
	if err != nil {
		return git.Connection{}, err
	}
	apiURL, err := git.NormalizeAPIURL(in.APIURL, kind, s.opts.AllowInsecureHTTP)
	if err != nil {
		return git.Connection{}, err
	}
	token, err := git.ParseToken(in.Token)
	if err != nil {
		return git.Connection{}, err
	}

	acc, err := s.verifyNewToken(ctx, kind, apiURL, token)
	if err != nil {
		return git.Connection{}, err
	}

	now := s.now()
	c := git.Connection{
		ID: uuid.New(), Provider: kind, Name: name, APIURL: apiURL,
		ExternalAccountID: acc.ExternalID, AccountLogin: acc.Login, TokenExpiresAt: acc.TokenExpiresAt,
		Status: git.ConnectionActive, LastVerifiedAt: now, CreatedBy: p.UserID,
	}
	enc, err := s.cipher.Encrypt([]byte(token.Reveal()), TokenContext(c.ID))
	if err != nil {
		return git.Connection{}, fmt.Errorf("encrypt token: %w", err)
	}
	created, err := s.store.CreateConnection(ctx, c, enc)
	if errors.Is(err, git.ErrConnectionExists) {
		return git.Connection{}, apperror.Wrap(apperror.KindConflict,
			"Ce compte est déjà connecté. Renouvelez le token de la connexion existante.", err)
	}
	if err != nil {
		return git.Connection{}, err
	}
	s.logger.InfoContext(ctx, "git connection created", "connection_id", created.ID, "provider", kind, "account", acc.Login, "user_id", p.UserID)
	return created, nil
}

// verifyNewToken checks a token typed by a user; provider refusals become
// validation errors on the token field.
func (s *Service) verifyNewToken(ctx context.Context, kind git.ProviderKind, apiURL string, token git.Token) (git.Account, error) {
	client, err := s.provider(kind, apiURL, token)
	if err != nil {
		return git.Account{}, fmt.Errorf("build provider client: %w", err)
	}
	acc, err := client.Verify(ctx)
	switch {
	case errors.Is(err, git.ErrInvalidCredentials), errors.Is(err, git.ErrAccessDenied):
		return git.Account{}, apperror.New(apperror.KindValidation, "Le token a été refusé.",
			apperror.Detail{Field: "token", Message: "Le fournisseur a refusé ce token : vérifiez qu'il est valide et qu'il a les droits de lecture des dépôts."})
	case err != nil:
		return git.Account{}, ProviderError(kind, err)
	}
	return acc, nil
}

// List returns every connection.
func (s *Service) List(ctx context.Context, p authz.Principal) ([]git.Connection, error) {
	if err := authz.Require(p, authz.GitConnectionsRead); err != nil {
		return nil, err
	}
	return s.store.ListConnections(ctx)
}

// Get returns one connection.
func (s *Service) Get(ctx context.Context, p authz.Principal, id uuid.UUID) (git.Connection, error) {
	if err := authz.Require(p, authz.GitConnectionsRead); err != nil {
		return git.Connection{}, err
	}
	c, err := s.store.GetConnection(ctx, id)
	if errors.Is(err, git.ErrConnectionNotFound) {
		return git.Connection{}, errConnectionNotFound
	}
	return c, err
}

// Rename changes the display name of a connection.
func (s *Service) Rename(ctx context.Context, p authz.Principal, id uuid.UUID, rawName string) (git.Connection, error) {
	if err := authz.Require(p, authz.GitConnectionsManage); err != nil {
		return git.Connection{}, err
	}
	name, err := git.ValidateName(rawName)
	if err != nil {
		return git.Connection{}, err
	}
	c, err := s.store.RenameConnection(ctx, id, name, s.now())
	if errors.Is(err, git.ErrConnectionNotFound) {
		return git.Connection{}, errConnectionNotFound
	}
	return c, err
}

// ReplaceToken renews the token of a connection. The new token must belong
// to the same account, otherwise linked repositories would break.
func (s *Service) ReplaceToken(ctx context.Context, p authz.Principal, id uuid.UUID, rawToken string) (git.Connection, error) {
	if err := authz.Require(p, authz.GitConnectionsManage); err != nil {
		return git.Connection{}, err
	}
	token, err := git.ParseToken(rawToken)
	if err != nil {
		return git.Connection{}, err
	}
	c, err := s.store.GetConnection(ctx, id)
	if errors.Is(err, git.ErrConnectionNotFound) {
		return git.Connection{}, errConnectionNotFound
	}
	if err != nil {
		return git.Connection{}, err
	}
	acc, err := s.verifyNewToken(ctx, c.Provider, c.APIURL, token)
	if err != nil {
		return git.Connection{}, err
	}
	if acc.ExternalID != c.ExternalAccountID {
		return git.Connection{}, apperror.New(apperror.KindValidation, "Le token appartient à un autre compte.",
			apperror.Detail{Field: "token", Message: fmt.Sprintf("Le token doit appartenir au compte %s.", c.AccountLogin)})
	}
	enc, err := s.cipher.Encrypt([]byte(token.Reveal()), TokenContext(id))
	if err != nil {
		return git.Connection{}, fmt.Errorf("encrypt token: %w", err)
	}
	updated, err := s.store.ReplaceToken(ctx, id, enc, acc, s.now())
	if err != nil {
		return git.Connection{}, err
	}
	s.logger.InfoContext(ctx, "git connection token replaced", "connection_id", id, "user_id", p.UserID)
	return updated, nil
}

// Delete removes a connection that no repository uses.
func (s *Service) Delete(ctx context.Context, p authz.Principal, id uuid.UUID) error {
	if err := authz.Require(p, authz.GitConnectionsManage); err != nil {
		return err
	}
	err := s.store.DeleteConnection(ctx, id)
	switch {
	case errors.Is(err, git.ErrConnectionNotFound):
		return errConnectionNotFound
	case errors.Is(err, git.ErrConnectionInUse):
		return apperror.Wrap(apperror.KindConflict,
			"Cette connexion est utilisée par des applications : supprimez-les ou changez leur dépôt d'abord.", err)
	case err != nil:
		return err
	}
	s.logger.InfoContext(ctx, "git connection deleted", "connection_id", id, "user_id", p.UserID)
	return nil
}

// Verify checks a connection now and records the outcome.
func (s *Service) Verify(ctx context.Context, p authz.Principal, id uuid.UUID) (git.Connection, error) {
	if err := authz.Require(p, authz.GitConnectionsManage); err != nil {
		return git.Connection{}, err
	}
	c, err := s.verify(ctx, id)
	if errors.Is(err, git.ErrConnectionNotFound) {
		return git.Connection{}, errConnectionNotFound
	}
	return c, err
}

// VerifyAll checks every connection (periodic task). It continues after a
// failure and returns the number of connections found invalid.
func (s *Service) VerifyAll(ctx context.Context) (invalid int, err error) {
	conns, err := s.store.ListConnections(ctx)
	if err != nil {
		return 0, err
	}
	var errs []error
	for _, c := range conns {
		v, err := s.verify(ctx, c.ID)
		if err != nil {
			errs = append(errs, fmt.Errorf("connection %s: %w", c.ID, err))
			continue
		}
		if v.Status == git.ConnectionInvalid {
			invalid++
		}
		if v.TokenExpiringAt(s.now()) {
			s.logger.WarnContext(ctx, "git token expiring soon", "connection_id", v.ID, "expires_at", v.TokenExpiresAt)
		}
	}
	return invalid, errors.Join(errs...)
}

// verify calls the provider and records the result. Provider outages are
// returned as errors without changing the status: they say nothing about
// the token.
func (s *Service) verify(ctx context.Context, id uuid.UUID) (git.Connection, error) {
	c, client, err := s.client(ctx, id)
	if err != nil {
		return git.Connection{}, err
	}
	acc, verr := client.Verify(ctx)
	switch {
	case verr == nil:
		if acc.ExternalID != c.ExternalAccountID {
			return s.store.RecordVerification(ctx, id, git.ConnectionInvalid,
				"Le token appartient désormais à un autre compte.", git.Account{}, s.now())
		}
		return s.store.RecordVerification(ctx, id, git.ConnectionActive, "", acc, s.now())
	case errors.Is(verr, git.ErrInvalidCredentials), errors.Is(verr, git.ErrAccessDenied):
		s.logger.WarnContext(ctx, "git connection invalid", "connection_id", id, "error", verr)
		return s.store.RecordVerification(ctx, id, git.ConnectionInvalid, invalidMessage(verr), git.Account{}, s.now())
	default:
		return git.Connection{}, ProviderError(c.Provider, verr)
	}
}

func invalidMessage(err error) string {
	if errors.Is(err, git.ErrAccessDenied) {
		return "Le token n'a plus les droits nécessaires."
	}
	return "Le token a été refusé (expiré ou révoqué) : renouvelez-le."
}

// client decrypts the token of a connection and builds its provider client.
func (s *Service) client(ctx context.Context, id uuid.UUID) (git.Connection, Provider, error) {
	c, enc, err := s.store.GetConnectionWithToken(ctx, id)
	if err != nil {
		return git.Connection{}, nil, err
	}
	plain, err := s.cipher.Decrypt(enc, TokenContext(id))
	if err != nil {
		return git.Connection{}, nil, fmt.Errorf("decrypt token of connection %s: %w", id, err)
	}
	client, err := s.provider(c.Provider, c.APIURL, git.Token(plain))
	if err != nil {
		return git.Connection{}, nil, fmt.Errorf("build provider client: %w", err)
	}
	return c, client, nil
}

// Client returns the provider client of a connection, for other use cases
// (applications, pipeline). Callers have already authorized the action.
func (s *Service) Client(ctx context.Context, id uuid.UUID) (git.Connection, Provider, error) {
	c, client, err := s.client(ctx, id)
	if errors.Is(err, git.ErrConnectionNotFound) {
		return git.Connection{}, nil, errConnectionNotFound
	}
	return c, client, err
}

// ListRepositories lists the repositories visible through a connection.
func (s *Service) ListRepositories(ctx context.Context, p authz.Principal, id uuid.UUID, page git.PageRequest) (git.Page[git.Repository], error) {
	if err := authz.Require(p, authz.GitConnectionsRead); err != nil {
		return git.Page[git.Repository]{}, err
	}
	c, client, err := s.Client(ctx, id)
	if err != nil {
		return git.Page[git.Repository]{}, err
	}
	out, err := client.ListRepositories(ctx, page)
	return out, s.callError(ctx, c, err)
}

// ListBranches lists the branches of a repository through a connection.
func (s *Service) ListBranches(ctx context.Context, p authz.Principal, id uuid.UUID, repoID string, page git.PageRequest) (git.Page[git.Branch], error) {
	if err := authz.Require(p, authz.GitConnectionsRead); err != nil {
		return git.Page[git.Branch]{}, err
	}
	c, client, err := s.Client(ctx, id)
	if err != nil {
		return git.Page[git.Branch]{}, err
	}
	out, err := client.ListBranches(ctx, repoID, page)
	if errors.Is(err, git.ErrNotFound) {
		return git.Page[git.Branch]{}, apperror.Wrap(apperror.KindNotFound, "Dépôt introuvable ou inaccessible avec cette connexion.", err)
	}
	return out, s.callError(ctx, c, err)
}

// callError translates a provider error raised while using a connection,
// marking the connection invalid when the provider rejects its token.
func (s *Service) callError(ctx context.Context, c git.Connection, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, git.ErrInvalidCredentials) {
		if _, rerr := s.store.RecordVerification(ctx, c.ID, git.ConnectionInvalid, invalidMessage(err), git.Account{}, s.now()); rerr != nil {
			s.logger.WarnContext(ctx, "record invalid git connection", "connection_id", c.ID, "error", rerr)
		}
	}
	return ProviderError(c.Provider, err)
}

// ProviderError turns provider failures into client-safe errors.
func ProviderError(kind git.ProviderKind, err error) error {
	name := providerName(kind)
	switch {
	case errors.Is(err, git.ErrInvalidCredentials):
		return apperror.Wrap(apperror.KindConflict, name+" refuse le token de cette connexion : renouvelez-le.", err)
	case errors.Is(err, git.ErrAccessDenied):
		return apperror.Wrap(apperror.KindConflict, "Le token de cette connexion n'a pas les droits nécessaires.", err)
	case errors.Is(err, git.ErrNotFound):
		return apperror.Wrap(apperror.KindNotFound, "Ressource introuvable chez "+name+".", err)
	case errors.Is(err, git.ErrRateLimited):
		e := apperror.RateLimited(name+" limite temporairement les requêtes. Réessayez dans une minute.", time.Minute)
		return fmt.Errorf("%w: %w", e, err)
	case errors.Is(err, git.ErrUnavailable):
		return apperror.Wrap(apperror.KindUnavailable, name+" ne répond pas. Réessayez plus tard.", err)
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return apperror.Wrap(apperror.KindUnavailable, name+" n'a pas répondu à temps.", err)
	}
	return err
}

func providerName(kind git.ProviderKind) string {
	if kind == git.GitLab {
		return "GitLab"
	}
	return "GitHub"
}
