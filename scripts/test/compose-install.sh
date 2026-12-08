#!/usr/bin/env bash
# Test d'installation Docker Compose de bout en bout (ADR-014) avec l'image
# DEPLOYOPS_IMAGE (défaut deployops:local, `make image`) :
#   setup.sh → docker compose up → console via Traefik (HTTPS, redirection,
#   en-têtes) → create-admin → connexion → secret chiffré → sauvegarde →
#   perte simulée → restauration → vérification → mauvaise clé refusée →
#   mise à jour selon la procédure documentée (nouvelle étiquette d'image) →
#   passage en mode Cloudflare Tunnel (ADR-016), cloudflared simulé par un
#   client HTTP à son adresse sur le réseau edge.
# Ports 18080/18443/18081 sur 127.0.0.1 ; tout est supprimé à la fin.
# Requiert root (ou sudo) pour le répertoire de données (UID 10001).
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
IMAGE="${DEPLOYOPS_IMAGE:-deployops:local}"
# Compose préfère les variables du shell à celles de .env : celles du
# développement (exportées par le Makefile) fausseraient l'installation.
while read -r var; do unset "$var"; done < <(compgen -e | grep -E '^(DEPLOYOPS_|POSTGRES_|DOCKER_GID$|BUILDKIT_|EDGE_|HTTPS?_PORT$|API_PORT$)')
HOST=deployops.test
CURL_IMAGE=curlimages/curl:8.23.0
# Une « nouvelle version » : la même image sous une autre étiquette suffit à
# recréer les conteneurs et à rejouer les migrations.
NEXT_IMAGE="deployops:update-test-$$"
SUDO=""
[[ "$(id -u)" == 0 ]] || SUDO=sudo

WORK="$(mktemp -d)"
DATA="$WORK/data"
INSTALL="$WORK/install"
COOKIES="$WORK/cookies"
step() { printf '\n==> %s\n' "$*"; }
fail() { echo "ÉCHEC : $*" >&2; exit 1; }
cleanup() {
  status=$?
  if [[ $status -ne 0 && -d "$INSTALL" ]]; then
    (cd "$INSTALL" && docker compose ps -a && docker compose logs --tail 40) >&2 || true
  fi
  (cd "$INSTALL" 2>/dev/null && docker compose down --volumes --remove-orphans >/dev/null 2>&1) || true
  docker image rm "$NEXT_IMAGE" >/dev/null 2>&1 || true
  $SUDO rm -rf "$WORK"
  exit "$status"
}
trap cleanup EXIT

# Requêtes vers Traefik, sans proxy, avec le nom de la console.
web() {
  curl -sk --noproxy '*' --resolve "$HOST:18443:127.0.0.1" --resolve "$HOST:18080:127.0.0.1" \
    -H "Origin: https://$HOST" -b "$COOKIES" -c "$COOKIES" "$@"
}

step "Préparation de $INSTALL"
mkdir -p "$INSTALL"
cp "$ROOT"/deploy/compose/{compose.yaml,traefik.yaml,env.example,setup.sh} "$ROOT/deploy/backup.sh" "$INSTALL/"
sed -e "s|^DEPLOYOPS_IMAGE=.*|DEPLOYOPS_IMAGE=$IMAGE|" \
    -e "s|^DEPLOYOPS_PUBLIC_URL=.*|DEPLOYOPS_PUBLIC_URL=https://$HOST|" \
    -e "s|^DEPLOYOPS_DATA_DIR=.*|DEPLOYOPS_DATA_DIR=$DATA|" \
    -e "s|^HTTP_PORT=.*|HTTP_PORT=127.0.0.1:18080|" \
    -e "s|^HTTPS_PORT=.*|HTTPS_PORT=127.0.0.1:18443|" \
    -e "s|^API_PORT=.*|API_PORT=18081|" \
    "$INSTALL/env.example" > "$INSTALL/.env"
# Le résolveur de la console pointe vers une adresse injoignable : aucun
# appel à Let's Encrypt pendant le test (Traefik sert son certificat par défaut).
sed 's|      tlsChallenge: {}|      tlsChallenge: {}\n      caServer: https://127.0.0.1:1/directory|' \
  "$INSTALL/traefik.yaml" > "$INSTALL/traefik.test.yaml"
printf 'services:\n  traefik:\n    volumes:\n      - ./traefik.test.yaml:/etc/traefik/traefik.yaml:ro\n' > "$INSTALL/compose.override.yaml"
$SUDO "$INSTALL/setup.sh"
$SUDO chown "$(id -u):$(id -g)" "$INSTALL/.env"
grep -q '^DEPLOYOPS_ENCRYPTION_KEY=.\+' "$INSTALL/.env" || fail "clé non générée"
[[ "$(stat -c %a "$INSTALL/.env")" == 600 ]] || fail ".env doit être en 600"

step "Démarrage"
(cd "$INSTALL" && docker compose up -d --wait)

