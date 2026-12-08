#!/usr/bin/env bash
# Les variables affectées ici sont lues par les fonctions de install.sh.
# shellcheck disable=SC2034
#
# Tests des trois modes d'exposition de install.sh (ADR-016, ADR-017), sans
# root ni démon Docker : les fonctions du script sont chargées
# (DEPLOYOPS_INSTALL_LIB=1) et appliquées à des copies des fichiers de
# configuration, dans un répertoire temporaire.
#
#   scripts/test/install-exposure.sh
#
# Vérifie : le choix du mode (réseau local par défaut, Cloudflare Tunnel
# jamais implicite, aucun jeton demandé hors de ce mode), les questions et
# refus de chaque mode, la configuration écrite (Compose et natif), les
# changements de mode (reconfiguration) et la conservation du mode lors d'une
# mise à jour. Avec le client Docker (démon inutile) et jq, le rendu réel de
# docker compose config : ports publiés par Traefik et présence de
# cloudflared selon le mode.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
WORK="$(mktemp -d)"
trap 'rm -rf -- "${WORK:?}"' EXIT

# shellcheck source=/dev/null # analysé à part
DEPLOYOPS_INSTALL_LIB=1 source "$ROOT/install.sh"
set +E
trap 'rm -rf -- "${WORK:?}"' EXIT

passed=0
fail() { printf 'ÉCHEC : %s\n' "$*" >&2; exit 1; }
ok() { passed=$((passed + 1)); }
# expect_eq OBTENU ATTENDU DESCRIPTION
expect_eq() { [[ "$1" == "$2" ]] || fail "$3 : « $1 », attendu « $2 »"; ok; }
# expect_die MOTIF DESCRIPTION COMMANDE… : COMMANDE échoue (die) avec MOTIF.
expect_die() {
  local pattern="$1" what="$2" out
  shift 2
  if out="$( ("$@") 2>&1)"; then fail "$what : accepté"; fi
  [[ "$out" == *"$pattern"* ]] || fail "$what : message inattendu : $out"
  ok
}
section() { printf '\n==> %s\n' "$*"; }

# Machine simulée : 192.168.1.28 sur le réseau local, ports libres, aucune
# question sauf réponses préparées dans ANSWERS (questions notées dans ASKED).
route_src() { if [[ "$1" == -4 ]]; then printf '192.168.1.28'; fi; }
port_free() { [[ " ${BUSY_PORTS:-} " != *" $1 "* || " ${TRAEFIK_PORTS:-} " == *" $1 "* ]]; }
ANSWERS=() ASKED="$WORK/asked"
: >"$ASKED"
ask() {
  printf '%s\n' "$2" >>"$ASKED"
  $interactive || return 0
  local answer="${ANSWERS[0]-}"
  ANSWERS=("${ANSWERS[@]:1}")
  printf -v "$1" '%s' "${answer:-${3:-}}"
}
step() { :; }
log() { :; }
warn() { :; }

# reset : état d'une nouvelle exécution du script.
reset() {
  url="" ipv4="" ipv6="" tunnel=false acme_email="" exposure="" http_port=80
  tunnel_token="${DEPLOYOPS_TUNNEL_TOKEN:-}" existing="" interactive=false
  ANSWERS=()
  : >"$ASKED"
}
# Un jeton présent dans l'environnement ne doit jamais activer le tunnel.
export DEPLOYOPS_TUNNEL_TOKEN="jeton-de-test"

section "Choix du mode : réseau local par défaut, Cloudflare Tunnel jamais implicite"
reset
expect_eq "$(default_exposure)" lan "sans option"
url=http://192.168.1.28
expect_eq "$(default_exposure)" lan "--url http://"
url=https://deploy.example.com
expect_eq "$(default_exposure)" direct "--url https:// (ligne de commande des versions précédentes)"
url="" ipv4=203.0.113.10
expect_eq "$(default_exposure)" lan "--ipv4 seule"
tunnel=true
expect_eq "$(default_exposure)" cloudflare-tunnel "--tunnel"

