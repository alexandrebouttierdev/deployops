#!/usr/bin/env bash
# Lance le conteneur Traefik de développement (ADR-010). Idempotent.
# Ports liés à 127.0.0.1 : HTTP 8880, HTTPS 8443, API 8082.
set -euo pipefail

IMAGE="${TRAEFIK_IMAGE:-traefik:v3.7.18}"
NAME="${DEPLOYOPS_TRAEFIK_CONTAINER:-deployops-traefik}"
DIR="${DEPLOYOPS_TRAEFIK_DIR:-$PWD/var/traefik}"
MOUNT="${DEPLOYOPS_TRAEFIK_MOUNT_DIR:-/etc/traefik/deployops}"
HTTP_PORT="${TRAEFIK_HTTP_PORT:-8880}"
HTTPS_PORT="${TRAEFIK_HTTPS_PORT:-8443}"
API_PORT="${TRAEFIK_API_PORT:-8082}"

mkdir -p "$DIR/dynamic" "$DIR/certs" "$DIR/last-valid" "$DIR/staging"
chmod 0750 "$DIR" "$DIR"/{dynamic,certs,last-valid,staging}
docker rm -f "$NAME" >/dev/null 2>&1 || true

# Même UID/GID que le Worker (clés privées en 0600), aucune capacité,
# système de fichiers en lecture seule, pas de socket Docker.
docker run --detach --name "$NAME" --restart unless-stopped \
  --user "$(id -u):$(id -g)" \
  --cap-drop ALL --security-opt no-new-privileges:true --read-only \
  --add-host host.docker.internal:host-gateway \
  --publish "127.0.0.1:$HTTP_PORT:80" \
  --publish "127.0.0.1:$HTTPS_PORT:443" \
  --publish "127.0.0.1:$API_PORT:8082" \
  --volume "$PWD/deploy/traefik/traefik.yaml:/etc/traefik/traefik.yaml:ro" \
  --volume "$DIR/dynamic:$MOUNT/dynamic:ro" \
  --volume "$DIR/certs:$MOUNT/certs:ro" \
  "$IMAGE" >/dev/null

for _ in $(seq 1 30); do
  if curl -fsS "http://127.0.0.1:$API_PORT/ping" >/dev/null 2>&1; then
    echo "Traefik prêt : http://127.0.0.1:$HTTP_PORT, https://127.0.0.1:$HTTPS_PORT (API 127.0.0.1:$API_PORT)"
    exit 0
  fi
  sleep 1
done
echo "Traefik ne répond pas. Derniers logs :" >&2
docker logs --tail 30 "$NAME" >&2
exit 1
