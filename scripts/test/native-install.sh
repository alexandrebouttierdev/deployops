#!/usr/bin/env bash
# Test d'installation native sous systemd (ADR-014), sur une machine
# JETABLE (runner CI, VM de test) : il installe des paquets, crée
# l'utilisateur deployops et écrit dans /etc, /usr/local et /var/lib.
# Il suit docs/installation/native.md commande par commande, avec les
# binaires extraits de l'image DEPLOYOPS_IMAGE (défaut deployops:local) :
#   PostgreSQL et Redis de la distribution → binaires → utilisateur et
#   données → unités systemd → create-admin → console via Traefik
#   (redirection, HTTPS, proxy de confiance) → bac à sable du Worker (git,
#   build BuildKit, Compose) → sauvegarde, perte, restauration → mise à jour
#   → redémarrage de Docker (services relancés).
# Requiert root, systemd, Docker et les ports 80/443 libres.
set -euo pipefail

[[ "${DEPLOYOPS_NATIVE_TEST:-}" == 1 ]] ||
  { echo "Machine jetable uniquement : relancer avec DEPLOYOPS_NATIVE_TEST=1" >&2; exit 2; }
[[ "$(id -u)" == 0 ]] || { echo "À lancer en root" >&2; exit 2; }

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
IMAGE="${DEPLOYOPS_IMAGE:-deployops:local}"
HOST=deployops.test
PASSWORD="correct horse battery staple"
UNITS=(deployops-buildkitd deployops-traefik deployops-api deployops-worker)
WORK="$(mktemp -d)"
COOKIES="$WORK/cookies"
ENV_FILE=/etc/deployops/deployops.env

step() { printf '\n==> %s\n' "$*"; }
fail() { echo "ÉCHEC : $*" >&2; exit 1; }
diagnose() {
  status=$?
  if [[ $status -ne 0 ]]; then
    systemctl --no-pager status "${UNITS[@]}" >&2 || true
    for u in "${UNITS[@]}"; do journalctl --no-pager -u "$u" -n 40 >&2 || true; done
  fi
  rm -rf "$WORK"
  exit "$status"
}
trap diagnose EXIT

