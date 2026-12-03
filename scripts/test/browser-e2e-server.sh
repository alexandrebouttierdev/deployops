#!/usr/bin/env bash
# Serveur des tests navigateur (web/e2e, Playwright) : API compilée servant
# l'interface construite, sur une base de test VIDÉE à chaque lancement.
# Lancé par web/playwright.config.ts ; ne pas l'utiliser sur une vraie base.
#
# Requiert DEPLOYOPS_TEST_DATABASE_URL (la base des tests d'intégration,
# déjà remise à zéro par ceux-ci), Redis sur 127.0.0.1:6379, Go, pnpm, psql
# et openssl.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
: "${DEPLOYOPS_TEST_DATABASE_URL:?à définir (base des tests d intégration)}"
BIN="$ROOT/var/e2e/deployops-api"
PORT="${DEPLOYOPS_E2E_PORT:-18090}"

# Seules les variables ci-dessous configurent l'API : rien du .env de
# développement (exporté par le Makefile) ne doit s'y mêler.
db="$DEPLOYOPS_TEST_DATABASE_URL"
while read -r var; do unset "$var"; done < <(compgen -e | grep '^DEPLOYOPS_' | grep -v '^DEPLOYOPS_E2E_')

mkdir -p "$ROOT/var/e2e"
(cd "$ROOT" && CGO_ENABLED=0 go build -o "$BIN" ./cmd/api)
(cd "$ROOT/web" && pnpm build >/dev/null)

# Certificat des faux services HTTPS (web/e2e/fakes.ts, lancés après ce
# serveur) : seule autorité reconnue par l'API, qui garde ainsi les mêmes
# exigences HTTPS qu'en production.
TLS="$ROOT/var/e2e/tls"
mkdir -p "$TLS"
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 2 \
  -subj /CN=127.0.0.1 -addext subjectAltName=IP:127.0.0.1 \
  -keyout "$TLS/key.pem" -out "$TLS/cert.pem" 2>/dev/null
export SSL_CERT_FILE="$TLS/cert.pem"

psql "$db" -q -v ON_ERROR_STOP=1 -c 'SET client_min_messages = warning' -c 'DROP SCHEMA public CASCADE' -c 'CREATE SCHEMA public'

export DEPLOYOPS_DATABASE_URL="$db"
export DEPLOYOPS_REDIS_ADDR=127.0.0.1:6379
export DEPLOYOPS_REDIS_DB=14
DEPLOYOPS_ENCRYPTION_KEY="$("$BIN" generate-encryption-key)"
export DEPLOYOPS_ENCRYPTION_KEY
export DEPLOYOPS_API_ADDR="127.0.0.1:$PORT"
export DEPLOYOPS_PUBLIC_URL="http://127.0.0.1:$PORT"
export DEPLOYOPS_WEB_DIR="$ROOT/web/dist"
export DEPLOYOPS_SESSION_COOKIE_SECURE=false
export DEPLOYOPS_DATA_DIR="$ROOT/var/e2e/data"
export DEPLOYOPS_LOG_LEVEL=warn

"$BIN" migrate >/dev/null
printf '%s\n%s\n' "$DEPLOYOPS_E2E_ADMIN_PASSWORD" "$DEPLOYOPS_E2E_ADMIN_PASSWORD" |
  "$BIN" create-admin --email "${DEPLOYOPS_E2E_ADMIN_EMAIL:-admin@example.com}" >/dev/null
exec "$BIN"
