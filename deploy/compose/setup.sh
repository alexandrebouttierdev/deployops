#!/usr/bin/env bash
# Prépare une installation Docker Compose de DeployOps (ADR-014). Idempotent :
# ne remplace jamais une valeur déjà définie dans .env.
#   - crée .env depuis env.example (permissions 600) s'il n'existe pas ;
#   - génère les secrets vides (mots de passe, clé de chiffrement) ;
#   - renseigne DOCKER_GID ;
#   - crée le répertoire de données, propriété de l'UID 10001 des conteneurs.
# À lancer en root depuis le répertoire d'installation (/opt/deployops).
set -euo pipefail
cd "$(dirname "$0")"

UID_GID=10001:10001

if [[ ! -e .env ]]; then
  install -m 0600 env.example .env
  echo ".env créé depuis env.example."
fi
chmod 600 .env

# value KEY : valeur de KEY dans .env (vide si absente).
value() { sed -n "s/^$1=//p" .env | tail -n 1; }
# set_if_empty KEY VALEUR : définit KEY si elle est vide ou absente.
set_if_empty() {
  if [[ -n "$(value "$1")" ]]; then
    return
  fi
  if grep -q "^$1=" .env; then
    sed -i "s|^$1=.*|$1=$2|" .env
  else
    printf '%s=%s\n' "$1" "$2" >> .env
  fi
  echo "$1 renseignée."
}

set_if_empty POSTGRES_PASSWORD "$(openssl rand -hex 24)"
set_if_empty DEPLOYOPS_REDIS_PASSWORD "$(openssl rand -hex 24)"
set_if_empty DOCKER_GID "$(stat -c %g /var/run/docker.sock)"
if [[ -z "$(value DEPLOYOPS_ENCRYPTION_KEY)" ]]; then
  image="$(value DEPLOYOPS_IMAGE)"
  set_if_empty DEPLOYOPS_ENCRYPTION_KEY "$(docker run --rm --network none "${image:-deployops:local}" deployops-api generate-encryption-key)"
  echo "IMPORTANT : sauvegardez DEPLOYOPS_ENCRYPTION_KEY hors du serveur (docs/installation/backup.md)."
fi

data="$(value DEPLOYOPS_DATA_DIR)"
data="${data:-/var/lib/deployops}"
install -d -o "${UID_GID%:*}" -g "${UID_GID#*:}" -m 0750 \
  "$data" "$data/traefik" "$data/traefik/dynamic" "$data/traefik/certs" "$data/traefik/last-valid" "$data/traefik/staging"
install -d -o "${UID_GID%:*}" -g "${UID_GID#*:}" -m 0700 "$data/traefik-acme"
echo "Répertoire de données prêt : $data"

# Valeurs à compléter selon le mode d'exposition (ADR-016, ADR-017).
required=(DEPLOYOPS_PUBLIC_URL DEPLOYOPS_PUBLIC_IPV4)
case "$(value DEPLOYOPS_EXPOSURE)" in
  cloudflare-tunnel)
    required=(DEPLOYOPS_PUBLIC_URL CLOUDFLARE_TUNNEL_TOKEN)
    if [[ "$(value COMPOSE_PROFILES)" != *tunnel* ]]; then
      echo "À compléter dans .env : COMPOSE_PROFILES=tunnel (démarre cloudflared)" >&2
    fi
    ;;
  lan)
    required=(DEPLOYOPS_PUBLIC_URL LAN_BIND_ADDR)
    if [[ "$(value COMPOSE_FILE)" != *compose.lan.yaml* ]]; then
      echo "À compléter dans .env : COMPOSE_FILE=$PWD/compose.yaml:$PWD/compose.lan.yaml (port HTTP sur le réseau local seulement)" >&2
    fi
    ;;
esac
for key in "${required[@]}"; do
  if [[ -z "$(value "$key")" || "$(value "$key")" == *example.com* ]]; then
    echo "À compléter dans .env : $key" >&2
  fi
done
