-- name: UpsertRepository :one
-- Enregistre un dépôt sélectionné ; met à jour ses métadonnées s'il existe.
INSERT INTO repositories (git_connection_id, external_id, full_name, default_branch, clone_url, web_url)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (git_connection_id, external_id) DO UPDATE
SET full_name      = EXCLUDED.full_name,
    default_branch = EXCLUDED.default_branch,
    clone_url      = EXCLUDED.clone_url,
    web_url        = EXCLUDED.web_url,
    updated_at     = now()
RETURNING *;

-- name: GetRepository :one
SELECT * FROM repositories
WHERE id = $1;
