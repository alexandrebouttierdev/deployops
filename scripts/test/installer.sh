#!/usr/bin/env bash
# Test du script d'installation install.sh, sur une machine JETABLE (runner
# CI, VM de test) : il installe DeployOps pour de bon (/opt, /etc, /var/lib,
# paquets, ports 80/443).
#
#   scripts/test/installer.sh compose|native
#
# Installation sans question (-y) depuis cette copie du dépôt, avec l'image
# DEPLOYOPS_IMAGE si elle est définie (sinon le script la construit), puis :
# console via Traefik (redirection HTTP → HTTPS, HTTPS), administrateur créé,
# connexion, droits des fichiers de configuration ; ensuite le script est
# relancé (mise à jour) : sauvegarde préalable, configuration et clé
# conservées, session et données intactes. Enfin uninstall.sh : désinstallation
# simple (données et application déployée conservées), réinstallation sur ces
# données, puis désinstallation complète (--purge --remove-apps).
set -euo pipefail

[[ "${DEPLOYOPS_INSTALLER_TEST:-}" == 1 ]] ||
  { echo "Machine jetable uniquement : relancer avec DEPLOYOPS_INSTALLER_TEST=1" >&2; exit 2; }
[[ "$(id -u)" == 0 ]] || { echo "À lancer en root" >&2; exit 2; }
MODE="${1:-}"
[[ "$MODE" == compose || "$MODE" == native ]] || { echo "Usage : $0 compose|native" >&2; exit 2; }

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
HOST=deployops.test
PASSWORD="correct horse battery staple"
WORK="$(mktemp -d)"
COOKIES="$WORK/cookies"
if [[ "$MODE" == compose ]]; then CONFIG=/opt/deployops/.env; else CONFIG=/etc/deployops/deployops.env; fi

step() { printf '\n==> %s\n' "$*"; }
fail() { echo "ÉCHEC : $*" >&2; exit 1; }
diagnose() {
  status=$?
  if [[ $status -ne 0 ]]; then
    if [[ "$MODE" == compose ]]; then
      (cd /opt/deployops 2>/dev/null && docker compose ps -a && docker compose logs --tail 40) >&2 || true
    else
      systemctl --no-pager status 'deployops-*' >&2 || true
      journalctl --no-pager -u deployops-api -u deployops-worker -n 60 >&2 || true
    fi
  fi
  rm -rf -- "${WORK:?}"
  exit "$status"
}
trap diagnose EXIT

