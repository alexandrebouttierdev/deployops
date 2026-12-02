#!/usr/bin/env bash
# Crée le démon de build BuildKit rootless et non privilégié de DeployOps
# (ADR-008), puis l'enregistre dans buildx sous le nom « deployops ».
# Idempotent : relancer le script recrée le conteneur avec les paramètres.
set -euo pipefail

IMAGE="${BUILDKIT_IMAGE:-moby/buildkit:v0.35.0-rootless}"
NAME="${BUILDKIT_CONTAINER:-deployops-buildkitd}"
BUILDER="${BUILDKIT_BUILDER:-deployops}"
NETWORK="${BUILDKIT_NETWORK:-deployops-build}"
PORT="${BUILDKIT_PORT:-12340}"
MEMORY="${BUILDKIT_MEMORY:-4g}"
CPUS="${BUILDKIT_CPUS:-2}"
KEEP_STORAGE_MB="${BUILDKIT_KEEP_STORAGE_MB:-10000}"
# Bundle d'autorités à faire confiance (proxy TLS d'entreprise), facultatif.
CA_FILE="${BUILDKIT_CA_FILE:-}"

docker network inspect "$NETWORK" >/dev/null 2>&1 || docker network create --internal=false "$NETWORK" >/dev/null
docker volume inspect "$NAME-cache" >/dev/null 2>&1 || docker volume create "$NAME-cache" >/dev/null
docker rm -f "$NAME" >/dev/null 2>&1 || true

ca_mount=()
if [[ -n "$CA_FILE" ]]; then
  ca_mount=(--volume "$CA_FILE:/etc/ssl/certs/ca-certificates.crt:ro")
fi

# Ni --privileged, ni --cap-add, ni socket Docker : seules les options de
# sécurité exigées par BuildKit rootless pour ses espaces de noms.
docker run --detach --name "$NAME" --restart unless-stopped \
  --network "$NETWORK" --publish "127.0.0.1:$PORT:1234" \
  --memory "$MEMORY" --cpus "$CPUS" --pids-limit 4096 \
  --security-opt seccomp=unconfined --security-opt apparmor=unconfined --security-opt systempaths=unconfined \
  --volume "$NAME-cache:/home/user/.local/share/buildkit" \
  "${ca_mount[@]}" \
  "$IMAGE" \
  --addr tcp://0.0.0.0:1234 \
  --oci-worker-no-process-sandbox \
  --oci-worker-gc --oci-worker-gc-keepstorage "$KEEP_STORAGE_MB" >/dev/null

docker buildx rm "$BUILDER" >/dev/null 2>&1 || true
for _ in $(seq 1 20); do
  if ! docker container inspect --format '{{.State.Running}}' "$NAME" 2>/dev/null | grep -q true; then
    break
  fi
  if timeout 15 docker buildx create --name "$BUILDER" --driver remote "tcp://127.0.0.1:$PORT" --bootstrap >/dev/null 2>&1; then
    echo "Builder « $BUILDER » prêt (conteneur $NAME, image $IMAGE)."
    docker inspect "$NAME" --format 'privilégié={{.HostConfig.Privileged}} utilisateur={{.Config.User}} mémoire={{.HostConfig.Memory}}'
    exit 0
  fi
  docker buildx rm "$BUILDER" >/dev/null 2>&1 || true
  sleep 1
done
echo "Le démon de build ne répond pas. Dernières lignes de $NAME :" >&2
docker logs --tail 30 "$NAME" >&2 || true
if [[ "$(cat /proc/sys/kernel/apparmor_restrict_unprivileged_userns 2>/dev/null || echo 0)" == "1" ]]; then
  echo "Ce système (Ubuntu ≥ 23.10) interdit les espaces de noms utilisateur non privilégiés," >&2
  echo "nécessaires à BuildKit rootless : voir ADR-008, section « Prérequis de l'hôte »." >&2
fi
exit 1
