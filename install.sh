#!/usr/bin/env bash
# Installe ou met à jour DeployOps sur un serveur Linux (ADR-014).
#
#   curl -fsSL https://alexandrebouttierdev.github.io/deployops/install.sh | sudo bash
#
# Deux modes :
#   compose (défaut) : tout tourne dans le projet Docker Compose « deployops »
#                      (/opt/deployops) : PostgreSQL, Redis, BuildKit, Traefik,
#                      API et Worker ;
#   native           : API et Worker en services systemd, PostgreSQL et Redis
#                      de la distribution (Debian, Ubuntu). Docker reste requis :
#                      Traefik, BuildKit et les applications déployées sont des
#                      conteneurs.
#
# L'image est construite sur le serveur à partir du code source de la version
# choisie (dernière release, sinon la branche de développement), à un commit
# exact. Relancé sur un serveur déjà installé, le script met DeployOps à jour :
# sauvegarde d'abord, configuration et secrets conservés. Options : --help.
set -Eeuo pipefail
umask 022

readonly REPO="alexandrebouttierdev/deployops"
readonly API="https://api.github.com/repos/$REPO"
readonly COMPOSE_DIR=/opt/deployops
readonly ETC_DIR=/etc/deployops
readonly NATIVE_ENV="$ETC_DIR/deployops.env"
readonly DATA_DIR=/var/lib/deployops
readonly SHARE_DIR=/usr/local/share/deployops
readonly UNITS=(deployops-buildkitd deployops-traefik deployops-api deployops-worker)

usage() {
  cat <<'EOF'
Installe ou met à jour DeployOps.

  curl -fsSL https://alexandrebouttierdev.github.io/deployops/install.sh | sudo bash
  curl -fsSL https://alexandrebouttierdev.github.io/deployops/install.sh | sudo bash -s -- [options]

Options (sans elles, le script pose les questions nécessaires) :
  --mode compose|native   Docker Compose (défaut) ou services systemd natifs
  --url URL               adresse de la console, https://deploy.example.com
  --ipv4 IP / --ipv6 IP   adresses publiques du serveur (détectées si possible)
  --tunnel                exposition par Cloudflare Tunnel (homelab, aucun port
                          ouvert) ; jeton dans DEPLOYOPS_TUNNEL_TOKEN ou demandé
  --admin-email EMAIL     administrateur initial ; mot de passe demandé, ou lu
                          dans DEPLOYOPS_ADMIN_PASSWORD
  --acme-email EMAIL      contact Let's Encrypt
  --acme-ca URL           autre autorité ACME pour la console (ex. staging)
  --version REF           release (v1.2.0), branche ou commit à installer
  --image IMAGE           image DeployOps existante (avec --source)
  --source DIR            copie locale du dépôt plutôt que téléchargée
  --install-docker        installe Docker Engine s'il manque (Debian, Ubuntu)
  -y, --yes               aucune question : les options suffisent
  -h, --help              cette aide

Relancé sur un serveur déjà installé, le script met DeployOps à jour : il
sauvegarde d'abord et conserve la configuration et les secrets.
EOF
}

# ------------------------------------------------------------------ Affichage

if [[ -t 1 && -z "${NO_COLOR:-}" ]]; then
  bold=$'\033[1m' dim=$'\033[2m' green=$'\033[1;32m' yellow=$'\033[1;33m' red=$'\033[1;31m' teal=$'\033[36m' reset=$'\033[0m'
else
  bold="" dim="" green="" yellow="" red="" teal="" reset=""
fi
step() { printf '\n%s==>%s %s%s%s\n' "$teal" "$reset" "$bold" "$*" "$reset"; }
log() { printf '    %s\n' "$*"; }
warn() { printf '%s[DeployOps] Attention :%s %s\n' "$yellow" "$reset" "$*" >&2; }
die() { printf '%s[DeployOps] ERREUR :%s %s\n' "$red" "$reset" "$*" >&2; exit 1; }

# ------------------------------------------------------------------ Questions

# Le script est souvent lu depuis un tube (curl | bash) : les réponses
# viennent du terminal, jamais de l'entrée standard.
interactive=false
# ask VARIABLE QUESTION [DÉFAUT]
ask() {
  local answer=""
  $interactive || return 0
  if [[ -n "${3:-}" ]]; then
    read -r -p "    $2 [$3] : " answer </dev/tty || true
    printf -v "$1" '%s' "${answer:-$3}"
  else
    read -r -p "    $2 : " answer </dev/tty || true
    printf -v "$1" '%s' "$answer"
  fi
}
# confirm QUESTION : vrai si oui (réponse par défaut : oui).
confirm() {
  local answer=""
  read -r -p "    $1 [O/n] : " answer </dev/tty || true
  [[ -z "$answer" || "$answer" =~ ^[oOyY] ]]
}

