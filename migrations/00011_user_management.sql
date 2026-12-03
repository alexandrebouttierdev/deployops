-- Gestion des utilisateurs : comptes invités sans mot de passe, désactivation,
-- liens d'activation et de réinitialisation (spécification §3.1, §9, ADR-015).

-- +goose Up
-- Un compte invité n'a pas de mot de passe tant que son lien n'a pas servi.
ALTER TABLE users ALTER COLUMN password_hash DROP NOT NULL;
ALTER TABLE users ADD COLUMN disabled_at timestamptz;

CREATE TABLE user_password_tokens (
    id         uuid        PRIMARY KEY,
    user_id    uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    purpose    text        NOT NULL,
    -- Hash SHA-256 du jeton ; le jeton n'est montré qu'une fois à l'administrateur.
    token_hash bytea       NOT NULL,
    created_by uuid        REFERENCES users (id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    used_at    timestamptz,
    CONSTRAINT user_password_tokens_hash_key     UNIQUE (token_hash),
    CONSTRAINT user_password_tokens_hash_length  CHECK (octet_length(token_hash) = 32),
    CONSTRAINT user_password_tokens_purpose_valid CHECK (purpose IN ('activation', 'reset')),
    CONSTRAINT user_password_tokens_expiry       CHECK (expires_at > created_at)
);

CREATE INDEX user_password_tokens_user_id_idx ON user_password_tokens (user_id);

-- +goose Down
DROP TABLE user_password_tokens;
ALTER TABLE users DROP COLUMN disabled_at;
-- Les comptes jamais activés n'ont pas de mot de passe : ils disparaissent.
DELETE FROM users WHERE password_hash IS NULL;
ALTER TABLE users ALTER COLUMN password_hash SET NOT NULL;
