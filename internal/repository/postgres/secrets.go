package postgres

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"deployops/internal/domain/dnsprovider"
	"deployops/internal/domain/envvar"
	"deployops/internal/domain/git"
	"deployops/internal/domain/notification"
	"deployops/internal/domain/route"
	"deployops/internal/domain/secret"
	"deployops/internal/domain/webhook"
	"deployops/internal/repository/postgres/sqlcgen"
)

// Encrypted value kinds, one per encrypted column.
const (
	kindGitToken    = "git_connection_token"
	kindEnvVarValue = "application_env_var"
	kindWebhook     = "application_webhook_secret"
	kindDNSToken    = "dns_provider_token"
	kindCertKey     = "certificate_private_key"
	kindACMEKey     = "acme_account_key"
	kindNotifSecret = "notification_channel_secret"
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
	dns, err := r.q.ListDNSProviderTokens(ctx)
	if err != nil {
		return nil, fmt.Errorf("list dns tokens: %w", err)
	}
	for _, d := range dns {
		out = append(out, secret.EncryptedValue{Kind: kindDNSToken, ID: d.ID.String(), Context: dnsprovider.TokenContext(d.ID), Ciphertext: d.EncryptedToken})
	}
	certs, err := r.q.ListCertificateKeys(ctx)
	if err != nil {
		return nil, fmt.Errorf("list certificate keys: %w", err)
	}
	for _, c := range certs {
		out = append(out, secret.EncryptedValue{Kind: kindCertKey, ID: c.DomainID.String(), Context: route.CertificateKeyContext(c.DomainID), Ciphertext: c.EncryptedPrivateKey})
	}
	accounts, err := r.q.ListACMEAccountKeys(ctx)
	if err != nil {
		return nil, fmt.Errorf("list acme account keys: %w", err)
	}
	for _, a := range accounts {
		out = append(out, secret.EncryptedValue{Kind: kindACMEKey, ID: a.ID.String(), Context: route.ACMEAccountKeyContext(a.ID), Ciphertext: a.EncryptedPrivateKey})
	}
	channels, err := r.q.ListNotificationChannelSecrets(ctx)
	if err != nil {
		return nil, fmt.Errorf("list notification secrets: %w", err)
	}
	for _, c := range channels {
		out = append(out, secret.EncryptedValue{Kind: kindNotifSecret, ID: c.ID.String(), Context: notification.SecretContext(c.ID), Ciphertext: c.EncryptedSecret})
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
	case kindDNSToken:
		n, err = r.q.ReplaceDNSProviderToken(ctx, sqlcgen.ReplaceDNSProviderTokenParams{ID: id, OldToken: v.Ciphertext, NewToken: fresh})
	case kindCertKey:
		n, err = r.q.ReplaceCertificateKey(ctx, sqlcgen.ReplaceCertificateKeyParams{DomainID: id, OldKey: v.Ciphertext, NewKey: fresh})
	case kindACMEKey:
		n, err = r.q.ReplaceACMEAccountKey(ctx, sqlcgen.ReplaceACMEAccountKeyParams{ID: id, OldKey: v.Ciphertext, NewKey: fresh})
	case kindNotifSecret:
		n, err = r.q.ReplaceNotificationChannelSecret(ctx, sqlcgen.ReplaceNotificationChannelSecretParams{ID: id, OldSecret: v.Ciphertext, NewSecret: fresh})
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
