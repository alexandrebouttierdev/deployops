package postgres

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"deployops/internal/domain/envvar"
	"deployops/internal/domain/git"
	"deployops/internal/domain/secret"
	"deployops/internal/domain/webhook"
	"deployops/internal/repository/postgres/sqlcgen"
)

// Encrypted value kinds, one per encrypted column.
const (
	kindGitToken    = "git_connection_token"
	kindEnvVarValue = "application_env_var"
	kindWebhook     = "application_webhook_secret"
)

// Secrets lists and replaces every encrypted value, for key rotation.
// Each new encrypted column must be added here (ADR-005).
type Secrets struct {
	q *sqlcgen.Queries
}

// NewSecrets returns the encrypted value repository.
func NewSecrets(pool *pgxpool.Pool) *Secrets {
	return &Secrets{q: sqlcgen.New(pool)}
}

// ListEncrypted returns every encrypted value with its context.
func (r *Secrets) ListEncrypted(ctx context.Context) ([]secret.EncryptedValue, error) {
	var out []secret.EncryptedValue
	tokens, err := r.q.ListGitConnectionTokens(ctx)
	if err != nil {
		return nil, fmt.Errorf("list git tokens: %w", err)
	}
	for _, t := range tokens {
		out = append(out, secret.EncryptedValue{Kind: kindGitToken, ID: t.ID.String(), Context: git.TokenContext(t.ID), Ciphertext: t.EncryptedToken})
	}
	vars, err := r.q.ListSecretEnvVars(ctx)
	if err != nil {
		return nil, fmt.Errorf("list secret variables: %w", err)
	}
	for _, v := range vars {
		out = append(out, secret.EncryptedValue{
			Kind: kindEnvVarValue, ID: v.ID.String(),
			Context:    envvar.SecretContext(v.ApplicationID, v.Environment, v.Key),
			Ciphertext: v.EncryptedValue,
		})
	}
	hooks, err := r.q.ListWebhookSecrets(ctx)
	if err != nil {
		return nil, fmt.Errorf("list webhook secrets: %w", err)
	}
	for _, h := range hooks {
		out = append(out, secret.EncryptedValue{Kind: kindWebhook, ID: h.ID.String(), Context: webhook.SecretContext(h.ID), Ciphertext: h.EncryptedWebhookSecret})
	}
	return out, nil
}

// Replace swaps a ciphertext if it did not change meanwhile.
func (r *Secrets) Replace(ctx context.Context, v secret.EncryptedValue, fresh []byte) (bool, error) {
	id, err := parseUUID(v.ID)
	if err != nil {
		return false, err
	}
	var n int64
	switch v.Kind {
	case kindGitToken:
		n, err = r.q.ReplaceGitConnectionToken(ctx, sqlcgen.ReplaceGitConnectionTokenParams{ID: id, OldToken: v.Ciphertext, NewToken: fresh})
	case kindEnvVarValue:
		n, err = r.q.ReplaceEnvVarSecret(ctx, sqlcgen.ReplaceEnvVarSecretParams{ID: id, OldValue: v.Ciphertext, NewValue: fresh})
	case kindWebhook:
		n, err = r.q.ReplaceWebhookSecret(ctx, sqlcgen.ReplaceWebhookSecretParams{ID: id, OldSecret: v.Ciphertext, NewSecret: fresh})
	default:
		return false, fmt.Errorf("unknown encrypted value kind %q", v.Kind)
	}
	if err != nil {
		return false, fmt.Errorf("replace %s %s: %w", v.Kind, v.ID, err)
	}
	return n == 1, nil
}

func parseUUID(s string) (uuid.UUID, error) {
	id, err := uuid.Parse(s)
	if err != nil {
		return uuid.Nil, fmt.Errorf("invalid id %q: %w", s, err)
	}
	return id, nil
}
