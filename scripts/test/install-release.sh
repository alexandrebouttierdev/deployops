#!/usr/bin/env bash
# Vérifie la sélection de version et, avec un SHA, le téléchargement GitHub.
set -euo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf -- "${tmp:?}"' EXIT
# shellcheck source=/dev/null
DEPLOYOPS_INSTALL_LIB=1 source "$root/install.sh"

if [[ $# -eq 1 ]]; then
  # Ne comparez que des fichiers texte dont l'archive conserve les octets.
  download_install_source "$1" "$tmp"
  cmp "$root/install.sh" "$tmp/src/install.sh"
  cmp "$root/Dockerfile" "$tmp/src/Dockerfile"
  printf 'Archive du commit %s vérifiée.\n' "$1"
  exit
fi

expect_failure() {
  local expected="$1"
  local output
  if output="$(select_install_version "" "$tmp/release.json" 2>&1)"; then
    printf 'La sélection devait échouer, résultat : %s\n' "$output" >&2
    exit 1
  fi
  [[ "$output" == *"$expected"* ]] || { printf '%s\n' "$output" >&2; exit 1; }
}

fetch() {
  if [[ "${*: -1}" == "$API/releases?per_page=1" ]]; then
    printf '[]\n' > "$tmp/release.json"
    return "$list_exit"
  fi
  [[ "${*: -1}" == "$API/releases/latest" ]] || return 1
  printf '%s\n' "$body" > "$tmp/release.json"
  printf '%s' "$http_status"
  return "$curl_exit"
}

body='{"tag_name": "v1.0.0"}' http_status=200 curl_exit=0
[[ "$(select_install_version "" "$tmp/release.json")" == v1.0.0 ]]

body='{"message":"Not Found"}' http_status=404 curl_exit=22 list_exit=0
[[ "$(select_install_version "" "$tmp/release.json")" == dev ]]
list_exit=22
expect_failure 'impossible de confirmer'

http_status=503 curl_exit=22
expect_failure 'HTTP 503'
http_status=000 curl_exit=6
expect_failure 'HTTP 000'
body='{"message":"unexpected"}' http_status=200 curl_exit=0
expect_failure 'réponse GitHub inattendue'

fetch() { printf 'La version explicite ne doit pas interroger GitHub.\n' >&2; return 1; }
[[ "$(select_install_version "v1.1.0" "$tmp/release.json")" == v1.1.0 ]]
printf 'Sélection de la version vérifiée.\n'
