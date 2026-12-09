#!/usr/bin/env bash
# Contrôle du mode natif (pas de Docker, paquets de la distribution) et de
# l'installation de Docker (repli IPv4, puis paquets de la distribution si
# download.docker.com reste injoignable), sans root ni réseau.
# shellcheck disable=SC2034,SC2154,SC2317,SC2329
set -euo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
# shellcheck source=/dev/null
DEPLOYOPS_INSTALL_LIB=1 source "$root/install.sh"
set +E

passed=0
fail() { printf 'ÉCHEC : %s\n' "$*" >&2; exit 1; }
ok() { passed=$((passed + 1)); }
section() { printf '\n==> %s\n' "$*"; }

section "Mode natif : pas d'invite Docker, pas d'avertissement de construction d'image"
warned=()
warn() { warned+=("$*"); }

mode=native
if docker_install_prompt_applies; then
  fail "le mode natif demande Docker"
fi
ok
warn_compose_image_memory 1000000
((${#warned[@]} == 0)) || fail "avertissement image en mode natif : ${warned[*]}"
ok

mode=compose
# Le client docker de la machine de test ne doit pas compter.
command() {
  if [[ "$1" == -v && "$2" == docker ]]; then return 1; fi
  builtin command "$@"
}
if ! docker_install_prompt_applies; then
  fail "le mode Compose sans docker ne demande pas l'installation"
fi
ok
unset -f command
command() {
  if [[ "$1" == -v && "$2" == docker ]]; then return 0; fi
  builtin command "$@"
}
if docker_install_prompt_applies; then
  fail "le mode Compose avec docker déjà présent redemande l'installation"
fi
ok
unset -f command
warn_compose_image_memory 1000000
[[ "${warned[*]}" == *"construction de l'image"* ]] || fail "avertissement image absent en mode Compose : ${warned[*]}"
ok
warn_compose_image_memory 8000000
((${#warned[@]} == 1)) || fail "avertissement image avec assez de RAM"
ok

section "Paquets natifs manquants, puis installation"
pkglog="$(mktemp)"
trap 'rm -f -- "$pkglog"' EXIT
command() {
  if [[ "$1" == -v ]]; then
    case "$2" in
      psql | redis-server | openssl | setpriv) return 1 ;;
    esac
  fi
  builtin command "$@"
}
systemctl() {
  [[ "$1" == cat ]] && return 1
  return 0
}
missing="$(native_missing_packages | tr '\n' ' ')"
[[ "$missing" == *"postgresql"* && "$missing" == *"redis-server"* && "$missing" == *"openssl"* && "$missing" == *"util-linux"* ]] ||
  fail "paquets manquants inattendus : $missing"
ok

apt-get() { printf '%s\n' "$*" >>"$pkglog"; }
install_native_dependencies
grep -q 'install -y -qq postgresql redis-server openssl util-linux' "$pkglog" ||
  fail "apt n'installe pas les composants natifs : $(cat "$pkglog")"
ok
unset -f command systemctl apt-get

section "Redis : persistance AOF"
redisconf="$(mktemp)"
printf 'appendonly no\n' >"$redisconf"
restarted=0
systemctl() {
  if [[ "$1" == restart && "$2" == redis-server ]]; then restarted=1; fi
  return 0
}
configure_redis_appendonly "$redisconf"
grep -q '^appendonly yes$' "$redisconf" || fail "appendonly non activé : $(cat "$redisconf")"
[[ "$restarted" == 1 ]] || fail "Redis non redémarré"
ok
restarted=0
configure_redis_appendonly "$redisconf"
[[ "$restarted" == 0 ]] || fail "Redis redémarré alors que AOF est déjà actif"
ok
rm -f -- "$redisconf"
unset -f systemctl

section "Dépôt Docker : IPv6 refusée en 2 ms, repli IPv4"
work="$(mktemp -d)"
trap 'rm -rf -- "$work"' EXIT
# Hors de /etc : le test n'est pas root et ne doit pas écrire le dépôt apt.
DOCKER_APT_KEY="$work/keyrings/docker.asc"
DOCKER_APT_LIST="$work/docker.list"
pkglog="$work/apt.log"
: >"$pkglog"
APT_DOCKER_IO=""
APT_COMPOSE_V2=""
APT_COMPOSE=""
APT_COMPOSE_PLUGIN=""
APT_BUILDX=""
APT_BUILDX_PLUGIN=""
APT_UPDATE_FAILS_WHEN_LIST=false
MOCK_DOCKER_VERSION=28.2.2
curl() {
  local dest="" ipv4=false
  while (($#)); do
    if [[ "$1" == -4 ]]; then ipv4=true; fi
    if [[ "$1" == -o ]]; then dest="$2"; shift 2; continue; fi
    shift
  done
  if $ipv4; then
    printf 'gpg-key\n' >"$dest"
    return 0
  fi
  printf '%s\n' "curl: (7) Failed to connect to download.docker.com port 443 after 2 ms: Couldn't connect to server" >&2
  return 7
}
curl_https "https://download.docker.com/linux/ubuntu/gpg" "$work/docker.asc"
[[ "$curl_used_ipv4" == true ]] || fail "le repli IPv4 n'est pas retenu"
[[ "$(cat "$work/docker.asc")" == "gpg-key" ]] || fail "clé non écrite après le repli IPv4"
ok
unset -f curl

apt-cache() {
  [[ "$1" == policy ]] || return 0
  local cand=""
  case "$2" in
    docker.io) cand="$APT_DOCKER_IO" ;;
    docker-compose-v2) cand="$APT_COMPOSE_V2" ;;
    docker-compose) cand="$APT_COMPOSE" ;;
    docker-compose-plugin) cand="$APT_COMPOSE_PLUGIN" ;;
    docker-buildx) cand="$APT_BUILDX" ;;
    docker-buildx-plugin) cand="$APT_BUILDX_PLUGIN" ;;
  esac
  if [[ -z "$cand" ]]; then
    printf '  Candidate: (none)\n'
  else
    printf '  Candidate: %s\n' "$cand"
  fi
}
apt-get() {
  printf '%s\n' "$*" >>"$pkglog"
  if [[ "$APT_UPDATE_FAILS_WHEN_LIST" == true && "$*" == *update* && -f "$DOCKER_APT_LIST" ]]; then
    printf '%s\n' "Err: Could not connect to download.docker.com:443" >&2
    return 1
  fi
  return 0
}
docker() {
  if [[ "$1" == version && "$2" == --format ]]; then
    printf '%s\n' "$MOCK_DOCKER_VERSION"
  elif [[ "$1" == compose && "$2" == version && "${3:-}" == --short ]]; then
    printf '%s\n' v2.29.1
  fi
  return 0
}
systemctl() { return 0; }

reset_apt_log() { : >"$pkglog"; }

section "Dépôt Docker : IPv4 injoignable, paquets de la distribution"
curl() {
  printf '%s\n' "curl: (7) Failed to connect to download.docker.com port 443 after 2 ms: Couldn't connect to server" >&2
  return 7
}
if curl_https "https://download.docker.com/linux/ubuntu/gpg" "$work/missing.asc"; then
  fail "curl_https a réussi alors que les deux familles échouent"
fi
[[ "$curl_https_detail" == *"download.docker.com"* && "$curl_https_detail" == *"connexion IPv4"* ]] ||
  fail "détail d'échec incomplet : $curl_https_detail"
[[ ! -e "$work/missing.asc" ]] || fail "fichier de clé laissé après échec"
ok

APT_DOCKER_IO="28.2.2-0ubuntu1~24.04.1"
APT_COMPOSE_V2="2.37.1+ds1-0ubuntu2"
APT_COMPOSE=""
APT_BUILDX="0.21.3-0ubuntu1"
APT_UPDATE_FAILS_WHEN_LIST=false
MOCK_DOCKER_VERSION=28.2.2
reset_apt_log
warnings_before=${#warned[@]}
# Pas de substitution de commande : warn() doit modifier le tableau du test.
install_docker_engine >"$work/fallback.out" 2>"$work/fallback.err"
out="$(cat "$work/fallback.out")"
[[ "$out" == *"injoignable, y compris en IPv4"* && "$out" == *"paquets de la distribution"* ]] ||
  fail "journal de repli inattendu : $out"
[[ "$out" == *"Installation : docker.io docker-compose-v2 docker-buildx"* ]] ||
  fail "paquets annoncés : $out"
[[ "$(cat "$work/fallback.err")" == *"connexion IPv4"* && "$(cat "$work/fallback.err")" == *"2 ms"* ]] ||
  fail "cause curl absente : $(cat "$work/fallback.err")"
[[ "$(cat "$work/fallback.err")" != *"Puis installez Docker Engine"* ]] ||
  fail "le script demande encore une installation manuelle"
grep -q 'install -y -qq docker.io docker-compose-v2 docker-buildx' "$pkglog" ||
  fail "apt n'installe pas les paquets de la distribution : $(cat "$pkglog")"
if grep -q docker-ce "$pkglog"; then
  fail "dépôt officiel utilisé alors qu'il est injoignable : $(cat "$pkglog")"
fi
[[ ! -e "$DOCKER_APT_LIST" ]] || fail "liste apt du dépôt officiel laissée en place"
((warnings_before == ${#warned[@]})) || fail "avertissement de version alors que docker.io est récent : ${warned[*]}"
ok

section "Dépôt Docker : apt injoignable aussi, même repli, liste retirée"
curl() {
  local dest=""
  while (($#)); do
    if [[ "$1" == -o ]]; then dest="$2"; shift 2; continue; fi
    shift
  done
  printf 'gpg-key\n' >"$dest"
  return 0
}
APT_UPDATE_FAILS_WHEN_LIST=true
reset_apt_log
rm -f -- "$DOCKER_APT_LIST"
install_docker_engine >"$work/apt-fallback.out" 2>"$work/apt-fallback.err"
out="$(cat "$work/apt-fallback.out")"
[[ "$out" == *"paquets de la distribution"* ]] || fail "pas de repli après l'échec apt : $out"
[[ ! -e "$DOCKER_APT_LIST" ]] || fail "docker.list encore présent après l'échec du dépôt"
grep -q 'install -y -qq docker.io docker-compose-v2 docker-buildx' "$pkglog" ||
  fail "apt n'est pas retombé sur la distribution : $(cat "$pkglog")"
if grep -q 'docker-ce ' "$pkglog"; then
  fail "docker-ce installé depuis un dépôt injoignable : $(cat "$pkglog")"
fi
[[ "$(cat "$work/apt-fallback.err")" == *"download.docker.com:443"* ]] ||
  fail "détail apt absent : $(cat "$work/apt-fallback.err")"
ok

section "Dépôt Docker joignable en IPv4 : dépôt officiel, pas docker.io"
curl() {
  local dest="" ipv4=false
  while (($#)); do
    if [[ "$1" == -4 ]]; then ipv4=true; fi
    if [[ "$1" == -o ]]; then dest="$2"; shift 2; continue; fi
    shift
  done
  if $ipv4; then
    printf 'gpg-key\n' >"$dest"
    return 0
  fi
  printf '%s\n' "curl: (7) Failed to connect to download.docker.com port 443 after 2 ms: Couldn't connect to server" >&2
  return 7
}
APT_UPDATE_FAILS_WHEN_LIST=false
reset_apt_log
rm -f -- "$DOCKER_APT_LIST"
warnings_before=${#warned[@]}
install_docker_engine >"$work/official.out" 2>"$work/official.err"
out="$(cat "$work/official.out")"
[[ "$out" == *"joint en IPv4"* && "$out" == *"dépôt officiel"* ]] ||
  fail "dépôt officiel non retenu : $out"
[[ "$out" != *"paquets de la distribution"* ]] || fail "repli distribution alors que l'IPv4 répond : $out"
[[ -s "$DOCKER_APT_LIST" && "$(cat "$DOCKER_APT_LIST")" == *"download.docker.com"* ]] ||
  fail "liste apt officielle absente : $(cat "$DOCKER_APT_LIST" 2>/dev/null || true)"
grep -q 'install -y -qq docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin' "$pkglog" ||
  fail "paquets officiels absents : $(cat "$pkglog")"
if grep -q 'install -y -qq docker.io' "$pkglog"; then
  fail "docker.io installé alors que le dépôt officiel répond : $(cat "$pkglog")"
fi
((warnings_before == ${#warned[@]})) || fail "avertissement inattendu : ${warned[*]}"
ok

section "Paquet de la distribution antérieur à Engine 25 : on le dit, on l'installe quand même"
curl() {
  printf '%s\n' "curl: (7) Failed to connect to download.docker.com port 443 after 1 ms: Could not connect to server" >&2
  return 7
}
APT_DOCKER_IO="20.10.24+dfsg1-1+deb12u1"
APT_COMPOSE_V2=""
APT_COMPOSE="1.29.2-1"
APT_COMPOSE_PLUGIN=""
APT_BUILDX=""
APT_BUILDX_PLUGIN=""
MOCK_DOCKER_VERSION=20.10.24
reset_apt_log
rm -f -- "$DOCKER_APT_LIST"
warnings_before=${#warned[@]}
install_docker_engine >"$work/old.out" 2>"$work/old.err"
out="$(cat "$work/old.out")"
((${#warned[@]} > warnings_before)) || fail "pas d'avertissement pour docker.io 20.10"
[[ "${warned[-1]}" == *"20.10.24"* && "${warned[-1]}" == *"Docker Engine 25"* && "${warned[-1]}" == *"tout de même"* && "${warned[-1]}" == *"injoignable"* ]] ||
  fail "avertissement peu clair : ${warned[-1]}"
[[ "$out" == *"Installation : docker.io"* && "$out" != *"docker-compose"* ]] ||
  fail "Compose 1.x ne doit pas être installé : $out"
last="$(grep 'install -y -qq' "$pkglog" | tail -n 1)"
[[ "$last" == "install -y -qq docker.io" ]] || fail "paquet installé : $last"
[[ "$out" == *"20.10.24"* && "$out" == *"paquets de la distribution"* ]] ||
  fail "installation ancienne non menée : $out"
ok

section "Choix des paquets : Ubuntu, Debian récent, Debian ancien"
APT_DOCKER_IO="28.2.2-0ubuntu1~24.04.1"
APT_COMPOSE_V2="2.37.1+ds1-0ubuntu2"
APT_COMPOSE=""
APT_BUILDX="0.21.3-0ubuntu1"
got="$(docker_distro_packages | tr '\n' ' ')"
[[ "$got" == "docker.io docker-compose-v2 docker-buildx " ]] || fail "Ubuntu : $got"
ok
APT_DOCKER_IO="26.1.5+dfsg1-9+b4"
APT_COMPOSE_V2=""
APT_COMPOSE="2.26.1-4"
APT_BUILDX="0.13.1+ds1-3"
got="$(docker_distro_packages | tr '\n' ' ')"
[[ "$got" == "docker.io docker-compose docker-buildx " ]] || fail "Debian récent : $got"
ok
APT_DOCKER_IO="20.10.24+dfsg1-1+deb12u1"
APT_COMPOSE="1.29.2-1"
APT_BUILDX=""
got="$(docker_distro_packages | tr '\n' ' ')"
[[ "$got" == "docker.io " ]] || fail "Debian ancien : $got"
ok
APT_DOCKER_IO=""
if (install_docker_from_distro) >"$work/missing-pkg.out" 2>"$work/missing-pkg.err"; then
  fail "docker.io absent : le repli a réussi"
fi
[[ "$(cat "$work/missing-pkg.err")" == *"docker.io"* && "$(cat "$work/missing-pkg.err")" == *"introuvable"* ]] ||
  fail "message d'absence : $(cat "$work/missing-pkg.err")"
ok

section "Contrôle de version inchangé : Engine 25+ reste exigé"
if (
  docker_distro_fallback=false
  docker() {
    if [[ "$1" == version && "$2" == --format ]]; then
      printf '20.10.24\n'
      return 0
    fi
    if [[ "$1" == compose && "$2" == version && "${3:-}" == --short ]]; then
      printf 'v2.29.1\n'
      return 0
    fi
    return 0
  }
  verify_docker_toolchain
) >"$work/old-engine.out" 2>"$work/old-engine.err"; then
  fail "Docker 20.10.24 accepté"
fi
[[ "$(cat "$work/old-engine.err")" == *"20.10.24"* && "$(cat "$work/old-engine.err")" == *"25"* ]] ||
  fail "refus de version peu clair : $(cat "$work/old-engine.err")"
[[ "$(cat "$work/old-engine.err")" != *"inchangée"* ]] ||
  fail "le refus standard mentionne le repli : $(cat "$work/old-engine.err")"
ok
if (
  docker_distro_fallback=true
  docker() {
    if [[ "$1" == version && "$2" == --format ]]; then
      printf '20.10.24\n'
      return 0
    fi
    return 0
  }
  verify_docker_toolchain
) >"$work/old-distro.out" 2>"$work/old-distro.err"; then
  fail "Docker 20.10.24 de la distribution accepté"
fi
[[ "$(cat "$work/old-distro.err")" == *"25"* && "$(cat "$work/old-distro.err")" == *"injoignable"* && "$(cat "$work/old-distro.err")" == *"inchangée"* ]] ||
  fail "refus après repli peu clair : $(cat "$work/old-distro.err")"
ok
if ! (
  docker() {
    if [[ "$1" == version && "$2" == --format ]]; then
      printf '28.2.2\n'
      return 0
    fi
    if [[ "$1" == compose && "$2" == version && "${3:-}" == --short ]]; then
      printf 'v2.29.1\n'
      return 0
    fi
    return 0
  }
  verify_docker_toolchain
) >"$work/new-engine.out" 2>"$work/new-engine.err"; then
  fail "Docker 28 refusé : $(cat "$work/new-engine.err")"
fi
ok
unset -f curl apt-get apt-cache docker systemctl reset_apt_log

[[ "$(https_host "https://go.dev/dl/go.tgz")" == go.dev ]] || fail "hôte d'une URL"
ok
[[ "$(apt_upstream_version '20.10.24+dfsg1-1+deb12u1')" == 20.10.24 ]] || fail "version Debian 12"
ok
[[ "$(apt_upstream_version '28.2.2-0ubuntu1~24.04.1')" == 28.2.2 ]] || fail "version Ubuntu"
ok
[[ "$(apt_upstream_version '5:26.1.5+dfsg1-9')" == 26.1.5 ]] || fail "version avec époque"
ok
if apt_upstream_version '(none)'; then
  fail "candidat absent accepté"
fi
ok
version_at_least "1.26.11" "1.26.11"
ok
version_at_least "1.26.12" "1.26.11"
ok
if version_at_least "1.22.0" "1.26.11"; then
  fail "1.22 accepté à la place de 1.26"
fi
ok
if version_at_least "" "1.26.11"; then
  fail "version vide acceptée"
fi
ok
if version_at_least "20.10.24" 25; then
  fail "20.10 acceptée comme Engine 25"
fi
ok
version_at_least "26.1.5" 25
ok
version_at_least "28.2.2" 25
ok

printf '\n%d vérifications réussies.\n' "$passed"
