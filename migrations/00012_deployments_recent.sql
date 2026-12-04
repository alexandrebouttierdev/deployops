-- Historique de toute l'instance, du plus récent au plus ancien (tableau de
-- bord) : deployments_history_idx commence par application_id et ne sert pas.

-- +goose Up
CREATE INDEX deployments_recent_idx ON deployments (queued_at DESC, id);

-- +goose Down
DROP INDEX deployments_recent_idx;