# Requêtes vers Traefik (ports 80/443 de la machine), sans proxy.
web() {
  curl -sk --noproxy '*' --resolve "$HOST:443:127.0.0.1" --resolve "$HOST:80:127.0.0.1" \
    -H "Origin: https://$HOST" -b "$COOKIES" -c "$COOKIES" "$@"
}
login() {
  web -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' "$@" \
    -d "{\"email\":\"admin@example.com\",\"password\":\"$PASSWORD\"}" "https://$HOST/api/v1/auth/login"
}
# wait_for DESCRIPTION SECONDES COMMANDE… : réessaie COMMANDE chaque seconde.
wait_for() {
  local what="$1" limit="$2"; shift 2
  for ((i = 0; i < limit; i++)); do
    "$@" >/dev/null 2>&1 && return 0
    sleep 1
  done
  fail "$what (après ${limit} s)"
}
console_ready() { [[ "$(web -o /dev/null -w '%{http_code}' "https://$HOST/")" == 200 ]]; }

# Étape 2 du guide, variante « sans Go ni Node sur le serveur ».
install_binaries() {
  local id
  id="$(docker create "$IMAGE")"
  install -d /usr/local/share/deployops
  docker cp "$id:/usr/local/bin/deployops-api" /usr/local/bin/
  docker cp "$id:/usr/local/bin/deployops-worker" /usr/local/bin/
  rm -rf /usr/local/share/deployops/web
  docker cp "$id:/usr/share/deployops/web" /usr/local/share/deployops/web
  docker rm "$id" >/dev/null
}

step "1. Dépendances (PostgreSQL et Redis de la distribution)"
export DEBIAN_FRONTEND=noninteractive
apt-get update -qq
apt-get install -y -qq postgresql redis-server >/dev/null
# Démarrés par l'installation des paquets ; certaines images (runners CI)
# les livrent préinstallés mais désactivés.
systemctl enable --now postgresql redis-server
wait_for "PostgreSQL" 60 pg_isready -h 127.0.0.1 -q
pw="$(openssl rand -hex 24)"
sudo -u postgres psql -q -c "CREATE ROLE deployops LOGIN PASSWORD '$pw'" -c "CREATE DATABASE deployops OWNER deployops"

step "2. Binaires et interface web (extraits de $IMAGE)"
install_binaries
[[ -f /usr/local/share/deployops/web/index.html ]] || fail "interface web absente"

step "3. Utilisateur, configuration, données"
groupadd --system --gid 10001 deployops
useradd --system --uid 10001 --gid deployops --home-dir /var/lib/deployops --shell /usr/sbin/nologin deployops
install -d -o deployops -g deployops -m 0750 /var/lib/deployops \
  /var/lib/deployops/traefik /var/lib/deployops/traefik/{dynamic,certs,last-valid,staging}
install -d -o deployops -g deployops -m 0700 /var/lib/deployops/traefik-acme
install -d -m 0750 /etc/deployops
install -m 0600 "$ROOT/deploy/systemd/deployops.env.example" "$ENV_FILE"
install -m 0644 "$ROOT/deploy/compose/traefik.yaml" /etc/deployops/traefik.yaml
key="$(deployops-api generate-encryption-key)"
# Ce que l'administrateur renseigne avec sudoedit.
sed -i -e "s|deployops:CHANGER@|deployops:$pw@|" \
  -e "s|^DEPLOYOPS_ENCRYPTION_KEY=.*|DEPLOYOPS_ENCRYPTION_KEY=$key|" \
  -e "s|^DEPLOYOPS_PUBLIC_URL=.*|DEPLOYOPS_PUBLIC_URL=https://$HOST|" "$ENV_FILE"
# Aucun appel à Let's Encrypt pendant le test : le résolveur de la console
# pointe vers une adresse injoignable (Traefik sert son certificat par défaut).
sed -i 's|      tlsChallenge: {}|      tlsChallenge: {}\n      caServer: https://127.0.0.1:1/directory|' /etc/deployops/traefik.yaml
[[ "$(stat -c '%a %U' "$ENV_FILE")" == "600 root" ]] || fail "$ENV_FILE doit être 0600 root"

step "4. Services"
install -m 0644 "$ROOT"/deploy/systemd/*.service /etc/systemd/system/
systemctl daemon-reload
# Unité du mode Cloudflare Tunnel (ADR-016) : installée, non activée ici.
systemd-analyze verify /etc/systemd/system/deployops-cloudflared.service ||
  fail "deployops-cloudflared.service invalide"
systemctl enable --now "${UNITS[@]}"
wait_for "API prête sur 172.31.250.1:8080" 120 curl -sf --noproxy '*' http://172.31.250.1:8080/ready
wait_for "Worker actif" 60 systemctl is-active --quiet deployops-worker
printf '%s\n' "$PASSWORD" |
  sh -c 'set -a; . /etc/deployops/deployops.env; exec setpriv --reuid deployops --regid deployops --init-groups deployops-api create-admin --email admin@example.com'
for u in "${UNITS[@]}"; do
  [[ "$(systemctl is-enabled "$u")" == enabled ]] || fail "$u non activé au démarrage"
done
[[ "$(ps -o user= -C deployops-api | sort -u)" == deployops ]] || fail "l'API doit tourner sous deployops"
[[ "$(ps -o user= -C deployops-worker | sort -u)" == deployops ]] || fail "le Worker doit tourner sous deployops"

step "Console via Traefik"
wait_for "console servie par Traefik (route écrite par le Worker)" 90 console_ready
[[ "$(web -o /dev/null -w '%{http_code} %{redirect_url}' "http://$HOST/applications")" == "301 https://$HOST/applications" ]] ||
  fail "redirection HTTP → HTTPS"
headers="$(web -D - -o "$WORK/index.html" "https://$HOST/applications")"
grep -q '^HTTP/2 200' <<<"$headers" || fail "console : $headers"
grep -qi '^strict-transport-security:' <<<"$headers" || fail "HSTS absent"
grep -q '<div id="root">' "$WORK/index.html" || fail "index.html inattendu"
[[ "$(web -o /dev/null -w '%{http_code}' "https://$HOST/api/v1/auth/me")" == 401 ]] || fail "API sans session"
[[ "$(login -H 'X-Forwarded-For: 203.0.113.66')" == 200 ]] || fail "connexion"
journalctl --no-pager -u deployops-api | grep -q '"client_ip":"203.0.113.66"' &&
  fail "X-Forwarded-For du client accepté : seul Traefik est un proxy de confiance"
[[ "$(web -o /dev/null -w '%{http_code}' "https://$HOST/api/v1/auth/me")" == 200 ]] || fail "session"

step "Bac à sable du Worker : git, build BuildKit, Compose"
# Mêmes utilisateur, groupes, environnement et durcissement que l'unité
# (lignes clé=valeur de [Service], hors démarrage et redémarrage).
props=()
while IFS= read -r line; do
  props+=(-p "$line")
done < <(sed -n '/^\[Service\]/,/^\[/{/^[A-Z][A-Za-z]*=/p}' "$ROOT/deploy/systemd/deployops-worker.service" |
  grep -Ev '^(Type|ExecStart|ExecStartPre|ExecStop|Restart|RestartSec|TimeoutStopSec|KillMode)=')
# Sous l'identité du Worker : root créerait des fichiers qu'il ne pourrait
# plus modifier dans sa configuration buildx.
wait_for "builder BuildKit enregistré par le Worker et joignable" 60 \
  runuser -u deployops -g deployops -G docker -- env HOME=/var/lib/deployops/home docker buildx inspect --bootstrap deployops
systemd-run --quiet --wait --pipe --collect "${props[@]}" -- /bin/sh -eu -c '
  cd /var/lib/deployops && rm -rf sandbox-test && mkdir sandbox-test && cd sandbox-test
  mkdir src && cd src
  printf "FROM busybox:1.36.1\nCMD [\"sleep\", \"300\"]\n" > Dockerfile
  git init -q . && git add Dockerfile && git -c user.email=t@example.com -c user.name=t commit -qm init
  cd .. && git clone -q src app
  docker buildx build --builder deployops --load -t dop-native-sandbox:test app
  printf "services:\n  app:\n    image: dop-native-sandbox:test\n" > compose.yaml
  docker compose -p dop-native-sandbox up -d --wait
  docker compose -p dop-native-sandbox down
  docker image rm dop-native-sandbox:test >/dev/null
  cd .. && rm -rf sandbox-test
' || fail "le durcissement de deployops-worker.service empêche git, buildx ou Compose"

step "Sauvegarde, perte, restauration (docs/installation/backup.md)"
install -m 0755 "$ROOT/deploy/backup.sh" /usr/local/bin/deployops-backup
channel="$(web -H 'Content-Type: application/json' "https://$HOST/api/v1/notification-channels" \
  -d '{"kind":"webhook","name":"Sauvegarde","settings":{"url":"https://hooks.example.com/x"},"secret":"abababababababababababab","events":["task.failed"],"enabled":true}')"
id="$(sed -n 's/.*"id":"\([0-9a-f-]*\)".*/\1/p' <<<"$channel")"
[[ -n "$id" ]] || fail "canal non créé : $channel"
archive="$(DEPLOYOPS_MODE=native deployops-backup backup "$WORK/backups")"
mkdir "$WORK/check" && tar -C "$WORK/check" -xzf "$archive"
grep -rqF "$key" "$WORK/check" && fail "la clé de chiffrement est dans l'archive"
[[ "$(web -o /dev/null -w '%{http_code}' -X DELETE "https://$HOST/api/v1/notification-channels/$id")" == 204 ]] || fail "suppression"
DEPLOYOPS_MODE=native deployops-backup restore "$archive"
wait_for "console après restauration" 60 console_ready
[[ "$(login)" == 200 ]] || fail "connexion après restauration"
web "https://$HOST/api/v1/notification-channels" | grep -q "\"id\":\"$id\".*\"has_secret\":true" || fail "canal non restauré"

step "Mise à jour (docs/installation/native.md)"
DEPLOYOPS_MODE=native deployops-backup backup "$WORK/backups" >/dev/null
install_binaries
install -m 0644 "$ROOT"/deploy/systemd/*.service /etc/systemd/system/
systemctl daemon-reload
systemctl restart deployops-api deployops-worker
wait_for "console après la mise à jour" 60 console_ready
[[ "$(web -o /dev/null -w '%{http_code}' "https://$HOST/api/v1/auth/me")" == 200 ]] || fail "session perdue après la mise à jour"
web "https://$HOST/api/v1/notification-channels" | grep -q "\"id\":\"$id\"" || fail "données perdues après la mise à jour"

step "Redémarrage de Docker : Traefik, BuildKit et l'API repartent"
systemctl restart docker
wait_for "console après le redémarrage de Docker" 120 console_ready
for u in "${UNITS[@]}"; do
  wait_for "$u actif" 60 systemctl is-active --quiet "$u"
done
[[ "$(web -o /dev/null -w '%{http_code}' "https://$HOST/api/v1/auth/me")" == 200 ]] || fail "session après le redémarrage de Docker"

echo
echo "Installation native (systemd) : OK"
