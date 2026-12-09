#!/usr/bin/env bash
# Contrôle du mode natif (pas de Docker, paquets de la distribution) et du
# téléchargement du dépôt Docker (repli IPv4), sans root ni réseau.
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

section "Dépôt Docker : IPv4 injoignable aussi, erreur explicite"
curl() {
  printf '%s\n' "curl: (7) Failed to connect to download.docker.com port 443 after 2 ms: Couldn't connect to server" >&2
  return 7
}
if curl_https "https://download.docker.com/linux/ubuntu/gpg" "$work/missing.asc"; then
  fail "curl_https a réussi alors que les deux familles échouent"
fi
[[ "$curl_https_detail" == *"download.docker.com"* && "$curl_https_detail" == *"connexion IPv4"* ]] ||
  fail "détail d'échec incomplet : $curl_https_detail"
msg="$(docker_fetch_failed "https://download.docker.com/linux/ubuntu/gpg")"
[[ "$msg" == *"download.docker.com:443"* && "$msg" == *"IPv4"* && "$msg" == *"2 ms"* ]] ||
  fail "message Docker inattendu : $msg"
[[ ! -e "$work/missing.asc" ]] || fail "fichier de clé laissé après échec"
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

printf '\n%d vérifications réussies.\n' "$passed"