# ------------------------------------------------------------------ Outils

need() { command -v "$1" >/dev/null 2>&1 || die "commande requise absente : $1"; }
fetch() { curl --proto '=https' --tlsv1.2 -fsSL --retry 3 "$@"; }

# env_get FICHIER CLÉ : valeur de CLÉ (dernière occurrence).
env_get() { sed -n "s/^$2=//p" "$1" | tail -n 1; }
# env_set FICHIER CLÉ VALEUR : remplace CLÉ (ou sa ligne commentée « # CLÉ= »)
# ou l'ajoute. La valeur est écrite telle quelle, même avec / & ou |.
env_set() {
  local file="$1" key="$2" value="$3" out
  out="$(mktemp "$file.XXXXXX")"
  KEY="$key" VALUE="$value" awk '
    BEGIN { k = ENVIRON["KEY"]; v = ENVIRON["VALUE"] }
    !done && (index($0, k "=") == 1 || $0 ~ ("^# *" k "=")) { print k "=" v; done = 1; next }
    index($0, k "=") == 1 { next }
    { print }
    END { if (!done) print k "=" v }
  ' "$file" >"$out"
  chmod --reference="$file" "$out"
  chown --reference="$file" "$out"
  mv "$out" "$file"
}

is_private_ipv4() {
  [[ "$1" =~ ^(10\.|127\.|169\.254\.|192\.168\.|172\.(1[6-9]|2[0-9]|3[01])\.|100\.(6[4-9]|[7-9][0-9]|1[01][0-9]|12[0-7])\.) ]]
}
# route_src -4|-6 DESTINATION : adresse source de la route vers DESTINATION.
route_src() {
  command -v ip >/dev/null 2>&1 || return 0
  ip "$1" route get "$2" 2>/dev/null | awk '{ for (i = 1; i < NF; i++) if ($i == "src") { print $(i + 1); exit } }'
}

# wait_for DESCRIPTION SECONDES COMMANDE… : réessaie COMMANDE toutes les 2 s.
wait_for() {
  local what="$1" limit="$2" i
  shift 2
  for ((i = 0; i < limit; i += 2)); do
    "$@" >/dev/null 2>&1 && return 0
    sleep 2
  done
  die "$what : délai de ${limit} s dépassé"
}
http_ok() { curl -sf --noproxy '*' -o /dev/null "$1"; }
# quietly LOG COMMANDE… : sortie dans LOG, affichée (fin) seulement en cas d'échec.
quietly() {
  local out="$1"
  shift
  if ! "$@" >"$out" 2>&1; then
    tail -n 40 "$out" | sed 's/^/    | /' >&2
    return 1
  fi
}

# insert_ca_server FICHIER URL : autorité ACME de la console dans traefik.yaml.
insert_ca_server() {
  sed -i "s|      tlsChallenge: {}|      tlsChallenge: {}\n      caServer: $2|" "$1"
}

# ------------------------------------------------------------------ Docker

install_docker_engine() {
  [[ -r /etc/os-release ]] || die "distribution inconnue : installez Docker Engine (https://docs.docker.com/engine/install/)"
  local distro codename
  os_field() { sed -n "s/^$1=//p" /etc/os-release | tr -d '"' | head -n 1; }
  distro="$(os_field ID)"
  codename="$(os_field VERSION_CODENAME)"
  case "$distro" in
    debian) ;;
    ubuntu) codename="$(os_field UBUNTU_CODENAME)"; codename="${codename:-$(os_field VERSION_CODENAME)}" ;;
    *) die "installation automatique de Docker limitée à Debian et Ubuntu : https://docs.docker.com/engine/install/" ;;
  esac
  [[ -n "$codename" ]] || die "version de $distro inconnue"
  step "Installation de Docker Engine (dépôt officiel de Docker)"
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -qq
  apt-get install -y -qq ca-certificates curl >/dev/null
  install -d -m 0755 /etc/apt/keyrings
  fetch "https://download.docker.com/linux/$distro/gpg" -o /etc/apt/keyrings/docker.asc
  chmod a+r /etc/apt/keyrings/docker.asc
  printf 'deb [arch=%s signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/%s %s stable\n' \
    "$(dpkg --print-architecture)" "$distro" "$codename" >/etc/apt/sources.list.d/docker.list
  apt-get update -qq
  apt-get install -y -qq docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin >/dev/null
  systemctl enable --now docker >/dev/null 2>&1
  log "Docker $(docker version --format '{{.Server.Version}}') installé."
}

# Commit exact de REF (release, branche ou commit), via l'API GitHub.
resolve_commit() {
  fetch -H 'Accept: application/vnd.github.sha' "$API/commits/$1" 2>/dev/null
}

# ------------------------------------------------------------------ Mode Docker Compose

