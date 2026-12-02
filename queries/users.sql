-- name: CreateUser :one
INSERT INTO users (email, password_hash, role)
VALUES ($1, $2, $3)
RETURNING *;

-- name: GetUserByID :one
SELECT * FROM users
WHERE id = $1;

-- name: GetUserByEmail :one
SELECT * FROM users
WHERE lower(email) = lower(sqlc.arg(email));

-- name: LockAdministratorBootstrap :exec
-- Verrou consultatif de transaction : sérialise la création de
-- l'administrateur initial (ADR-004).
SELECT pg_advisory_xact_lock(hashtextextended('deployops.bootstrap_administrator', 0));

-- name: AdministratorExists :one
SELECT EXISTS (
    SELECT 1 FROM users WHERE role = 'administrator'
);