reset
interactive=true
ANSWERS=("")
choose_exposure lan
expect_eq "$exposure" lan "menu, Entrée"
for pair in 1:lan 2:direct 3:cloudflare-tunnel lan:lan direct:direct cloudflare-tunnel:cloudflare-tunnel; do
  reset
  interactive=true
  ANSWERS=("${pair%%:*}")
  choose_exposure lan
  expect_eq "$exposure" "${pair#*:}" "menu, réponse ${pair%%:*}"
done
reset
interactive=true
ANSWERS=("")
choose_exposure direct
expect_eq "$exposure" direct "menu, Entrée avec le mode actuel (reconfiguration)"
reset
interactive=true
ANSWERS=("non")
expect_die "choix d'exposition invalide" "menu, réponse « non »" choose_exposure lan

section "Mode réseau local : Debian 13, 192.168.1.28, sans domaine, certificat ni Cloudflare"
# Parcours interactif complet : Entrée à chaque question.
reset
interactive=true
ANSWERS=("" "" "")
choose_exposure "$(default_exposure)"
configure_exposure
expect_eq "$exposure" lan "mode par défaut"
expect_eq "$ipv4" 192.168.1.28 "adresse détectée"
expect_eq "$url" http://192.168.1.28 "console"
expect_eq "$http_port" 80 "port"
expect_eq "$tunnel_token" "" "jeton ignoré hors du mode tunnel"
grep -qi "jeton\|cloudflare\|let's encrypt\|internet" "$ASKED" && fail "question hors sujet en mode lan : $(cat "$ASKED")"
ok

reset
exposure=lan
url=http://deployops.lan:8080
configure_exposure
expect_eq "$ipv4" 192.168.1.28 "nom local : adresse détectée"
expect_eq "$http_port" 8080 "port de l'URL"
reset
exposure=lan url=http://deployops/
configure_exposure
expect_eq "$url" http://deployops "nom local à une étiquette"
reset
exposure=lan url=http://10.0.0.5
configure_exposure
expect_eq "$ipv4" 10.0.0.5 "adresse prise dans l'URL"

reset
exposure=lan ipv4=203.0.113.10
expect_die "n'est pas une adresse privée" "adresse publique" configure_exposure
reset
exposure=lan url=https://192.168.1.28
expect_die "en HTTP" "console en https" configure_exposure
for bad in http://192.168.1.300 http://0.0.0.0 http://192.168.001.28 http://deploy_ops.lan http://host:99999 "http://a b" http://1234; do
  reset
  exposure=lan url="$bad" ipv4=192.168.1.28
  expect_die "adresse de la console attendue" "URL $bad" configure_exposure
done
reset
exposure=lan BUSY_PORTS=80
expect_die "port 80 est déjà utilisé" "port 80 occupé" configure_exposure
BUSY_PORTS="80 443" TRAEFIK_PORTS="80 443"
existing=compose
configure_exposure
ok # reconfiguration : Traefik de DeployOps occupe déjà ses ports
BUSY_PORTS="" TRAEFIK_PORTS=""

reset
mode=compose exposure=lan ipv4=127.0.0.1 url=http://127.0.0.1:8080
expect_die "127.0.0.1:8081" "port de diagnostic réservé à l'API" configure_exposure

section "Mode direct (configuration actuelle conservée)"
reset
exposure=direct url=https://deploy.example.com ipv4=203.0.113.10 acme_email=ops@example.com
configure_exposure
expect_eq "$tunnel_token" "" "aucun jeton en direct"
expect_eq "$ipv4" 203.0.113.10 "IPv4 publique"
reset
exposure=direct url=http://deploy.example.com ipv4=203.0.113.10
expect_die "https://deploy.example.com" "direct en http" configure_exposure
reset
exposure=direct url=https://deploy.example.com ipv4=203.0.113.10 BUSY_PORTS=443
expect_die "port 443" "port 443 occupé" configure_exposure
BUSY_PORTS=""