compose_install() {
  local env="$COMPOSE_DIR/.env"
  dc() { docker compose --project-directory "$COMPOSE_DIR" "$@"; }

  if [[ -n "$existing" ]]; then
    step "Sauvegarde avant mise à jour"
    quietly "$tmp/backup.log" dc up -d --wait postgres || die "PostgreSQL ne démarre pas"
    quietly "$tmp/backup.log" "$COMPOSE_DIR/backup.sh" backup || die "la sauvegarde a échoué : mise à jour annulée"
    log "Archive dans /var/backups/deployops."
  fi

  step "Fichiers d'installation ($COMPOSE_DIR)"
  install -d -m 0750 "$COMPOSE_DIR"
  install -m 0644 "$src/deploy/compose/compose.yaml" "$src/deploy/compose/traefik.yaml" "$src/deploy/compose/env.example" "$COMPOSE_DIR/"
  install -m 0755 "$src/deploy/compose/setup.sh" "$src/deploy/backup.sh" "$COMPOSE_DIR/"
  if [[ -n "$acme_ca" ]]; then
    insert_ca_server "$COMPOSE_DIR/traefik.yaml" "$acme_ca"
  fi

  if [[ -z "$existing" ]]; then
    install -m 0600 "$COMPOSE_DIR/env.example" "$env"
    env_set "$env" DEPLOYOPS_PUBLIC_URL "$url"
    env_set "$env" DEPLOYOPS_PUBLIC_IPV4 "$ipv4"
    env_set "$env" DEPLOYOPS_PUBLIC_IPV6 "$ipv6"
    env_set "$env" DEPLOYOPS_ACME_EMAIL "$acme_email"
    if $tunnel; then
      env_set "$env" DEPLOYOPS_EXPOSURE cloudflare-tunnel
      env_set "$env" CLOUDFLARE_TUNNEL_TOKEN "$tunnel_token"
      env_set "$env" COMPOSE_PROFILES tunnel
    fi
  fi
  env_set "$env" DEPLOYOPS_IMAGE "$image"
  # Mots de passe, clé de chiffrement, groupe Docker, répertoire de données.
  "$COMPOSE_DIR/setup.sh" 2>&1 | sed 's/^/    /'

  step "Démarrage (migrations, puis API et Worker)"
  if ! quietly "$tmp/up.log" dc up -d --wait --remove-orphans; then
    dc ps -a >&2 || true
    die "les services n'ont pas démarré : sudo docker compose --project-directory $COMPOSE_DIR logs (docs/installation/docker-compose.md#diagnostic)"
  fi
  log "Services en marche."

  if [[ -z "$existing" && -n "$admin_email" ]]; then
    step "Administrateur $admin_email"
    if [[ -n "$admin_password" ]]; then
      printf '%s\n' "$admin_password" | dc run --rm -T --no-deps api deployops-api create-admin --email "$admin_email" 2>&1 | sed -e '/^ *Container /d' -e 's/^/    /'
    elif $interactive; then
      dc run --rm --no-deps api deployops-api create-admin --email "$admin_email" </dev/tty
    else
      admin_later="sudo docker compose --project-directory $COMPOSE_DIR run --rm --no-deps api deployops-api create-admin --email $admin_email"
    fi
  fi
}

# ------------------------------------------------------------------ Mode natif (systemd)