step "Console via Traefik"
[[ "$(web -o /dev/null -w '%{http_code} %{redirect_url}' "http://$HOST:18080/applications")" == "301 https://$HOST/applications" ]] ||
  fail "redirection HTTP → HTTPS"
headers="$(web -D - -o "$WORK/index.html" "https://$HOST:18443/applications")"
grep -q '^HTTP/2 200' <<<"$headers" || fail "console : $headers"
grep -qi '^cache-control: no-cache' <<<"$headers" || fail "index.html doit être revalidé"
grep -qi '^strict-transport-security:' <<<"$headers" || fail "HSTS absent"
grep -q '<div id="root">' "$WORK/index.html" || fail "index.html inattendu"
[[ "$(web -o /dev/null -w '%{http_code}' "https://$HOST:18443/api/v1/auth/me")" == 401 ]] || fail "API sans session"

step "Administrateur et connexion"
printf 'correct horse battery staple\ncorrect horse battery staple\n' |
  (cd "$INSTALL" && docker compose run --rm -T --no-deps api deployops-api create-admin --email admin@example.com)
[[ "$(web -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' -H 'X-Forwarded-For: 203.0.113.66' \
  -d '{"email":"admin@example.com","password":"correct horse battery staple"}' "https://$HOST:18443/api/v1/auth/login")" == 200 ]] ||
  fail "connexion"
(cd "$INSTALL" && docker compose logs api) | grep -q '"client_ip":"203.0.113.66"' &&
  fail "X-Forwarded-For du client accepté : seul Traefik est un proxy de confiance"

step "Secret chiffré, sauvegarde, perte, restauration"
channel="$(web -H 'Content-Type: application/json' "https://$HOST:18443/api/v1/notification-channels" \
  -d '{"kind":"webhook","name":"Sauvegarde","settings":{"url":"https://hooks.example.com/x"},"secret":"abababababababababababab","events":["task.failed"],"enabled":true}')"
id="$(sed -n 's/.*"id":"\([0-9a-f-]*\)".*/\1/p' <<<"$channel")"
[[ -n "$id" ]] || fail "canal non créé : $channel"
archive="$($SUDO "$INSTALL/backup.sh" backup "$WORK/backups")"
key="$(sed -n 's/^DEPLOYOPS_ENCRYPTION_KEY=//p' "$INSTALL/.env")"
mkdir "$WORK/check" && $SUDO tar -C "$WORK/check" -xzf "$archive"
$SUDO grep -rqF "$key" "$WORK/check" && fail "la clé de chiffrement est dans l'archive"
[[ "$(web -o /dev/null -w '%{http_code}' -X DELETE "https://$HOST:18443/api/v1/notification-channels/$id")" == 204 ]] || fail "suppression"
$SUDO "$INSTALL/backup.sh" restore "$archive"
web -o /dev/null -H 'Content-Type: application/json' \
  -d '{"email":"admin@example.com","password":"correct horse battery staple"}' "https://$HOST:18443/api/v1/auth/login"
web "https://$HOST:18443/api/v1/notification-channels" | grep -q "\"id\":\"$id\".*\"has_secret\":true" ||
  fail "canal non restauré"

step "Échecs de restauration : les données en service sont conservées"
[[ "$(web -o /dev/null -w '%{http_code}' -X DELETE "https://$HOST:18443/api/v1/notification-channels/$id")" == 204 ]] || fail "suppression avant les tests de panne"
assert_live_data() {
  local current
  current="$(web -f "https://$HOST:18443/api/v1/notification-channels")"
  [[ "$current" != *"\"id\":\"$id\""* ]] || fail "la sauvegarde a remplacé les données malgré l'échec"
}
broken_archive="$WORK/broken.tar.gz"
# $1 et $2 sont les arguments du bash interne.
# shellcheck disable=SC2016
$SUDO bash -ec 'cd "$1"; printf "dump invalide\n" >database.dump; sha256sum database.dump data.tar >SHA256SUMS; tar -czf "$2" manifest SHA256SUMS database.dump data.tar' bash "$WORK/check" "$broken_archive"
if $SUDO "$INSTALL/backup.sh" restore "$broken_archive"; then fail "dump invalide accepté"; fi
assert_live_data

mkdir "$WORK/fail-restore"
cat >"$WORK/fail-restore/docker" <<EOF
#!/usr/bin/env bash
if [[ "\${1:-}" == compose ]]; then
  if [[ "\${RESTORE_FAILURE:-}" == switch && "\$*" == *"ALTER DATABASE deployops RENAME"* ]]; then exit 42; fi
  if [[ "\${RESTORE_FAILURE:-}" == restart && "\${4:-}" == up && ! -e "$WORK/restart-failed" ]]; then
    touch "$WORK/restart-failed"
    exit 42
  fi
fi
exec "$(command -v docker)" "\$@"
EOF
chmod +x "$WORK/fail-restore/docker"
for failure in switch restart; do
  if $SUDO env PATH="$WORK/fail-restore:$PATH" RESTORE_FAILURE="$failure" "$INSTALL/backup.sh" restore "$archive"; then
    fail "restauration signalée comme réussie malgré la panne $failure"
  fi
  assert_live_data
done

step "Restauration avec une mauvaise clé : refusée"
cp "$INSTALL/.env" "$WORK/env.good"
other="$(docker run --rm --network none "$IMAGE" deployops-api generate-encryption-key)"
sed -i "s|^DEPLOYOPS_ENCRYPTION_KEY=.*|DEPLOYOPS_ENCRYPTION_KEY=$other|" "$INSTALL/.env"
if $SUDO "$INSTALL/backup.sh" restore "$archive" 2> "$WORK/wrong-key.log"; then
  fail "restauration acceptée avec une mauvaise clé"
fi
grep -q "ne déchiffre pas les secrets" "$WORK/wrong-key.log" || fail "message d'erreur attendu : $(tail -3 "$WORK/wrong-key.log")"
cp "$WORK/env.good" "$INSTALL/.env"
assert_live_data
$SUDO "$INSTALL/backup.sh" restore "$archive"

step "Mise à jour (docs/installation/docker-compose.md)"
[[ "$(web -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' \
  -d '{"email":"admin@example.com","password":"correct horse battery staple"}' "https://$HOST:18443/api/v1/auth/login")" == 200 ]] ||
  fail "connexion avant la mise à jour"
docker tag "$IMAGE" "$NEXT_IMAGE"
$SUDO "$INSTALL/backup.sh" backup "$WORK/backups" >/dev/null
sed -i "s|^DEPLOYOPS_IMAGE=.*|DEPLOYOPS_IMAGE=$NEXT_IMAGE|" "$INSTALL/.env"
$SUDO "$INSTALL/setup.sh"
$SUDO chown "$(id -u):$(id -g)" "$INSTALL/.env"
[[ "$(sed -n 's/^DEPLOYOPS_ENCRYPTION_KEY=//p' "$INSTALL/.env")" == "$key" ]] || fail "setup.sh a changé la clé de chiffrement"
(cd "$INSTALL" && docker compose up -d --wait)
for svc in api worker; do
  [[ "$(cd "$INSTALL" && docker inspect -f '{{.Config.Image}}' "$(docker compose ps -q "$svc")")" == "$NEXT_IMAGE" ]] ||
    fail "$svc n'utilise pas la nouvelle image"
done
[[ "$(cd "$INSTALL" && docker inspect -f '{{.Config.Image}} {{.State.ExitCode}}' "$(docker compose ps -a -q migrate)")" == "$NEXT_IMAGE 0" ]] ||
  fail "migrations non rejouées avec la nouvelle image"
[[ "$(web -o /dev/null -w '%{http_code}' "https://$HOST:18443/api/v1/auth/me")" == 200 ]] || fail "session perdue après la mise à jour"
web "https://$HOST:18443/api/v1/notification-channels" | grep -q "\"id\":\"$id\".*\"has_secret\":true" ||
  fail "données perdues après la mise à jour"

step "Mode Cloudflare Tunnel (docs/installation/homelab-cloudflare-tunnel.md)"
sed -i "s|^DEPLOYOPS_EXPOSURE=.*|DEPLOYOPS_EXPOSURE=cloudflare-tunnel|" "$INSTALL/.env"
(cd "$INSTALL" && docker compose up -d --wait)
# cloudflared simulé : son adresse fixe, son service cible et les en-têtes
# qu'ajoute Cloudflare (visiteur 198.51.100.23, HTTPS côté Cloudflare).
tunnel() {
  docker run --rm --network deployops_edge --ip 172.31.250.20 "$CURL_IMAGE" -s \
    -H "Host: $HOST" -H "Origin: https://$HOST" -H 'X-Forwarded-Proto: https' -H 'X-Forwarded-For: 198.51.100.23' "$@"
}
[[ "$(tunnel -o /dev/null -w '%{http_code}' "http://deployops-traefik/applications")" == 200 ]] ||
  fail "console derrière le tunnel : HTTP servi sans redirection attendu"
[[ "$(tunnel -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' \
  -d '{"email":"admin@example.com","password":"correct horse battery staple"}' "http://deployops-traefik/api/v1/auth/login")" == 200 ]] ||
  fail "connexion derrière le tunnel"
(cd "$INSTALL" && docker compose logs api) | grep -q '"client_ip":"198.51.100.23"' ||
  fail "adresse du visiteur perdue entre cloudflared, Traefik et l'API"
# Hors du tunnel, X-Forwarded-For reste ignoré.
web -o /dev/null -H 'X-Forwarded-For: 203.0.113.99' "http://$HOST:18080/api/v1/auth/me"
(cd "$INSTALL" && docker compose logs api) | grep -q '"client_ip":"203.0.113.99"' &&
  fail "X-Forwarded-For accepté d'un client autre que cloudflared"

echo
echo "Installation Docker Compose : OK"