section "Mode Cloudflare Tunnel : seul mode qui demande un jeton"
reset
exposure=cloudflare-tunnel url=https://deploy.example.com ipv4=203.0.113.10
configure_exposure
expect_eq "$tunnel_token" "$DEPLOYOPS_TUNNEL_TOKEN" "jeton de DEPLOYOPS_TUNNEL_TOKEN"
expect_eq "$ipv4$ipv6" "" "aucune adresse publique"
reset
interactive=true
tunnel_token=""
exposure=cloudflare-tunnel url=https://deploy.example.com
ANSWERS=("abc.DEF-123_=")
configure_exposure
expect_eq "$tunnel_token" "abc.DEF-123_=" "jeton demandé"
grep -q "Jeton du tunnel" "$ASKED" || fail "jeton non demandé en mode tunnel"
ok
reset
tunnel_token=""
exposure=cloudflare-tunnel url=https://deploy.example.com
expect_die "jeton du tunnel requis" "tunnel sans jeton" configure_exposure

section "Mise à jour : le mode enregistré est conservé sans question"
printf 'DEPLOYOPS_EXPOSURE=lan\n' >"$WORK/lan.env"
printf 'DEPLOYOPS_PUBLIC_URL=https://deploy.example.com\n' >"$WORK/old.env"
reset
keep_exposure "$WORK/lan.env"
expect_eq "$exposure" lan "installation lan"
reset
keep_exposure "$WORK/old.env"
expect_eq "$exposure" direct "installation antérieure au choix du mode"
reset
exposure=lan
keep_exposure "$WORK/lan.env"
expect_eq "$exposure" lan "--exposure identique"
reset
exposure=cloudflare-tunnel
expect_die "--reconfigure" "--exposure différent lors d'une mise à jour" keep_exposure "$WORK/lan.env"
[[ ! -s "$ASKED" ]] || fail "question posée lors d'une mise à jour"
ok

# ---------------------------------------------------------------------------
# Configuration écrite (Compose)

# compose_env MODE : applique MODE au .env de l'installation simulée.
compose_dir="$WORK/compose"
mkdir -p "$compose_dir"
cp "$ROOT"/deploy/compose/{compose.yaml,compose.lan.yaml,traefik.yaml} "$compose_dir/"
install -m 0600 "$ROOT/deploy/compose/env.example" "$compose_dir/.env"
# Secrets de setup.sh, pour docker compose config.
env_set "$compose_dir/.env" POSTGRES_PASSWORD test
env_set "$compose_dir/.env" DEPLOYOPS_REDIS_PASSWORD test
env_set "$compose_dir/.env" DOCKER_GID 999
compose_env() {
  reset
  exposure="$1"
  case "$1" in
    lan) url=http://192.168.1.28 ;;
    direct) url=https://deploy.example.com ipv4=203.0.113.10 ;;
    cloudflare-tunnel) url=https://deploy.example.com ;;
  esac
  existing=compose
  configure_exposure
  write_exposure_compose "$compose_dir/.env" "$compose_dir"
}
val() { env_get "$compose_dir/.env" "$1"; }
active() { grep -c "^$1=" "$compose_dir/.env" || true; }

have_compose=false
if command -v docker >/dev/null 2>&1 && docker compose version >/dev/null 2>&1 && command -v jq >/dev/null 2>&1; then
  have_compose=true
fi
# rendered : configuration Compose résolue (JSON), depuis un autre répertoire
# que celui de l'installation, comme install.sh.
rendered() { (cd / && docker compose --project-directory "$compose_dir" config --format json); }
traefik_ports() {
  rendered | jq -r '.services.traefik.ports | map((.host_ip // "*") + ":" + .published + "->" + (.target | tostring)) | sort | join(" ")'
}