native_install() {
  local pw="" key id api_addr
  export DEBIAN_FRONTEND=noninteractive

  if [[ -n "$existing" ]]; then
    step "Sauvegarde avant mise à jour"
    install -m 0755 "$src/deploy/backup.sh" /usr/local/bin/deployops-backup
    quietly "$tmp/backup.log" env DEPLOYOPS_MODE=native deployops-backup backup || die "la sauvegarde a échoué : mise à jour annulée"
    log "Archive dans /var/backups/deployops."
  else
    step "PostgreSQL et Redis (paquets de la distribution)"
    apt-get update -qq
    apt-get install -y -qq postgresql redis-server openssl >/dev/null
    systemctl enable --now postgresql redis-server >/dev/null 2>&1
    # Persistance de Redis : les tâches en attente survivent à un redémarrage.
    if [[ -f /etc/redis/redis.conf ]] && ! grep -q '^appendonly yes' /etc/redis/redis.conf; then
      sed -i 's/^appendonly no/appendonly yes/' /etc/redis/redis.conf
      grep -q '^appendonly yes' /etc/redis/redis.conf || echo 'appendonly yes' >>/etc/redis/redis.conf
      systemctl restart redis-server
    fi
    wait_for "PostgreSQL" 60 runuser -u postgres -- psql -qAtc 'SELECT 1'
    # Le mot de passe n'apparaît que dans deployops.env (0600, root).
    pw="$(openssl rand -hex 24)"
    if [[ "$(runuser -u postgres -- psql -qAtc "SELECT 1 FROM pg_roles WHERE rolname = 'deployops'")" == 1 ]]; then
      runuser -u postgres -- psql -q -c "ALTER ROLE deployops LOGIN PASSWORD '$pw'" >/dev/null
    else
      runuser -u postgres -- psql -q -c "CREATE ROLE deployops LOGIN PASSWORD '$pw'" >/dev/null
    fi
    if [[ "$(runuser -u postgres -- psql -qAtc "SELECT 1 FROM pg_database WHERE datname = 'deployops'")" != 1 ]]; then
      runuser -u postgres -- psql -q -c "CREATE DATABASE deployops OWNER deployops" >/dev/null
    fi
    log "Base « deployops » prête."
  fi

  step "Binaires et interface web (extraits de $image)"
  id="$(docker create "$image")"
  docker cp "$id:/usr/local/bin/deployops-api" "$tmp/deployops-api"
  docker cp "$id:/usr/local/bin/deployops-worker" "$tmp/deployops-worker"
  docker cp "$id:/usr/share/deployops/web" "$tmp/web"
  docker rm "$id" >/dev/null
  [[ -f "$tmp/web/index.html" ]] || die "interface web absente de l'image $image"
  install -m 0755 "$tmp/deployops-api" "$tmp/deployops-worker" /usr/local/bin/
  install -m 0755 "$src/deploy/backup.sh" /usr/local/bin/deployops-backup
  # Remplacement de l'interface : la nouvelle à côté, puis échange.
  install -d -m 0755 "$SHARE_DIR"
  if [[ -d "$SHARE_DIR/web" ]]; then
    mv "$SHARE_DIR/web" "$tmp/web.old"
  fi
  mv "$tmp/web" "$SHARE_DIR/web"
  chown -R root:root "$SHARE_DIR/web"
  chmod -R u=rwX,go=rX "$SHARE_DIR/web"

  step "Utilisateur, configuration et données"
  # UID/GID 10001, partagés avec le conteneur Traefik qui lit les clés privées.
  if ! getent group deployops >/dev/null; then
    if getent group 10001 >/dev/null; then
      die "le GID 10001 est déjà pris : il est réservé à DeployOps (docs/installation/native.md)"
    fi
    groupadd --system --gid 10001 deployops
  fi
  if ! getent passwd deployops >/dev/null; then
    if getent passwd 10001 >/dev/null; then
      die "l'UID 10001 est déjà pris : il est réservé à DeployOps (docs/installation/native.md)"
    fi
    useradd --system --uid 10001 --gid deployops --home-dir "$DATA_DIR" --shell /usr/sbin/nologin deployops
  fi
  install -d -o deployops -g deployops -m 0750 "$DATA_DIR" "$DATA_DIR/traefik" \
    "$DATA_DIR/traefik/dynamic" "$DATA_DIR/traefik/certs" "$DATA_DIR/traefik/last-valid" "$DATA_DIR/traefik/staging"
  install -d -o deployops -g deployops -m 0700 "$DATA_DIR/traefik-acme"
  install -d -m 0750 "$ETC_DIR"
  install -m 0644 "$src/deploy/compose/traefik.yaml" "$ETC_DIR/traefik.yaml"
  if [[ -n "$acme_ca" ]]; then
    insert_ca_server "$ETC_DIR/traefik.yaml" "$acme_ca"
  fi

  if [[ -z "$existing" ]]; then
    install -m 0600 "$src/deploy/systemd/deployops.env.example" "$NATIVE_ENV"
    key="$(deployops-api generate-encryption-key)"
    env_set "$NATIVE_ENV" DEPLOYOPS_DATABASE_URL "postgres://deployops:$pw@127.0.0.1:5432/deployops?sslmode=disable"
    env_set "$NATIVE_ENV" DEPLOYOPS_ENCRYPTION_KEY "$key"
    env_set "$NATIVE_ENV" DEPLOYOPS_PUBLIC_URL "$url"
    env_set "$NATIVE_ENV" DEPLOYOPS_PUBLIC_IPV4 "$ipv4"
    env_set "$NATIVE_ENV" DEPLOYOPS_PUBLIC_IPV6 "$ipv6"
    env_set "$NATIVE_ENV" DEPLOYOPS_ACME_EMAIL "$acme_email"
    if $tunnel; then
      env_set "$NATIVE_ENV" DEPLOYOPS_EXPOSURE cloudflare-tunnel
      install -m 0600 /dev/null "$ETC_DIR/cloudflared.env"
      printf 'TUNNEL_TOKEN=%s\n' "$tunnel_token" >"$ETC_DIR/cloudflared.env"
    fi
    log "Configuration : $NATIVE_ENV (0600, root)."
  fi

  step "Services systemd"
  install -m 0644 "$src"/deploy/systemd/*.service /etc/systemd/system/
  systemctl daemon-reload
  local units=("${UNITS[@]}")
  if [[ -f "$ETC_DIR/cloudflared.env" ]]; then
    units+=(deployops-cloudflared)
  fi
  systemctl enable --quiet "${units[@]}"
  if [[ -n "$existing" ]]; then
    systemctl restart "${units[@]}"
  else
    systemctl start "${units[@]}"
  fi
  api_addr="$(env_get "$NATIVE_ENV" DEPLOYOPS_API_ADDR)"
  if ! (wait_for "API" 180 http_ok "http://${api_addr:-172.31.250.1:8080}/ready"); then
    systemctl --no-pager status "${units[@]}" >&2 || true
    die "l'API ne répond pas (journalctl -u deployops-api -e)"
  fi
  log "Services en marche."

  if [[ -z "$existing" && -n "$admin_email" ]]; then
    step "Administrateur $admin_email"
    # deployops.env n'est lisible que par root : il est lu en root, puis
    # create-admin tourne sous l'utilisateur deployops.
    # shellcheck disable=SC2016 # développé par sh -c, pas ici
    local run=(sh -c 'set -a; . "$0"; exec setpriv --reuid deployops --regid deployops --init-groups deployops-api create-admin --email "$1"' "$NATIVE_ENV" "$admin_email")
    if [[ -n "$admin_password" ]]; then
      printf '%s\n' "$admin_password" | "${run[@]}" 2>&1 | sed 's/^/    /'
    elif $interactive; then
      "${run[@]}" </dev/tty
    else
      admin_later="sudo sh -c 'set -a; . $NATIVE_ENV; exec setpriv --reuid deployops --regid deployops --init-groups deployops-api create-admin --email $admin_email'"
    fi
  fi
}

# ------------------------------------------------------------------ Récapitulatif

summary() {
  local config console exposure address
  if [[ "$mode" == compose ]]; then config="$COMPOSE_DIR/.env"; else config="$NATIVE_ENV"; fi
  console="$(env_get "$config" DEPLOYOPS_PUBLIC_URL)"
  exposure="$(env_get "$config" DEPLOYOPS_EXPOSURE)"
  address="$(env_get "$config" DEPLOYOPS_PUBLIC_IPV4)"
  if [[ -n "$(env_get "$config" DEPLOYOPS_PUBLIC_IPV6)" ]]; then
    address="${address:+$address et }$(env_get "$config" DEPLOYOPS_PUBLIC_IPV6)"
  fi

  printf '\n%s' "$green"
  cat <<'EOF'
     ____             __              ____
    / __ \___  ____  / /___  __  __  / __ \____  _____
   / / / / _ \/ __ \/ / __ \/ / / / / / / / __ \/ ___/
  / /_/ /  __/ /_/ / / /_/ / /_/ / / /_/ / /_/ (__  )
 /_____/\___/ .___/_/\____/\__, /  \____/ .___/____/
           /_/            /____/       /_/
EOF
  printf '%s\n' "$reset"
  if [[ -n "$existing" ]]; then
    printf '  %sDeployOps est à jour%s (%s).\n\n' "$bold" "$reset" "$label"
  else
    printf '  %sDeployOps est installé%s (%s).\n\n' "$bold" "$reset" "$label"
  fi
  printf '  Console        : %s%s%s\n' "$bold" "$console" "$reset"
  if [[ "$mode" == compose ]]; then
    printf '  Mode           : Docker Compose, projet « deployops »\n'
    printf '  Configuration  : %s\n' "$config"
    printf '  Sauvegarde     : sudo %s/backup.sh backup\n' "$COMPOSE_DIR"
  else
    printf '  Mode           : natif, services systemd deployops-*\n'
    printf '  Configuration  : %s\n' "$config"
    printf '  Sauvegarde     : sudo DEPLOYOPS_MODE=native deployops-backup backup\n'
  fi
  printf '  Données        : %s\n' "$DATA_DIR"
  printf '  Mise à jour    : relancez la même commande d'"'"'installation\n'

  if [[ -z "$existing" ]]; then
    printf '\n  %sÀ faire maintenant%s\n' "$bold" "$reset"
    printf '  1. %sCopiez DEPLOYOPS_ENCRYPTION_KEY hors du serveur%s (%s) :\n' "$yellow" "$reset" "$config"
    printf '     sans elle, les secrets sont irrécupérables, même avec une sauvegarde.\n'
    if [[ "$exposure" == cloudflare-tunnel ]]; then
      printf '  2. Dans le tunnel Cloudflare, publiez %s vers http://deployops-traefik:80.\n' "${console#https://}"
    else
      printf '  2. Faites pointer %s vers %s (ports 80 et 443 ouverts).\n' "${console#https://}" "$address"
    fi
    if [[ -n "$admin_later" ]]; then
      printf '  3. Créez l'"'"'administrateur :\n     %s\n' "$admin_later"
    elif [[ -n "$admin_email" ]]; then
      printf '  3. Connectez-vous avec %s.\n' "$admin_email"
    else
      printf '  3. Créez l'"'"'administrateur : voir la documentation ci-dessous.\n'
    fi
  fi
  printf '\n  Documentation : https://github.com/%s/tree/dev/docs/installation\n\n' "$REPO"
}

# ------------------------------------------------------------------ Programme principal

# Tout le travail se fait dans main(), appelée à la dernière ligne : lu depuis
# un tube (curl | bash), le script est ainsi entièrement chargé avant de
# s'exécuter, et aucune commande ne peut en consommer la suite.
main() {
  mode="" url="" ipv4="" ipv6="" tunnel=false admin_email="" acme_email="" acme_ca=""
  version="" image="" source_dir="" install_docker=false assume_yes=false
  label="" src="" existing="" admin_later=""
  tunnel_token="${DEPLOYOPS_TUNNEL_TOKEN:-}"
  admin_password="${DEPLOYOPS_ADMIN_PASSWORD:-}"

  while (($#)); do
    case "$1" in
      --mode) mode="${2:-}"; shift ;;
      --url) url="${2:-}"; shift ;;
      --ipv4) ipv4="${2:-}"; shift ;;
      --ipv6) ipv6="${2:-}"; shift ;;
      --tunnel) tunnel=true ;;
      --admin-email) admin_email="${2:-}"; shift ;;
      --acme-email) acme_email="${2:-}"; shift ;;
      --acme-ca) acme_ca="${2:-}"; shift ;;
      --version) version="${2:-}"; shift ;;
      --image) image="${2:-}"; shift ;;
      --source) source_dir="${2:-}"; shift ;;
      --install-docker) install_docker=true ;;
      -y | --yes) assume_yes=true ;;
      -h | --help) usage; exit 0 ;;
      *) die "option inconnue : $1 (--help pour l'aide)" ;;
    esac
    shift
  done
  if ! $assume_yes && { : </dev/tty; } 2>/dev/null; then
    interactive=true
  fi
  [[ -z "$acme_ca" || "$acme_ca" =~ ^https?://[^[:space:]|]+$ ]] || die "--acme-ca : URL attendue"

  tmp="$(mktemp -d)"
  trap 'status=$?; rm -rf -- "${tmp:?}"; if ((status != 0)); then printf "\n%s%s%s\n" "$red" "L'"'"'installation n'"'"'a pas abouti. Corrigez la cause indiquée, puis relancez le script." "$reset" >&2; fi' EXIT

  printf '\n  %sDeployOps%s  %sinstallation et mise à jour%s\n' "$bold" "$reset" "$dim" "$reset"

  # ---------------------------------------------------------------- Vérifications
  [[ "$(id -u)" == 0 ]] || die "lancez ce script en root : curl … | sudo bash"
  [[ "$(uname -s)" == Linux ]] || die "DeployOps s'installe sur Linux."
  case "$(uname -m)" in
    x86_64 | amd64 | aarch64 | arm64) ;;
    *) die "architecture non prise en charge : $(uname -m) (x86_64 ou arm64)" ;;
  esac
  for cmd in curl tar awk sed install mktemp; do need "$cmd"; done

  # Installation existante : mise à jour, dans son mode.
  if [[ -f "$COMPOSE_DIR/.env" ]]; then
    existing=compose
  elif [[ -f "$NATIVE_ENV" ]]; then
    existing=native
  fi
  if [[ -n "$existing" ]]; then
    if [[ -n "$mode" && "$mode" != "$existing" ]]; then
      die "une installation $existing existe déjà : changer de mode n'est pas pris en charge"
    fi
    mode="$existing"
  fi

  if [[ -z "$mode" ]]; then
    mode=compose
    if $interactive; then
      step "Mode d'installation"
      log "1) Docker Compose : tout est conteneurisé (recommandé)"
      log "2) Natif systemd  : API et Worker en services, PostgreSQL et Redis de la distribution"
      local choice=""
      ask choice "Votre choix" 1
      case "$choice" in 2 | native) mode=native ;; esac
    fi
  fi
  [[ "$mode" == compose || "$mode" == native ]] || die "--mode : compose ou native"
  if [[ "$mode" == native ]]; then
    [[ -d /run/systemd/system ]] || die "le mode natif requiert systemd comme gestionnaire de services"
    command -v apt-get >/dev/null 2>&1 ||
      die "le mode natif s'installe sur Debian ou Ubuntu (apt) ; ailleurs : --mode compose, ou docs/installation/native.md"
  fi

  local mem_kb
  mem_kb="$(awk '/^MemTotal:/ { print $2 }' /proc/meminfo 2>/dev/null || echo 0)"
  if ((mem_kb > 0 && mem_kb < 3500000)); then
    warn "$((mem_kb / 1024)) Mo de RAM : 4 Go sont un minimum (8 Go conseillés), la construction de l'image peut échouer."
  fi

  # ---------------------------------------------------------------- Docker
  step "Docker"
  if ! command -v docker >/dev/null 2>&1; then
    if $install_docker || { $interactive && confirm "Docker Engine est absent. L'installer depuis le dépôt officiel de Docker ?"; }; then
      install_docker_engine
    else
      die "Docker Engine 25+ est requis (https://docs.docker.com/engine/install/), ou relancez avec --install-docker"
    fi
  fi
  docker info >/dev/null 2>&1 || die "le démon Docker ne répond pas (systemctl start docker ?)"
  local docker_version
  docker_version="$(docker version --format '{{.Server.Version}}')"
  ((${docker_version%%.*} >= 25)) || die "Docker $docker_version : la version 25 ou plus récente est requise"
  docker compose version >/dev/null 2>&1 || die "le plugin Docker Compose v2 est requis (paquet docker-compose-plugin)"
  docker buildx version >/dev/null 2>&1 || die "le plugin buildx est requis (paquet docker-buildx-plugin)"
  log "Docker $docker_version, Compose $(docker compose version --short | sed 's/^v//') et buildx présents."

  # BuildKit rootless (ADR-008) a besoin des espaces de noms utilisateur non
  # privilégiés, que certaines distributions restreignent.
  local userns_conf=/etc/sysctl.d/60-deployops-userns.conf
  if [[ "$(cat /proc/sys/kernel/apparmor_restrict_unprivileged_userns 2>/dev/null)" == 1 ]]; then
    echo 'kernel.apparmor_restrict_unprivileged_userns=0' >>"$userns_conf"
    sysctl -q -p "$userns_conf"
    log "Espaces de noms utilisateur autorisés pour BuildKit rootless ($userns_conf)."
  fi
  if [[ "$(cat /proc/sys/kernel/unprivileged_userns_clone 2>/dev/null)" == 0 ]]; then
    echo 'kernel.unprivileged_userns_clone=1' >>"$userns_conf"
    sysctl -q -p "$userns_conf"
    log "Espaces de noms utilisateur autorisés pour BuildKit rootless ($userns_conf)."
  fi

  # ---------------------------------------------------------------- Configuration
  if [[ -z "$existing" ]]; then
    step "Configuration"
    if [[ -z "$url" ]]; then
      ask url "Adresse de la console (ex. https://deploy.example.com)"
    fi
    url="${url%/}"
    [[ "$url" =~ ^https://[A-Za-z0-9.-]+\.[A-Za-z0-9-]+$ ]] ||
      die "adresse de la console attendue sous la forme https://deploy.example.com (--url)"

    if ! $tunnel && [[ -z "$ipv4$ipv6" ]] && $interactive; then
      log "Exposition : directe (ports 80 et 443 ouverts) ou Cloudflare Tunnel (homelab, aucun port ouvert)."
      if ! confirm "Le serveur est-il joignable directement depuis Internet ?"; then
        tunnel=true
      fi
    fi

    if $tunnel; then
      if [[ -z "$tunnel_token" ]]; then
        ask tunnel_token "Jeton du tunnel (Cloudflare Zero Trust → Networks → Tunnels)"
      fi
      [[ -n "$tunnel_token" ]] || die "jeton du tunnel requis (variable DEPLOYOPS_TUNNEL_TOKEN)"
      [[ "$tunnel_token" =~ ^[A-Za-z0-9+/=_.-]+$ ]] || die "jeton du tunnel invalide"
      ipv4="" ipv6=""
    else
      local detected
      if [[ -z "$ipv4" && -z "$ipv6" ]]; then
        detected="$(route_src -4 1.1.1.1)"
        if [[ -n "$detected" ]] && ! is_private_ipv4 "$detected"; then
          ipv4="$detected"
        fi
        ask ipv4 "Adresse IPv4 publique du serveur (vers laquelle pointent les domaines)" "$ipv4"
        detected="$(route_src -6 2606:4700:4700::1111)"
        if [[ "$detected" =~ ^[23][0-9a-fA-F]{3}: ]]; then
          ipv6="$detected"
        fi
      fi
      [[ -n "$ipv4$ipv6" ]] ||
        die "adresse publique introuvable : --ipv4 (ou --tunnel derrière une box sans port ouvert)"
      [[ -z "$ipv4" || "$ipv4" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]] || die "IPv4 invalide : $ipv4"
      [[ -z "$ipv6" || "$ipv6" =~ ^[0-9a-fA-F:]+$ ]] || die "IPv6 invalide : $ipv6"
      if [[ -n "$ipv4" ]] && is_private_ipv4 "$ipv4"; then
        warn "$ipv4 est une adresse privée : les domaines doivent pointer vers l'adresse publique du serveur."
      fi
      if [[ -z "$acme_email" ]]; then
        ask acme_email "E-mail de contact Let's Encrypt (facultatif)"
      fi
      # Traefik doit pouvoir ouvrir les ports 80 et 443.
      if command -v ss >/dev/null 2>&1; then
        local port
        for port in 80 443; do
          if ss -Hltn "sport = :$port" 2>/dev/null | grep -q .; then
            die "le port $port est déjà utilisé : Traefik en a besoin. Arrêtez le service qui l'occupe."
          fi
        done
      fi
    fi
    [[ -z "$acme_email" || "$acme_email" =~ ^[^[:space:]@]+@[^[:space:]@]+\.[^[:space:]@]+$ ]] ||
      die "e-mail Let's Encrypt invalide : $acme_email"

    if [[ -z "$admin_email" ]]; then
      ask admin_email "E-mail de l'administrateur (connexion à la console)"
    fi
    [[ -z "$admin_email" || "$admin_email" =~ ^[^[:space:]@\']+@[^[:space:]@\']+\.[^[:space:]@\']+$ ]] ||
      die "e-mail de l'administrateur invalide : $admin_email"

    log "Console : $url"
    if $tunnel; then
      log "Exposition : Cloudflare Tunnel (aucun port ouvert)"
    else
      log "Exposition : directe, ports 80 et 443 (${ipv4}${ipv4:+${ipv6:+ et }}${ipv6})"
    fi
    log "Administrateur : ${admin_email:-à créer plus tard}"
  fi

  # ---------------------------------------------------------------- Version et image
  if [[ -n "$image" ]]; then
    [[ -n "$source_dir" ]] || die "--image requiert --source (fichiers Compose, unités systemd)"
    docker image inspect "$image" >/dev/null 2>&1 || die "image introuvable : $image"
    label="$(docker image inspect --format '{{ index .Config.Labels "org.opencontainers.image.version" }}' "$image" 2>/dev/null || true)"
    label="${label:-local}"
  fi

  if [[ -n "$source_dir" ]]; then
    src="$(cd "$source_dir" && pwd)"
    [[ -f "$src/Dockerfile" && -d "$src/deploy" ]] || die "$src n'est pas une copie du dépôt DeployOps"
    if [[ -z "$label" ]]; then
      label="$(git -C "$src" describe --tags --always --dirty 2>/dev/null || echo local)"
    fi
  else
    step "Version"
    if [[ -z "$version" ]]; then
      version="$(fetch "$API/releases/latest" 2>/dev/null | sed -n 's/^ *"tag_name": *"\([^"]*\)".*/\1/p' | head -n 1 || true)"
      if [[ -z "$version" ]]; then
        version=dev
        warn "aucune release publiée : installation de la branche de développement (dev)."
      fi
    fi
    [[ "$version" =~ ^[A-Za-z0-9._/-]+$ ]] || die "--version invalide : $version"
    local commit
    commit="$(resolve_commit "$version" || true)"
    [[ "$commit" =~ ^[0-9a-f]{40}$ ]] || die "version introuvable sur GitHub : $version"
    if [[ "$version" =~ ^v[0-9] ]]; then
      label="$version"
    else
      label="${version//\//-}-${commit:0:7}"
    fi
    log "DeployOps $label (commit ${commit:0:12})"
    fetch "https://codeload.github.com/$REPO/tar.gz/$commit" -o "$tmp/src.tar.gz"
    # Aucun chemin absolu ni remontée hors du répertoire de l'archive.
    tar -tzf "$tmp/src.tar.gz" | awk '$0 ~ /^\// || $0 ~ /(^|\/)\.\.(\/|$)/ { bad = 1 } END { exit bad }' ||
      die "archive du code source inattendue"
    mkdir "$tmp/src"
    tar -xzf "$tmp/src.tar.gz" -C "$tmp/src" --strip-components=1 --no-same-owner
    src="$tmp/src"
  fi

  if [[ -z "$image" ]]; then
    image="deployops:$label"
    if [[ "$label" != *-dirty && "$label" != local ]] && docker image inspect "$image" >/dev/null 2>&1; then
      log "Image $image déjà construite."
    else
      step "Construction de l'image $image (plusieurs minutes)"
      if ! docker build --progress=plain --build-arg VERSION="$label" -t "$image" "$src" >"$tmp/build.log" 2>&1; then
        tail -n 40 "$tmp/build.log" >&2
        die "la construction de l'image a échoué"
      fi
      log "Image construite."
    fi
  fi

  # ---------------------------------------------------------------- Installation
  if [[ "$mode" == compose ]]; then
    compose_install
  else
    native_install
  fi
  summary
}

main "$@"