# Requêtes vers Traefik (ports 80/443 de la machine), sans proxy.
web() {
  curl -sk --noproxy '*' --resolve "$HOST:443:127.0.0.1" --resolve "$HOST:80:127.0.0.1" \
    -H "Origin: https://$HOST" -b "$COOKIES" -c "$COOKIES" "$@"
}
wait_for() {
  local what="$1" limit="$2"; shift 2
  for ((i = 0; i < limit; i++)); do
    "$@" >/dev/null 2>&1 && return 0
    sleep 1
  done
  fail "$what (après ${limit} s)"
}
console_ready() { [[ "$(web -o /dev/null -w '%{http_code}' "https://$HOST/")" == 200 ]]; }

# Le résolveur ACME de la console pointe vers une adresse injoignable : aucun
# appel à Let's Encrypt pendant le test (Traefik sert son certificat par défaut).
args=(--mode "$MODE" --source "$ROOT" --url "https://$HOST" --ipv4 203.0.113.10
  --admin-email admin@example.com --acme-email ops@example.com
  --acme-ca https://127.0.0.1:1/directory -y)
if [[ -n "${DEPLOYOPS_IMAGE:-}" ]]; then
  args+=(--image "$DEPLOYOPS_IMAGE")
fi

step "Installation ($MODE), sans question"
# Comme « curl … | sudo bash » : le script arrive sur l'entrée standard.
DEPLOYOPS_ADMIN_PASSWORD="$PASSWORD" NO_COLOR=1 bash -s -- "${args[@]}" <"$ROOT/install.sh" | tee "$WORK/install.log"
grep -q 'DeployOps est installé' "$WORK/install.log" || fail "récapitulatif absent"
grep -q "Console        : https://$HOST" "$WORK/install.log" || fail "adresse de la console absente du récapitulatif"
grep -qF "$PASSWORD" "$WORK/install.log" && fail "le mot de passe de l'administrateur apparaît dans la sortie"
key="$(sed -n 's/^DEPLOYOPS_ENCRYPTION_KEY=//p' "$CONFIG")"
[[ -n "$key" ]] || fail "clé de chiffrement absente de $CONFIG"
grep -qF "$key" "$WORK/install.log" && fail "la clé de chiffrement apparaît dans la sortie"
[[ "$(stat -c '%a %U' "$CONFIG")" == "600 root" ]] || fail "$CONFIG doit être 0600 root"
grep -q "^DEPLOYOPS_PUBLIC_URL=https://$HOST$" "$CONFIG" || fail "DEPLOYOPS_PUBLIC_URL"
grep -q '^DEPLOYOPS_PUBLIC_IPV4=203.0.113.10$' "$CONFIG" || fail "DEPLOYOPS_PUBLIC_IPV4"
grep -q '^DEPLOYOPS_ACME_EMAIL=ops@example.com$' "$CONFIG" || fail "DEPLOYOPS_ACME_EMAIL"

step "Console via Traefik"
wait_for "console servie par Traefik" 120 console_ready
[[ "$(web -o /dev/null -w '%{http_code} %{redirect_url}' "http://$HOST/applications")" == "301 https://$HOST/applications" ]] ||
  fail "redirection HTTP → HTTPS"
web -o "$WORK/index.html" "https://$HOST/applications"
grep -q '<div id="root">' "$WORK/index.html" || fail "index.html inattendu"
[[ "$(web -o /dev/null -w '%{http_code}' "https://$HOST/api/v1/auth/me")" == 401 ]] || fail "API sans session"
[[ "$(web -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' \
  -d "{\"email\":\"admin@example.com\",\"password\":\"$PASSWORD\"}" "https://$HOST/api/v1/auth/login")" == 200 ]] ||
  fail "connexion de l'administrateur créé par le script"
channel="$(web -H 'Content-Type: application/json' "https://$HOST/api/v1/notification-channels" \
  -d '{"kind":"webhook","name":"Installateur","settings":{"url":"https://hooks.example.com/x"},"secret":"abababababababababababab","events":["task.failed"],"enabled":true}')"
id="$(sed -n 's/.*"id":"\([0-9a-f-]*\)".*/\1/p' <<<"$channel")"
[[ -n "$id" ]] || fail "canal non créé : $channel"

step "Mise à jour : le script relancé"
cp "$CONFIG" "$WORK/config.before"
NO_COLOR=1 bash -s -- "${args[@]}" <"$ROOT/install.sh" | tee "$WORK/update.log"
grep -q 'DeployOps est à jour' "$WORK/update.log" || fail "récapitulatif de mise à jour absent"
ls /var/backups/deployops/deployops-*.tar.gz >/dev/null 2>&1 || fail "aucune sauvegarde avant la mise à jour"
# Seule l'image change (mode Compose) ; secrets et réglages sont conservés.
diff <(grep -v '^DEPLOYOPS_IMAGE=' "$WORK/config.before") <(grep -v '^DEPLOYOPS_IMAGE=' "$CONFIG") ||
  fail "configuration modifiée par la mise à jour"
wait_for "console après la mise à jour" 120 console_ready
[[ "$(web -o /dev/null -w '%{http_code}' "https://$HOST/api/v1/auth/me")" == 200 ]] || fail "session perdue après la mise à jour"
web "https://$HOST/api/v1/notification-channels" | grep -q "\"id\":\"$id\".*\"has_secret\":true" ||
  fail "données perdues après la mise à jour"

step "Changement de mode refusé"
other=native
[[ "$MODE" == native ]] && other=compose
if bash "$ROOT/install.sh" --mode "$other" -y >"$WORK/other.log" 2>&1; then
  fail "changement de mode accepté"
fi
grep -q "existe déjà" "$WORK/other.log" || fail "message attendu : $(tail -3 "$WORK/other.log")"

# Une application déployée simulée (projet Compose dop-*, avec un volume) :
# laissée en place par la désinstallation simple, supprimée par --remove-apps.
app_image="${DEPLOYOPS_IMAGE:-}"
if [[ -z "$app_image" ]]; then
  app_image="$(docker image ls deployops --format '{{.Repository}}:{{.Tag}}' | head -n 1)"
fi
cat >"$WORK/app.yaml" <<EOF
services:
  web:
    image: $app_image
    entrypoint: ["sleep", "3600"]
    volumes: [data:/data]
volumes:
  data: {}
EOF
docker compose -p dop-installer-test -f "$WORK/app.yaml" up -d --quiet-pull >/dev/null 2>&1 || fail "application simulée"

port_free() { command -v ss >/dev/null || return 0; ! ss -Hltn "sport = :$1" | grep -q .; }
deployops_containers() { docker ps -a --format '{{.Names}}' | grep -E '^deployops' || true; }

step "Désinstallation, données conservées"
NO_COLOR=1 bash -s -- -y <"$ROOT/uninstall.sh" | tee "$WORK/uninstall.log"
grep -q 'DeployOps est désinstallé' "$WORK/uninstall.log" || fail "récapitulatif de désinstallation absent"
[[ -z "$(deployops_containers)" ]] || fail "conteneurs restants : $(deployops_containers)"
{ port_free 80 && port_free 443; } || fail "ports 80/443 encore occupés"
[[ -f "$CONFIG" ]] || fail "configuration supprimée sans --purge"
diff <(grep -v '^DEPLOYOPS_IMAGE=' "$WORK/config.before") <(grep -v '^DEPLOYOPS_IMAGE=' "$CONFIG") ||
  fail "configuration modifiée par la désinstallation"
if [[ "$MODE" == native ]]; then
  [[ ! -e /etc/systemd/system/deployops-api.service && ! -e /usr/local/bin/deployops-worker ]] || fail "unités ou Worker restants"
  # Outils de sauvegarde conservés avec les données.
  env DEPLOYOPS_MODE=native deployops-backup backup "$WORK/backup" >/dev/null 2>&1 || fail "sauvegarde impossible après désinstallation simple"
fi
[[ "$(docker inspect -f '{{.State.Running}}' dop-installer-test-web-1)" == true ]] || fail "application déployée arrêtée sans --remove-apps"

step "Réinstallation sur les données conservées"
NO_COLOR=1 bash -s -- "${args[@]}" <"$ROOT/install.sh" | tee "$WORK/reinstall.log"
grep -q 'DeployOps est à jour' "$WORK/reinstall.log" || fail "réinstallation non reconnue comme mise à jour"
wait_for "console après réinstallation" 120 console_ready
web "https://$HOST/api/v1/notification-channels" | grep -q "\"id\":\"$id\".*\"has_secret\":true" ||
  fail "données perdues après désinstallation puis réinstallation"

step "Désinstallation complète (--purge --remove-apps)"
backups_before="$(find /var/backups/deployops -name 'deployops-*.tar.gz' | wc -l)"
NO_COLOR=1 bash -s -- --purge --remove-apps -y <"$ROOT/uninstall.sh" | tee "$WORK/purge.log"
grep -q 'DeployOps est désinstallé' "$WORK/purge.log" || fail "récapitulatif de désinstallation complète absent"
grep -qF "$key" "$WORK/purge.log" && fail "la clé de chiffrement apparaît dans la sortie"
(($(find /var/backups/deployops -name 'deployops-*.tar.gz' | wc -l) > backups_before)) || fail "aucune sauvegarde finale"
[[ -z "$(deployops_containers)" ]] || fail "conteneurs restants : $(deployops_containers)"
[[ -z "$(docker ps -aq --filter label=com.docker.compose.project=dop-installer-test)" ]] || fail "application non supprimée"
[[ -z "$(docker volume ls -q --filter label=com.docker.compose.project=dop-installer-test)" ]] || fail "volume de l'application restant"
for path in /opt/deployops /etc/deployops /var/lib/deployops /usr/local/share/deployops /usr/local/bin/deployops-backup /usr/local/bin/deployops-api; do
  [[ ! -e "$path" ]] || fail "$path restant"
done
if [[ "$MODE" == compose ]]; then
  [[ -z "$(docker volume ls -q --filter label=com.docker.compose.project=deployops)" ]] || fail "volumes Compose restants"
else
  [[ -z "$(runuser -u postgres -- psql -qAtc "SELECT 1 FROM pg_database WHERE datname = 'deployops'")" ]] || fail "base restante"
  ! getent passwd deployops >/dev/null || fail "utilisateur deployops restant"
fi
# L'image de développement fournie (DEPLOYOPS_IMAGE) n'est pas supprimée.
if [[ -n "${DEPLOYOPS_IMAGE:-}" && "$DEPLOYOPS_IMAGE" == *:local ]]; then
  docker image inspect "$DEPLOYOPS_IMAGE" >/dev/null 2>&1 || fail "$DEPLOYOPS_IMAGE supprimée"
fi
bash "$ROOT/uninstall.sh" -y | grep -q 'Aucune installation' || fail "relance après suppression complète"

echo
echo "Script d'installation ($MODE) : OK"