section "Compose : réseau local"
compose_env lan
expect_eq "$(val DEPLOYOPS_EXPOSURE)" lan "DEPLOYOPS_EXPOSURE"
expect_eq "$(val DEPLOYOPS_PUBLIC_URL)" http://192.168.1.28 "DEPLOYOPS_PUBLIC_URL"
expect_eq "$(val DEPLOYOPS_PUBLIC_IPV4)" 192.168.1.28 "adresse locale attendue des domaines"
expect_eq "$(val COMPOSE_FILE)" "$compose_dir/compose.yaml:$compose_dir/compose.lan.yaml" "COMPOSE_FILE"
expect_eq "$(val LAN_BIND_ADDR)" 192.168.1.28 "LAN_BIND_ADDR"
expect_eq "$(val CLOUDFLARE_TUNNEL_TOKEN)" "" "aucun jeton"
expect_eq "$(active COMPOSE_PROFILES)" 0 "aucun profil tunnel"
expect_eq "$(stat -c %a "$compose_dir/.env")" 600 "droits du .env"
if $have_compose; then
  expect_eq "$(traefik_ports)" "192.168.1.28:80->80" "ports de Traefik : HTTP sur le réseau local seulement"
  rendered | jq -e '.services | has("cloudflared") | not' >/dev/null || fail "cloudflared déployé en mode lan"
  ok
  expect_eq "$(rendered | jq -r '.services.api.environment.DEPLOYOPS_EXPOSURE')" lan "exposition vue par l'API"
fi

section "Compose : Cloudflare Tunnel (reconfiguration depuis le réseau local)"
compose_env cloudflare-tunnel
expect_eq "$(val DEPLOYOPS_EXPOSURE)" cloudflare-tunnel "DEPLOYOPS_EXPOSURE"
expect_eq "$(val CLOUDFLARE_TUNNEL_TOKEN)" "$DEPLOYOPS_TUNNEL_TOKEN" "jeton"
expect_eq "$(val COMPOSE_PROFILES)" tunnel "profil tunnel"
expect_eq "$(active COMPOSE_FILE)$(active LAN_BIND_ADDR)" 00 "surcharge lan retirée"
expect_eq "$(val DEPLOYOPS_PUBLIC_IPV4)" "" "aucune adresse publique"
if $have_compose; then
  expect_eq "$(traefik_ports)" "*:443->443 *:80->80" "ports de Traefik"
  rendered | jq -e '.services.cloudflared.environment.TUNNEL_TOKEN != ""' >/dev/null || fail "cloudflared absent en mode tunnel"
  ok
fi

section "Compose : direct (reconfiguration depuis le tunnel)"
compose_env direct
expect_eq "$(val DEPLOYOPS_EXPOSURE)" direct "DEPLOYOPS_EXPOSURE"
expect_eq "$(val CLOUDFLARE_TUNNEL_TOKEN)" "" "jeton effacé en quittant le tunnel"
expect_eq "$(active COMPOSE_PROFILES)" 0 "profil tunnel retiré"
expect_eq "$(val DEPLOYOPS_PUBLIC_IPV4)" 203.0.113.10 "IPv4 publique"
expect_eq "$(val HTTP_PORT)" 80 "port HTTP"
if $have_compose; then
  expect_eq "$(traefik_ports)" "*:443->443 *:80->80" "ports de Traefik"
  rendered | jq -e '.services | has("cloudflared") | not' >/dev/null || fail "cloudflared déployé en mode direct"
  ok
fi

section "Compose : retour au réseau local, port 8080"
compose_env lan
reset
exposure=lan url=http://192.168.1.28:8080 existing=compose
configure_exposure
write_exposure_compose "$compose_dir/.env" "$compose_dir"
expect_eq "$(val HTTP_PORT)" 8080 "HTTP_PORT"
if $have_compose; then
  expect_eq "$(traefik_ports)" "192.168.1.28:8080->80" "ports de Traefik"
fi
for key in DEPLOYOPS_EXPOSURE COMPOSE_FILE LAN_BIND_ADDR HTTP_PORT; do
  expect_eq "$(active "$key")" 1 "$key défini une seule fois"
done

section "Compose : retour à la configuration précédente si la route console manque"
compose_env direct
cp "$compose_dir/.env" "$WORK/reconfigure.before"
reset
mode=compose exposure=lan existing=compose ipv4=192.168.1.28 url=http://192.168.1.28
tmp="$WORK"
# Appelées par reconfigure_install, pas directement ici.
# shellcheck disable=SC2329
docker() { :; }
# shellcheck disable=SC2329
wait_for() { die "console indisponible"; }
expect_die "console indisponible" "échec de vérification via Traefik" reconfigure_install "$compose_dir"
cmp "$compose_dir/.env" "$WORK/reconfigure.before" || fail "configuration précédente non restaurée"
ok
unset -f docker wait_for

section "Compose : installation existante sans DEPLOYOPS_EXPOSURE (inchangée)"
if $have_compose; then
  sed -i -e '/^DEPLOYOPS_EXPOSURE=/d' -e '/^COMPOSE_FILE=/d' -e '/^LAN_BIND_ADDR=/d' -e 's/^HTTP_PORT=.*/HTTP_PORT=80/' "$compose_dir/.env"
  expect_eq "$(traefik_ports)" "*:443->443 *:80->80" "ports 80 et 443 comme avant"
  expect_eq "$(exposure_of "$compose_dir/.env")" direct "mode lu"
fi

# ---------------------------------------------------------------------------
# Configuration écrite (natif, systemd)

native_dir="$WORK/etc"
mkdir -p "$native_dir"
install -m 0600 "$ROOT/deploy/systemd/deployops.env.example" "$native_dir/deployops.env"
native_env() {
  compose_env "$1" >/dev/null
  write_exposure_native "$native_dir/deployops.env" "$native_dir"
}
nval() { env_get "$native_dir/deployops.env" "$1"; }

section "Natif : réseau local"
native_env lan
expect_eq "$(nval DEPLOYOPS_EXPOSURE)" lan "DEPLOYOPS_EXPOSURE"
expect_eq "$(nval DEPLOYOPS_PUBLIC_URL)" http://192.168.1.28 "DEPLOYOPS_PUBLIC_URL"
expect_eq "$(sed -n 's/^TRAEFIK_PUBLISH=//p' "$native_dir/traefik.env")" "--publish 192.168.1.28:80:80" "ports de Traefik"
[[ ! -e "$native_dir/cloudflared.env" ]] || fail "cloudflared.env en mode lan"
ok

section "Natif : Cloudflare Tunnel, puis direct"
native_env cloudflare-tunnel
expect_eq "$(stat -c %a "$native_dir/cloudflared.env")" 600 "droits de cloudflared.env"
expect_eq "$(cat "$native_dir/cloudflared.env")" "TUNNEL_TOKEN=$DEPLOYOPS_TUNNEL_TOKEN" "jeton"
[[ ! -e "$native_dir/traefik.env" ]] || fail "traefik.env hors du mode lan"
ok
native_env direct
[[ ! -e "$native_dir/cloudflared.env" && ! -e "$native_dir/traefik.env" ]] || fail "fichiers d'un autre mode restés"
ok
expect_eq "$(nval DEPLOYOPS_EXPOSURE)" direct "DEPLOYOPS_EXPOSURE"

section "Unité systemd de Traefik : ports 80 et 443 par défaut"
unit="$ROOT/deploy/systemd/deployops-traefik.service"
grep -q '^Environment="TRAEFIK_PUBLISH=--publish 80:80 --publish 443:443"$' "$unit" || fail "ports par défaut"
grep -q '^EnvironmentFile=-/etc/deployops/traefik.env$' "$unit" || fail "traefik.env facultatif"
# shellcheck disable=SC2016 # texte littéral de l'unité
grep -q ' \$TRAEFIK_PUBLISH ' "$unit" || fail "TRAEFIK_PUBLISH non utilisé (sans accolades : un argument par mot)"
ok

printf '\n%d vérifications réussies.\n' "$passed"
