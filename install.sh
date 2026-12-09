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
#                      de la distribution (Debian, Ubuntu). Docker n'est pas
#                      requis. S'il est déjà utilisable, Traefik et BuildKit
#                      restent des conteneurs ; sinon les binaires sont compilés
#                      sur l'hôte et l'API écoute en local.
#
# Trois expositions, au choix (ADR-016, ADR-017) ; Cloudflare Tunnel n'est
# jamais activé sans être choisi :
#   lan (défaut)      : réseau local uniquement, HTTP sur une IP privée ou un
#                       nom local, sans certificat, domaine public ni Cloudflare ;
#   direct            : HTTPS Let's Encrypt, ports 80 et 443 ouverts ;
#   cloudflare-tunnel : HTTPS par Cloudflare, aucun port entrant, jeton requis.
# Le mode choisi est enregistré dans la configuration et conservé par les mises
# à jour ; --reconfigure (ou la commande deployops-reconfigure) en change.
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
readonly RECONFIGURE_BIN=/usr/local/sbin/deployops-reconfigure

usage() {
  cat <<'EOF'
Installe ou met à jour DeployOps.

  curl -fsSL https://alexandrebouttierdev.github.io/deployops/install.sh | sudo bash
  curl -fsSL https://alexandrebouttierdev.github.io/deployops/install.sh | sudo bash -s -- [options]

Options (sans elles, le script pose les questions nécessaires) :
  --mode compose|native   Docker Compose (défaut) ou services systemd natifs
                          (PostgreSQL et Redis de la distribution ; Docker
                          n'est ni demandé ni installé)
  --exposure MODE         exposition de la console et des applications :
                            lan               réseau local uniquement, HTTP,
                                              sans certificat ni Cloudflare
                                              (défaut) ;
                            direct            Internet, HTTPS Let's Encrypt,
                                              ports 80 et 443 ouverts ;
                            cloudflare-tunnel Internet par Cloudflare Tunnel,
                                              aucun port entrant ; jeton dans
                                              DEPLOYOPS_TUNNEL_TOKEN ou demandé
  --url URL               adresse de la console : http://192.168.1.28 ou
                          http://deployops.lan (lan), https://deploy.example.com
                          (direct, cloudflare-tunnel)
  --ipv4 IP / --ipv6 IP   adresses du serveur (détectées si possible) :
                          sur le réseau local en lan, publiques en direct
  --tunnel                ancien nom de --exposure cloudflare-tunnel
  --reconfigure           change l'exposition d'une installation existante
                          (mêmes options), sans toucher aux données ; aussi
                          installé en commande : sudo deployops-reconfigure
  --admin-email EMAIL     administrateur initial ; mot de passe demandé, ou lu
                          dans DEPLOYOPS_ADMIN_PASSWORD
  --acme-email EMAIL      contact Let's Encrypt (direct)
  --acme-ca URL           autre autorité ACME pour la console (ex. staging)
  --version REF           release (v1.2.0), branche ou commit à installer
  --image IMAGE           image DeployOps existante (avec --source)
  --source DIR            copie locale du dépôt plutôt que téléchargée
  --install-docker        installe Docker Engine s'il manque (Debian, Ubuntu :
                          dépôt officiel, sinon paquets de la distribution)
  -y, --yes               aucune question : les options suffisent
  -h, --help              cette aide

Relancé sur un serveur déjà installé, le script met DeployOps à jour : il
sauvegarde d'abord et conserve la configuration, les secrets et le mode
d'exposition. Sans --exposure ni --url https://…, le mode est lan.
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

# ------------------------------------------------------------------ Exposition (ADR-016, ADR-017)

readonly EXPOSURES=(lan direct cloudflare-tunnel)

# env_unset FICHIER CLÉ : désactive CLÉ (ligne commentée « # CLÉ= »).
env_unset() {
  local file="$1" key="$2" out
  grep -q "^$key=" "$file" || return 0
  out="$(mktemp "$file.XXXXXX")"
  KEY="$key" awk '
    BEGIN { k = ENVIRON["KEY"] }
    index($0, k "=") == 1 { if (!done) print "# " k "="; done = 1; next }
    { print }
  ' "$file" >"$out"
  chmod --reference="$file" "$out"
  chown --reference="$file" "$out"
  mv "$out" "$file"
}

exposure_label() {
  case "$1" in
    lan) printf '%s' "réseau local (HTTP, sans certificat public ni Cloudflare)" ;;
    direct) printf '%s' "Internet direct (HTTPS Let's Encrypt, ports 80 et 443)" ;;
    cloudflare-tunnel) printf '%s' "Internet par Cloudflare Tunnel (HTTPS par Cloudflare, aucun port entrant)" ;;
  esac
}

# exposure_of FICHIER : mode enregistré dans la configuration ; absent, direct
# (installations antérieures au choix de l'exposition).
exposure_of() {
  local value=""
  if [[ -f "$1" ]]; then value="$(env_get "$1" DEPLOYOPS_EXPOSURE)"; fi
  printf '%s' "${value:-direct}"
}

# keep_exposure FICHIER : mise à jour, le mode enregistré est conservé sans
# rien redemander ; --exposure ne peut que le confirmer.
keep_exposure() {
  local current
  current="$(exposure_of "$1")"
  if [[ -n "$exposure" && "$exposure" != "$current" ]]; then
    die "l'installation est exposée en mode $current : pour passer en $exposure, relancez avec --reconfigure (ou sudo deployops-reconfigure)"
  fi
  exposure="$current"
}

# default_exposure : mode retenu sans --exposure ni question. Jamais
# cloudflare-tunnel sans --tunnel ; une console en https:// désigne le mode
# direct (ligne de commande des versions précédentes) ; sinon, réseau local.
default_exposure() {
  if $tunnel; then
    printf 'cloudflare-tunnel'
  elif [[ "$url" == https://* ]]; then
    printf 'direct'
  else
    printf 'lan'
  fi
}

# choose_exposure DÉFAUT : menu des trois modes, indépendants (session
# interactive). Renseigne exposure.
choose_exposure() {
  local default="$1" choice="" n=1 i
  for i in "${!EXPOSURES[@]}"; do
    if [[ "${EXPOSURES[$i]}" == "$default" ]]; then n=$((i + 1)); fi
  done
  step "Exposition"
  log "1) Réseau local (LAN)           : IP privée ou nom local, HTTP sans certificat,"
  log "                                   ni domaine public, ni compte Cloudflare"
  log "2) Internet (direct)            : HTTPS Let's Encrypt, ports 80 et 443 ouverts"
  log "3) Internet (Cloudflare Tunnel) : HTTPS par Cloudflare, aucun port entrant,"
  log "                                   jeton du tunnel demandé"
  ask choice "Votre choix" "$n"
  case "$choice" in
    1 | lan) exposure=lan ;;
    2 | direct) exposure=direct ;;
    3 | cloudflare-tunnel) exposure=cloudflare-tunnel ;;
    *) die "choix d'exposition invalide : $choice (1, 2 ou 3)" ;;
  esac
}

# console_host URL : hôte de URL, sans schéma ni port.
console_host() {
  local rest="${1#*://}"
  printf '%s' "${rest%%:*}"
}
# console_port URL : port explicite de URL, vide sinon.
console_port() {
  local rest="${1#*://}"
  if [[ "$rest" == *:* ]]; then printf '%s' "${rest##*:}"; fi
}
# valid_ipv4 ADRESSE : quatre octets décimaux, sans zéro initial.
valid_ipv4() {
  local part
  [[ "$1" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]] || return 1
  local -a parts
  IFS=. read -r -a parts <<<"$1"
  for part in "${parts[@]}"; do
    if [[ ! "$part" =~ ^(0|[1-9][0-9]{0,2})$ ]] || ((part > 255)); then return 1; fi
  done
}
# valid_lan_url URL : http://IP ou http://nom-local, port facultatif.
valid_lan_url() {
  local host port
  [[ "$1" =~ ^http://[A-Za-z0-9.-]+(:[0-9]{1,5})?$ ]] || return 1
  host="$(console_host "$1")"
  port="$(console_port "$1")"
  if [[ -n "$port" ]] && ! ((10#$port >= 1 && 10#$port <= 65535)); then return 1; fi
  if [[ "$host" =~ ^[0-9.]+$ ]]; then
    valid_ipv4 "$host" && [[ "$host" != 0.0.0.0 ]]
  else
    # Étiquettes DNS ; la dernière n'est pas numérique.
    [[ "$host" =~ ^([A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?\.)*[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$ ]] &&
      [[ ! "${host##*.}" =~ ^[0-9]+$ ]]
  fi
}

# port_free PORT ADRESSE : ignore les seules écoutes du Traefik existant.
# Une adresse vide signifie que Docker publiera le port sur toutes les interfaces.
port_free() {
  local port="$1" address="${2:-}" listener host bindings=""
  command -v ss >/dev/null 2>&1 || return 0
  if [[ -n "$existing" ]]; then
    bindings="$(docker port deployops-traefik 2>/dev/null | awk '{ print $3 }' || true)"
  fi
  while read -r listener; do
    [[ -n "$listener" ]] || continue
    host="${listener%:*}"
    case "$host" in
      '*')
        # ss affiche « * » pour certaines écoutes IPv6.
        listener="[::]:$port"
        ;;
      0.0.0.0 | '[::]' | '::') ;;
      *)
        [[ -z "$address" || "$host" == "$address" ]] || continue
        ;;
    esac
    grep -Fxq -- "$listener" <<<"$bindings" || return 1
  done < <(ss -Hltn "sport = :$port" 2>/dev/null | awk '{ print $4 }')
}

# En Compose, l'API garde un port de diagnostic distinct sur le loopback,
# y compris à la première installation avant que son conteneur l'occupe.
lan_port_free() {
  local port="$1" address="$2" api_port=""
  if [[ "${mode:-compose}" == compose && "$address" == 127.0.0.1 ]]; then
    if [[ -f "$COMPOSE_DIR/.env" ]]; then api_port="$(env_get "$COMPOSE_DIR/.env" API_PORT)"; fi
    [[ "$port" != "${api_port:-8080}" ]] || return 1
  fi
  port_free "$port" "$address"
}

# configure_exposure : questions et vérifications du mode « exposure », choisi
# avant ; renseigne url, ipv4, ipv6, http_port, acme_email et tunnel_token.
configure_exposure() {
  local detected port candidate suggestion="" https_binding=""
  http_port=80
  case "$exposure" in
    lan)
      tunnel_token="" ipv6=""
      if [[ -z "$ipv4" ]]; then
        if [[ -n "$url" ]] && valid_ipv4 "$(console_host "$url")"; then
          ipv4="$(console_host "$url")"
        else
          ipv4="$(route_src -4 1.1.1.1)"
          ask ipv4 "Adresse IP du serveur sur le réseau local" "$ipv4"
        fi
      fi
      [[ -n "$ipv4" ]] || die "adresse du serveur sur le réseau local introuvable : --ipv4 192.168.1.28"
      valid_ipv4 "$ipv4" || die "IPv4 invalide : $ipv4"
      is_private_ipv4 "$ipv4" ||
        die "$ipv4 n'est pas une adresse privée : le mode lan ne s'expose qu'au réseau local (--exposure direct pour Internet)"
      if [[ -z "$url" ]]; then
        url="http://$ipv4"
        ask url "Adresse de la console (IP ou nom local, en HTTP)" "$url"
      fi
      url="${url%/}"
      [[ "$url" != https://* ]] ||
        die "le mode lan sert la console en HTTP, sans certificat : --url http://$ipv4 (ou --exposure direct)"
      valid_lan_url "$url" ||
        die "adresse de la console attendue sous la forme http://192.168.1.28 ou http://deployops.lan (--url)"
      port="$(console_port "$url")"
      http_port="$((10#${port:-80}))"
      if ! lan_port_free "$http_port" "$ipv4"; then
        for candidate in 8080 8081 8088 18080; do
          if lan_port_free "$candidate" "$ipv4"; then
            suggestion=" Par exemple : --url http://$(console_host "$url"):$candidate."
            break
          fi
        done
        die "le port $http_port est déjà utilisé sur $ipv4 : choisissez un autre port pour Traefik.$suggestion"
      fi
      return 0
      ;;
    direct | cloudflare-tunnel) ;;
    *) die "--exposure : lan, direct ou cloudflare-tunnel" ;;
  esac

  if [[ -z "$url" ]]; then
    ask url "Adresse de la console (ex. https://deploy.example.com)"
  fi
  url="${url%/}"
  [[ "$url" =~ ^https://[A-Za-z0-9.-]+\.[A-Za-z0-9-]+$ ]] ||
    die "adresse de la console attendue sous la forme https://deploy.example.com (--url)"

  if [[ "$exposure" == cloudflare-tunnel ]]; then
    if [[ -z "$tunnel_token" ]]; then
      ask tunnel_token "Jeton du tunnel (Cloudflare Zero Trust → Networks → Tunnels)"
    fi
    [[ -n "$tunnel_token" ]] || die "jeton du tunnel requis (variable DEPLOYOPS_TUNNEL_TOKEN)"
    [[ "$tunnel_token" =~ ^[A-Za-z0-9+/=_.-]+$ ]] || die "jeton du tunnel invalide"
    ipv4="" ipv6=""
  else
  tunnel_token=""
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
    die "adresse publique introuvable : --ipv4 (ou --exposure lan pour le réseau local, --exposure cloudflare-tunnel derrière une box sans port ouvert)"
  [[ -z "$ipv4" ]] || valid_ipv4 "$ipv4" || die "IPv4 invalide : $ipv4"
  [[ -z "$ipv6" || "$ipv6" =~ ^[0-9a-fA-F:]+$ ]] || die "IPv6 invalide : $ipv6"
  if [[ -n "$ipv4" ]] && is_private_ipv4 "$ipv4"; then
    warn "$ipv4 est une adresse privée : les domaines doivent pointer vers l'adresse publique du serveur."
  fi
  if [[ -z "$acme_email" && -z "$existing" ]]; then
    ask acme_email "E-mail de contact Let's Encrypt (facultatif)"
  fi
  [[ -z "$acme_email" || "$acme_email" =~ ^[^[:space:]@]+@[^[:space:]@]+\.[^[:space:]@]+$ ]] ||
    die "e-mail Let's Encrypt invalide : $acme_email"
  fi
  port_free 80 || die "le port 80 est déjà utilisé : Traefik en a besoin. Arrêtez le service qui l'occupe."
  if [[ "${mode:-compose}" == compose && -f "$COMPOSE_DIR/.env" ]]; then
    https_binding="$(env_get "$COMPOSE_DIR/.env" HTTPS_PORT)"
  fi
  https_binding="${https_binding:-443}"
  local https_address=""
  if [[ "$https_binding" == *:* ]]; then https_address="${https_binding%:*}"; fi
  port_free "${https_binding##*:}" "$https_address" ||
    die "le port ${https_binding##*:} est déjà utilisé : Traefik en a besoin. Arrêtez le service qui l'occupe."
}

# write_exposure_compose FICHIER RÉPERTOIRE : enregistre le mode dans le .env
# de l'installation Compose de RÉPERTOIRE ; les réglages des autres modes sont
# retirés, jeton du tunnel compris.
write_exposure_compose() {
  local env="$1" dir="$2"
  env_set "$env" DEPLOYOPS_EXPOSURE "$exposure"
  env_set "$env" DEPLOYOPS_PUBLIC_URL "$url"
  env_set "$env" DEPLOYOPS_PUBLIC_IPV4 "$ipv4"
  env_set "$env" DEPLOYOPS_PUBLIC_IPV6 "$ipv6"
  if [[ -n "$acme_email" ]]; then
    env_set "$env" DEPLOYOPS_ACME_EMAIL "$acme_email"
  fi
  env_set "$env" HTTP_PORT "${http_port:-80}"
  if [[ "$exposure" == lan ]]; then
    # Port HTTP seul, sur l'adresse du réseau local (compose.lan.yaml).
    # Chemins absolus : Compose résout COMPOSE_FILE depuis le répertoire courant.
    env_set "$env" COMPOSE_FILE "$dir/compose.yaml:$dir/compose.lan.yaml"
    env_set "$env" LAN_BIND_ADDR "$ipv4"
  else
    env_unset "$env" COMPOSE_FILE
    env_unset "$env" LAN_BIND_ADDR
  fi
  if [[ "$exposure" == cloudflare-tunnel ]]; then
    env_set "$env" CLOUDFLARE_TUNNEL_TOKEN "$tunnel_token"
    env_set "$env" COMPOSE_PROFILES tunnel
  else
    env_set "$env" CLOUDFLARE_TUNNEL_TOKEN ""
    env_unset "$env" COMPOSE_PROFILES
  fi
}

# write_exposure_native FICHIER RÉPERTOIRE : enregistre le mode dans
# deployops.env ; ports de Traefik (traefik.env, mode lan) et jeton de
# cloudflared (cloudflared.env, mode cloudflare-tunnel) dans RÉPERTOIRE.
write_exposure_native() {
  local env="$1" dir="$2"
  env_set "$env" DEPLOYOPS_EXPOSURE "$exposure"
  env_set "$env" DEPLOYOPS_PUBLIC_URL "$url"
  env_set "$env" DEPLOYOPS_PUBLIC_IPV4 "$ipv4"
  env_set "$env" DEPLOYOPS_PUBLIC_IPV6 "$ipv6"
  if [[ -n "$acme_email" ]]; then
    env_set "$env" DEPLOYOPS_ACME_EMAIL "$acme_email"
  fi
  if [[ "$exposure" == lan ]]; then
    install -m 0644 /dev/null "$dir/traefik.env"
    printf '# Mode lan (ADR-017) : port HTTP seul, sur le réseau local. Écrit par install.sh.\nTRAEFIK_PUBLISH=--publish %s:%s:80\n' \
      "$ipv4" "${http_port:-80}" >"$dir/traefik.env"
  else
    rm -f -- "$dir/traefik.env"
  fi
  if [[ "$exposure" == cloudflare-tunnel ]]; then
    install -m 0600 /dev/null "$dir/cloudflared.env"
    printf 'TUNNEL_TOKEN=%s\n' "$tunnel_token" >"$dir/cloudflared.env"
  else
    rm -f -- "$dir/cloudflared.env"
  fi
}

# install_reconfigure SOURCE : ce script, en commande deployops-reconfigure.
install_reconfigure() {
  install -d -m 0755 "${RECONFIGURE_BIN%/*}"
  install -m 0755 "$1/install.sh" "$RECONFIGURE_BIN"
}

# ------------------------------------------------------------------ Docker

# Hôte d'une URL https, sans chemin.
https_host() {
  local host="${1#https://}"
  printf '%s' "${host%%/*}"
}

# curl_https URL DEST : télécharge URL vers DEST.
# download.docker.com publie des AAAA. Sans route IPv6, connect() échoue en
# quelques millisecondes (« Could not connect » / « Couldn't connect »,
# « after 2 ms ») et certains curl s'arrêtent là, sans essayer l'IPv4.
# On réessaie alors avec -4. curl_used_ipv4=true si seule l'IPv4 a répondu.
# Si les deux échouent, install_docker_engine passe aux paquets de la
# distribution au lieu d'abandonner.
curl_https() {
  local url="$1" dest="$2" err="" err4=""
  curl_used_ipv4=false
  curl_https_detail=""
  if err="$(curl --proto '=https' --tlsv1.2 -fsSL --connect-timeout 15 "$url" -o "$dest" 2>&1)"; then
    return 0
  fi
  if err4="$(curl --proto '=https' --tlsv1.2 -4 -fsSL --connect-timeout 20 --retry 3 --retry-all-errors "$url" -o "$dest" 2>&1)"; then
    curl_used_ipv4=true
    return 0
  fi
  rm -f -- "$dest"
  curl_https_detail="connexion par défaut : ${err}"$'\n'"connexion IPv4 : ${err4}"
  return 1
}

# apt-get vers le dépôt Docker. Après un repli IPv4 de curl, apt est forcé en
# IPv4 : il retenterait sinon la même IPv6 sans route.
apt_docker() {
  local log="$1"
  shift
  if [[ "$curl_used_ipv4" == true ]]; then
    apt-get -o Acquire::ForceIPv4=true "$@" >"$log" 2>&1
  else
    apt-get "$@" >"$log" 2>&1
  fi
}

# Fichiers du dépôt officiel. DOCKER_APT_KEY et DOCKER_APT_LIST permettent
# aux tests de les placer hors de /etc.
docker_apt_key() { printf '%s\n' "${DOCKER_APT_KEY:-/etc/apt/keyrings/docker.asc}"; }
docker_apt_list() { printf '%s\n' "${DOCKER_APT_LIST:-/etc/apt/sources.list.d/docker.list}"; }

# Version amont d'un candidat apt (époque, révision Debian et suffixe +dfsg retirés).
apt_upstream_version() {
  local v="${1:-}"
  [[ -n "$v" && "$v" != "(none)" ]] || return 1
  v="${v#*:}"
  v="${v%%-*}"
  v="${v%%+*}"
  v="${v%%~*}"
  [[ "$v" =~ ^[0-9]+([.][0-9]+)*$ ]] || return 1
  printf '%s\n' "$v"
}

# Candidat apt du paquet, ou échec s'il est absent de l'index.
apt_candidate() {
  local cand
  cand="$(apt-cache policy "$1" 2>/dev/null | awk '/^[[:space:]]*Candidate:/ { print $2; exit }' || true)"
  [[ -n "$cand" && "$cand" != "(none)" ]] || return 1
  printf '%s\n' "$cand"
}

# Paquets Debian/Ubuntu qui fournissent un Engine que verify_docker_toolchain
# peut accepter : docker.io, le plugin Compose v2, buildx. Un nom par ligne.
# Compose : docker-compose-v2 (Ubuntu), sinon docker-compose-plugin, sinon
# docker-compose lorsque sa version est 2 ou plus (Debian). docker-compose 1.x
# ne fournit pas la commande « docker compose ».
docker_distro_packages() {
  local cand ver
  if ! apt_candidate docker.io >/dev/null; then
    return 0
  fi
  printf '%s\n' docker.io
  if apt_candidate docker-compose-v2 >/dev/null; then
    printf '%s\n' docker-compose-v2
  elif apt_candidate docker-compose-plugin >/dev/null; then
    printf '%s\n' docker-compose-plugin
  elif cand="$(apt_candidate docker-compose)"; then
    ver="$(apt_upstream_version "$cand" || true)"
    if [[ -n "$ver" ]] && version_at_least "$ver" 2; then
      printf '%s\n' docker-compose
    fi
  fi
  if apt_candidate docker-buildx >/dev/null; then
    printf '%s\n' docker-buildx
  elif apt_candidate docker-buildx-plugin >/dev/null; then
    printf '%s\n' docker-buildx-plugin
  fi
}

# Le candidat apt de docker.io est plus ancien que l'Engine 25 exigé.
# L'avertissement n'assouplit pas ce contrôle : verify_docker_toolchain
# refuse toujours une version inférieure, après l'installation.
warn_if_distro_docker_predates_engine_25() {
  local cand="$1" ver
  ver="$(apt_upstream_version "$cand" || true)"
  [[ -n "$ver" ]] || return 0
  if version_at_least "$ver" 25; then
    return 0
  fi
  warn "le paquet docker.io (${cand}) est antérieur à Docker Engine 25, qui reste requis. Cette version, la plus récente proposée par la distribution, est tout de même installée : download.docker.com est injoignable."
}

# Installe l'Engine depuis les paquets de la distribution. Le dépôt officiel,
# s'il a été écrit pendant cette tentative, a déjà été retiré.
install_docker_from_distro() {
  local pkgs=() pkg cand apt_log
  # verify_docker_toolchain s'en sert pour expliquer un refus de version,
  # sans abaisser le seuil.
  docker_distro_fallback=true
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -qq ||
    die "impossible de mettre à jour l'index apt de la distribution pour installer Docker"
  cand="$(apt_candidate docker.io || true)"
  if [[ -n "$cand" ]]; then
    warn_if_distro_docker_predates_engine_25 "$cand"
  fi
  while IFS= read -r pkg; do
    [[ -n "$pkg" ]] && pkgs+=("$pkg")
  done < <(docker_distro_packages)
  [[ ${#pkgs[@]} -gt 0 ]] ||
    die "download.docker.com:443 est injoignable et le paquet docker.io est introuvable dans cette distribution. Installez Docker Engine 25+ (https://docs.docker.com/engine/install/) puis relancez ce script."
  log "Installation : ${pkgs[*]}"
  apt_log="$(mktemp)"
  if ! apt-get install -y -qq "${pkgs[@]}" >"$apt_log" 2>&1; then
    tail -n 20 "$apt_log" >&2 || true
    rm -f -- "$apt_log"
    die "l'installation des paquets ${pkgs[*]} a échoué"
  fi
  rm -f -- "$apt_log"
  systemctl enable --now docker >/dev/null 2>&1
  log "Docker $(docker version --format '{{.Server.Version}}') installé depuis les paquets de la distribution."
}

# download.docker.com n'a pas répondu (connexion par défaut et IPv4).
# drop_list : fichier apt écrit pendant cette tentative, retiré pour qu'apt
# n'interroge plus ce dépôt.
use_distro_docker() {
  local drop_list="${1:-}"
  log "download.docker.com:443 est injoignable, y compris en IPv4 forcé. Installation de Docker Engine depuis les paquets de la distribution."
  if [[ -n "${curl_https_detail:-}" ]]; then
    printf '%s\n' "$curl_https_detail" | sed 's/^/    /' >&2
  fi
  if [[ -n "$drop_list" ]]; then
    rm -f -- "$drop_list"
  fi
  install_docker_from_distro
}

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
  local key_url apt_log key_path list_path repo_ready
  key_url="https://download.docker.com/linux/${distro}/gpg"
  key_path="$(docker_apt_key)"
  list_path="$(docker_apt_list)"
  step "Installation de Docker Engine"
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -qq
  apt-get install -y -qq ca-certificates curl >/dev/null
  install -d -m 0755 "${key_path%/*}"
  if ! curl_https "$key_url" "$key_path"; then
    use_distro_docker
    return 0
  fi
  [[ -s "$key_path" ]] || die "clé Docker vide (${key_url})"
  if [[ "$curl_used_ipv4" == true ]]; then
    log "download.docker.com joint en IPv4 : la connexion par défaut a échoué tout de suite (souvent une IPv6 sans route)."
  fi
  chmod a+r "$key_path"
  printf 'deb [arch=%s signed-by=%s] https://download.docker.com/linux/%s %s stable\n' \
    "$(dpkg --print-architecture)" "$key_path" "$distro" "$codename" >"$list_path"
  apt_log="$(mktemp)"
  repo_ready=false
  if apt_docker "$apt_log" update -qq; then
    repo_ready=true
  elif [[ "$curl_used_ipv4" != true ]]; then
    curl_used_ipv4=true
    if apt_docker "$apt_log" update -qq; then
      log "Dépôt Docker joint en IPv4."
      repo_ready=true
    fi
  fi
  if [[ "$repo_ready" != true ]]; then
    curl_https_detail="$(tail -n 15 "$apt_log")"
    rm -f -- "$apt_log"
    use_distro_docker "$list_path"
    return 0
  fi
  if ! apt_docker "$apt_log" install -y -qq docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin; then
    curl_https_detail="$(tail -n 20 "$apt_log")"
    rm -f -- "$apt_log"
    die "l'installation des paquets docker-ce, buildx et compose a échoué.
${curl_https_detail}"
  fi
  rm -f -- "$apt_log"
  systemctl enable --now docker >/dev/null 2>&1
  log "Docker $(docker version --format '{{.Server.Version}}') installé depuis le dépôt officiel."
}

# Invite « installer Docker Engine » : mode Compose seulement, client absent.
# Le mode natif ne demande pas Docker et ne l'installe pas.
docker_install_prompt_applies() {
  [[ "$mode" == compose ]] || return 1
  command -v docker >/dev/null 2>&1 && return 1
  return 0
}

# Avertissement mémoire lié à docker build. Pas en mode natif : la compilation
# sur l'hôte, lorsqu'elle a lieu, a son propre message.
# warn_compose_image_memory KOCTETS : avertit sous 3,5 Go, en mode Compose seulement.
warn_compose_image_memory() {
  [[ "$mode" == compose ]] || return 0
  local mem_kb="$1"
  if ((mem_kb > 0 && mem_kb < 3500000)); then
    warn "$((mem_kb / 1024)) Mo de RAM : 4 Go sont un minimum (8 Go conseillés), la construction de l'image peut échouer."
  fi
}

verify_docker_toolchain() {
  docker info >/dev/null 2>&1 || die "le démon Docker ne répond pas (systemctl start docker ?)"
  local docker_version
  docker_version="$(docker version --format '{{.Server.Version}}')"
  if ! ((${docker_version%%.*} >= 25)); then
    if [[ "${docker_distro_fallback:-}" == true ]]; then
      die "Docker $docker_version : la version 25 ou plus récente est requise. Le paquet docker.io de la distribution est plus ancien ; download.docker.com était injoignable. L'exigence Docker Engine 25+ est inchangée."
    fi
    die "Docker $docker_version : la version 25 ou plus récente est requise"
  fi
  docker compose version >/dev/null 2>&1 || die "le plugin Docker Compose v2 est requis (paquet docker-compose-plugin, docker-compose-v2 ou docker-compose 2)"
  docker buildx version >/dev/null 2>&1 || die "le plugin buildx est requis (paquet docker-buildx-plugin ou docker-buildx)"
  compose_version="$(docker compose version --short | sed 's/^v//')"
  log "Docker $docker_version, Compose $compose_version et buildx présents."
}

configure_unprivileged_userns() {
  # BuildKit rootless (ADR-008) a besoin des espaces de noms utilisateur non
  # privilégiés, que certaines distributions restreignent.
  # sysctl -p renvoie un échec sur Ubuntu 24.04 même quand la clé est
  # appliquée, et set -e arrêterait alors l'installation sans message.
  # sysctl -w est la forme qui réussit sur ces systèmes.
  local userns_conf=/etc/sysctl.d/60-deployops-userns.conf
  if [[ "$(cat /proc/sys/kernel/apparmor_restrict_unprivileged_userns 2>/dev/null)" == 1 ]]; then
    printf 'kernel.apparmor_restrict_unprivileged_userns = 0\n' >>"$userns_conf"
    sysctl -q -w kernel.apparmor_restrict_unprivileged_userns=0 ||
      die "impossible d'autoriser les espaces de noms utilisateur (BuildKit rootless)"
    log "Espaces de noms utilisateur autorisés pour BuildKit rootless ($userns_conf)."
  fi
  if [[ "$(cat /proc/sys/kernel/unprivileged_userns_clone 2>/dev/null)" == 0 ]]; then
    printf 'kernel.unprivileged_userns_clone = 1\n' >>"$userns_conf"
    sysctl -q -w kernel.unprivileged_userns_clone=1 ||
      die "impossible d'autoriser les espaces de noms utilisateur (BuildKit rootless)"
    log "Espaces de noms utilisateur autorisés pour BuildKit rootless ($userns_conf)."
  fi
}

# Commit exact de REF (release, branche ou commit), via l'API GitHub.
resolve_commit() {
  fetch -H 'Accept: application/vnd.github.sha' "$API/commits/$1" 2>/dev/null
}

select_install_version() {
  local requested="$1" response="$2" status tag
  if [[ -n "$requested" ]]; then
    printf '%s\n' "$requested"
    return
  fi
  if status="$(fetch --output "$response" --write-out '%{http_code}' "$API/releases/latest")"; then
    tag="$(sed -nE 's/^[[:space:]]*\{?[[:space:]]*"tag_name"[[:space:]]*:[[:space:]]*"([A-Za-z0-9._\/-]+)".*/\1/p' "$response")"
    [[ "$tag" =~ ^[A-Za-z0-9._/-]+$ ]] ||
      die "réponse GitHub inattendue pour la dernière release : réessayez ou indiquez --version"
    printf '%s\n' "$tag"
  elif [[ "$status" == 404 ]]; then
    # Un 404 peut aussi indiquer un dépôt inaccessible. Vérifier que la
    # liste publique des releases répond avant de choisir dev.
    fetch --output "$response" "$API/releases?per_page=1" ||
      die "impossible de confirmer l’absence de release GitHub : réessayez ou indiquez --version"
    warn "aucune release stable publiée : installation de la branche de développement (dev)." >&2
    printf 'dev\n'
  else
    die "impossible de récupérer la dernière release GitHub (HTTP ${status:-000}) : réessayez ou indiquez --version"
  fi
}

download_install_source() {
  local commit="$1" workdir="$2" archive="$2/src.tar.gz"
  [[ "$commit" =~ ^[0-9a-f]{40}$ ]] || die "commit GitHub invalide"
  fetch "https://codeload.github.com/$REPO/tar.gz/$commit" -o "$archive" ||
    die "téléchargement du commit $commit impossible"
  tar -tzf "$archive" | awk '$0 ~ /^\// || $0 ~ /(^|\/)\.\.(\/|$)/ { bad = 1 } END { exit bad }' ||
    die "archive du code source inattendue"
  mkdir "$workdir/src"
  tar -xzf "$archive" -C "$workdir/src" --strip-components=1 --no-same-owner
}

# ------------------------------------------------------------------ Mode Docker Compose

compose_install() {
  local env="$COMPOSE_DIR/.env" draft="$COMPOSE_DIR/.initializing.env"
  dc() { docker compose --project-directory "$COMPOSE_DIR" "$@"; }

  if ! $first_install; then
    step "Sauvegarde avant mise à jour"
    quietly "$tmp/backup.log" dc up -d --wait postgres || die "PostgreSQL ne démarre pas"
    quietly "$tmp/backup.log" "$COMPOSE_DIR/backup.sh" backup || die "la sauvegarde a échoué : mise à jour annulée"
    log "Archive dans /var/backups/deployops."
  fi

  step "Fichiers d'installation ($COMPOSE_DIR)"
  install -d -m 0750 "$COMPOSE_DIR"
  install -m 0644 "$src/deploy/compose/compose.yaml" "$src/deploy/compose/compose.lan.yaml" \
    "$src/deploy/compose/traefik.yaml" "$src/deploy/compose/env.example" "$COMPOSE_DIR/"
  install -m 0755 "$src/deploy/compose/setup.sh" "$src/deploy/backup.sh" "$COMPOSE_DIR/"
  if [[ -n "$acme_ca" ]]; then
    insert_ca_server "$COMPOSE_DIR/traefik.yaml" "$acme_ca"
  fi

  if [[ -z "$existing" ]]; then
    install -m 0600 "$COMPOSE_DIR/env.example" "$draft"
    write_exposure_compose "$draft" "$COMPOSE_DIR"
    mv -f -- "$draft" "$env"
  fi
  env_set "$env" DEPLOYOPS_IMAGE "$image"
  # Mots de passe, clé de chiffrement, groupe Docker, répertoire de données.
  "$COMPOSE_DIR/setup.sh" 2>&1 | sed 's/^/    /'
  install_reconfigure "$src"

  step "Démarrage (migrations, puis API et Worker)"
  if ! quietly "$tmp/up.log" dc up -d --wait --remove-orphans; then
    dc ps -a >&2 || true
    die "les services n'ont pas démarré : sudo docker compose --project-directory $COMPOSE_DIR logs (docs/installation/docker-compose.md#diagnostic)"
  fi
  log "Services en marche."

  if $first_install && [[ -n "$admin_email" ]]; then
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

# configure_redis_appendonly FICHIER : AOF pour que les tâches en attente
# survivent à un redémarrage. Redémarre Redis si le fichier change.
configure_redis_appendonly() {
  local conf="$1"
  [[ -f "$conf" ]] || return 0
  if ! grep -q '^appendonly yes' "$conf"; then
    sed -i 's/^appendonly no/appendonly yes/' "$conf"
    grep -q '^appendonly yes' "$conf" || echo 'appendonly yes' >>"$conf"
    systemctl restart redis-server
  fi
}

# Paquets manquants pour l'API et le Worker natifs (un par ligne).
native_missing_packages() {
  if ! command -v psql >/dev/null 2>&1 || ! systemctl cat postgresql.service >/dev/null 2>&1; then
    printf '%s\n' postgresql
  fi
  if ! command -v redis-server >/dev/null 2>&1 || ! systemctl cat redis-server.service >/dev/null 2>&1; then
    printf '%s\n' redis-server
  fi
  if ! command -v openssl >/dev/null 2>&1; then
    printf '%s\n' openssl
  fi
  if ! command -v setpriv >/dev/null 2>&1; then
    printf '%s\n' util-linux
  fi
}

# Installe et démarre PostgreSQL, Redis et les outils que les services natifs
# utilisent, s'ils manquent. Idempotent : une mise à jour ne réécrit pas le
# mot de passe (créé plus loin, à la première installation seulement).
install_native_dependencies() {
  local missing=() pkg
  command -v apt-get >/dev/null 2>&1 || die "le mode natif s'installe avec apt (Debian ou Ubuntu)"
  while IFS= read -r pkg; do
    [[ -n "$pkg" ]] && missing+=("$pkg")
  done < <(native_missing_packages)
  export DEBIAN_FRONTEND=noninteractive
  if ((${#missing[@]})); then
    step "PostgreSQL, Redis et composants natifs"
    log "Installation : ${missing[*]}"
    apt-get update -qq || die "impossible de mettre à jour l'index apt pour installer PostgreSQL et Redis"
    apt-get install -y -qq "${missing[@]}" >/dev/null ||
      die "installation impossible : ${missing[*]}"
  fi
  systemctl enable --now postgresql redis-server >/dev/null 2>&1 ||
    die "PostgreSQL ou Redis ne démarre pas (systemctl status postgresql redis-server)"
  configure_redis_appendonly /etc/redis/redis.conf
}

version_at_least() {
  [[ -n "$1" && -n "$2" ]] || return 1
  [[ "$(printf '%s\n' "$2" "$1" | sort -V | head -n 1)" == "$2" ]]
}

required_go_version() { awk '/^go / { print $2; exit }' "$1/go.mod"; }
required_node_version() {
  sed -n 's/.*"node": ">=\([0-9][0-9.]*\)".*/\1/p' "$1/web/package.json" | head -n 1
}
required_pnpm_version() {
  sed -n 's/.*"packageManager": "pnpm@\([0-9][0-9.]*\).*/\1/p' "$1/web/package.json" | head -n 1
}

linux_arch_go() {
  case "$(uname -m)" in
    x86_64 | amd64) printf 'amd64' ;;
    aarch64 | arm64) printf 'arm64' ;;
    *) die "architecture non prise en charge pour Go : $(uname -m)" ;;
  esac
}
linux_arch_node() {
  case "$(uname -m)" in
    x86_64 | amd64) printf 'x64' ;;
    aarch64 | arm64) printf 'arm64' ;;
    *) die "architecture non prise en charge pour Node.js : $(uname -m)" ;;
  esac
}

download_or_die() {
  local url="$1" dest="$2" what="$3" host
  if ! curl_https "$url" "$dest"; then
    host="$(https_host "$url")"
    die "impossible de télécharger ${what} depuis ${host}:443.
${curl_https_detail}
Vérifiez la résolution de ${host} (getent ahosts ${host}) et une route jusqu'au port 443."
  fi
  if [[ "$curl_used_ipv4" == true ]]; then
    log "$(https_host "$url") joint en IPv4."
  fi
}

# Compile l'API, le Worker et l'interface depuis SRC, sans Docker.
# Dépose les binaires dans $tmp et l'interface dans $tmp/web.
build_native_from_source() {
  local src="$1" gover nver pver have pkgs=() mem_kb url archive node_pin="22.23.5"
  gover="$(required_go_version "$src")"
  nver="$(required_node_version "$src")"
  pver="$(required_pnpm_version "$src")"
  [[ "$gover" =~ ^[0-9]+\.[0-9]+ ]] || die "version de Go illisible dans $src/go.mod"
  [[ "$nver" =~ ^[0-9]+\.[0-9]+ ]] || die "version de Node.js illisible dans $src/web/package.json"
  [[ "$pver" =~ ^[0-9]+\.[0-9]+ ]] || die "version de pnpm illisible dans $src/web/package.json"
  command -v git >/dev/null 2>&1 || pkgs+=(git)
  [[ -s /etc/ssl/certs/ca-certificates.crt ]] || pkgs+=(ca-certificates)
  if ((${#pkgs[@]})); then
    export DEBIAN_FRONTEND=noninteractive
    apt-get update -qq || die "impossible de mettre à jour l'index apt"
    apt-get install -y -qq "${pkgs[@]}" >/dev/null || die "installation impossible : ${pkgs[*]}"
  fi
  mem_kb="$(awk '/^MemTotal:/ { print $2 }' /proc/meminfo 2>/dev/null || echo 0)"
  if ((mem_kb > 0 && mem_kb < 3500000)); then
    warn "$((mem_kb / 1024)) Mo de RAM : la compilation de l'API et de l'interface peut manquer de mémoire."
  fi
  have="$(go version 2>/dev/null | awk '{ print $3 }' || true)"
  have="${have#go}"
  if ! version_at_least "$have" "$gover"; then
    step "Installation de Go ${gover}"
    url="https://go.dev/dl/go${gover}.linux-$(linux_arch_go).tar.gz"
    archive="$tmp/go.tgz"
    download_or_die "$url" "$archive" "Go ${gover}"
    rm -rf "$tmp/go-extract"
    mkdir "$tmp/go-extract"
    tar -xzf "$archive" -C "$tmp/go-extract"
    rm -rf /usr/local/lib/deployops/go
    install -d /usr/local/lib/deployops
    mv "$tmp/go-extract/go" /usr/local/lib/deployops/go
  fi
  have="$(node -v 2>/dev/null || true)"
  have="${have#v}"
  if ! version_at_least "$have" "$nver"; then
    step "Installation de Node.js ${nver} ou plus récent"
    # Archive officielle de la version épinglée par le dépôt (engines exige un minimum).
    version_at_least "$node_pin" "$nver" || node_pin="$nver"
    url="https://nodejs.org/dist/v${node_pin}/node-v${node_pin}-linux-$(linux_arch_node).tar.gz"
    archive="$tmp/node.tgz"
    download_or_die "$url" "$archive" "Node.js ${node_pin}"
    rm -rf /usr/local/lib/deployops/node
    mkdir -p /usr/local/lib/deployops/node
    tar -xzf "$archive" -C /usr/local/lib/deployops/node --strip-components=1
  fi
  [[ -x /usr/local/lib/deployops/go/bin/go ]] && PATH="/usr/local/lib/deployops/go/bin:$PATH"
  [[ -x /usr/local/lib/deployops/node/bin/node ]] && PATH="/usr/local/lib/deployops/node/bin:$PATH"
  export PATH
  hash -r
  step "Compilation de l'API et du Worker"
  if ! (
    cd "$src" &&
      CGO_ENABLED=0 GOFLAGS=-trimpath go build -ldflags "-s -w" -o "$tmp/deployops-api" ./cmd/api &&
      CGO_ENABLED=0 GOFLAGS=-trimpath go build -ldflags "-s -w" -o "$tmp/deployops-worker" ./cmd/worker
  ) >"$tmp/go-build.log" 2>&1; then
    tail -n 40 "$tmp/go-build.log" >&2
    die "la compilation a échoué"
  fi
  step "Construction de l'interface web"
  if ! (
    cd "$src/web" &&
      COREPACK_ENABLE_DOWNLOAD_PROMPT=0 corepack enable &&
      COREPACK_ENABLE_DOWNLOAD_PROMPT=0 corepack prepare "pnpm@${pver}" --activate &&
      pnpm install --frozen-lockfile &&
      pnpm build
  ) >"$tmp/web-build.log" 2>&1; then
    tail -n 40 "$tmp/web-build.log" >&2
    die "la construction de l'interface web a échoué"
  fi
  [[ -f "$src/web/dist/index.html" ]] || die "interface web absente après la compilation"
  rm -rf "$tmp/web"
  mkdir "$tmp/web"
  cp -a "$src/web/dist/." "$tmp/web/"
  log "Binaires et interface compilés sur l'hôte."
}

native_install() {
  local pw="" key id api_addr draft="$ETC_DIR/.initializing.env"
  export DEBIAN_FRONTEND=noninteractive

  # Avant la sauvegarde : une mise à jour doit retrouver PostgreSQL et Redis.
  install_native_dependencies
  if ! $first_install; then
    step "Sauvegarde avant mise à jour"
    install -m 0755 "$src/deploy/backup.sh" /usr/local/bin/deployops-backup
    quietly "$tmp/backup.log" env DEPLOYOPS_MODE=native deployops-backup backup || die "la sauvegarde a échoué : mise à jour annulée"
    log "Archive dans /var/backups/deployops."
  elif [[ -z "$existing" ]]; then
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

  if [[ "${native_without_docker:-false}" == true ]]; then
    step "Binaires et interface web (compilés sur l'hôte)"
    [[ -f "$tmp/deployops-api" && -f "$tmp/deployops-worker" && -f "$tmp/web/index.html" ]] ||
      die "binaires ou interface absents après la compilation"
  else
    step "Binaires et interface web (extraits de $image)"
    id="$(docker create "$image")"
    docker cp "$id:/usr/local/bin/deployops-api" "$tmp/deployops-api"
    docker cp "$id:/usr/local/bin/deployops-worker" "$tmp/deployops-worker"
    docker cp "$id:/usr/share/deployops/web" "$tmp/web"
    docker rm "$id" >/dev/null
    [[ -f "$tmp/web/index.html" ]] || die "interface web absente de l'image $image"
  fi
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
    install -m 0600 "$src/deploy/systemd/deployops.env.example" "$draft"
    key="$(deployops-api generate-encryption-key)"
    env_set "$draft" DEPLOYOPS_DATABASE_URL "postgres://deployops:$pw@127.0.0.1:5432/deployops?sslmode=disable"
    env_set "$draft" DEPLOYOPS_ENCRYPTION_KEY "$key"
    write_exposure_native "$draft" "$ETC_DIR"
    mv -f -- "$draft" "$NATIVE_ENV"
    log "Configuration : $NATIVE_ENV (0600, root)."
  fi
  install_reconfigure "$src"

  step "Services systemd"
  install -m 0644 "$src"/deploy/systemd/*.service /etc/systemd/system/
  if [[ "${native_without_docker:-false}" == true ]]; then
    # Les unités Traefik, BuildKit et cloudflared lancent des conteneurs.
    # Sans Docker, l'API et le Worker démarrent seuls : Requires= et le groupe
    # docker empêcheraient systemd de les lancer.
    install -d /etc/systemd/system/deployops-api.service.d \
      /etc/systemd/system/deployops-worker.service.d
    cat >/etc/systemd/system/deployops-api.service.d/without-docker.conf <<'EOF'
[Unit]
Requires=
After=
After=network-online.target postgresql.service redis-server.service
EOF
    cat >/etc/systemd/system/deployops-worker.service.d/without-docker.conf <<'EOF'
[Unit]
Requires=
After=
After=network-online.target postgresql.service redis-server.service deployops-api.service

[Service]
SupplementaryGroups=
EOF
    env_set "$NATIVE_ENV" DEPLOYOPS_API_ADDR "127.0.0.1:8080"
  else
    rm -f -- /etc/systemd/system/deployops-api.service.d/without-docker.conf \
      /etc/systemd/system/deployops-worker.service.d/without-docker.conf
    if [[ -f "$NATIVE_ENV" && "$(env_get "$NATIVE_ENV" DEPLOYOPS_API_ADDR)" == "127.0.0.1:8080" ]]; then
      env_set "$NATIVE_ENV" DEPLOYOPS_API_ADDR "172.31.250.1:8080"
    fi
  fi
  systemctl daemon-reload
  local units=()
  if [[ "${native_without_docker:-false}" == true ]]; then
    units=(deployops-api deployops-worker)
    systemctl disable --now --quiet deployops-buildkitd deployops-traefik deployops-cloudflared >/dev/null 2>&1 || true
    log "Sans Docker : Traefik et BuildKit ne sont pas démarrés. L'API écoute sur 127.0.0.1:8080."
  else
    units=("${UNITS[@]}")
    if [[ -f "$ETC_DIR/cloudflared.env" ]]; then
      units+=(deployops-cloudflared)
    fi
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

  if $first_install && [[ -n "$admin_email" ]]; then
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

# ------------------------------------------------------------------ Reconfiguration

restart_exposure() {
  local requested="$1" out="$2"
  local units=(deployops-traefik deployops-api deployops-worker)
  if [[ "${native_without_docker:-false}" == true ]]; then
    units=(deployops-api deployops-worker)
  fi
  if [[ "$mode" == compose ]]; then
    # cloudflared n'est plus dans un profil actif : retiré explicitement.
    if [[ "$requested" != cloudflare-tunnel ]]; then
      docker ps -aq --filter label=com.docker.compose.project=deployops --filter label=com.docker.compose.service=cloudflared |
        xargs -r docker rm -f >/dev/null || return 1
    fi
    if ! quietly "$out" dc up -d --wait --remove-orphans; then
      dc ps -a >&2 || true
      return 1
    fi
  else
    if [[ "${native_without_docker:-false}" == true ]]; then
      systemctl daemon-reload || return 1
      if ! quietly "$out" systemctl restart "${units[@]}"; then
        systemctl --no-pager status "${units[@]}" >&2 || true
        return 1
      fi
      return 0
    fi
    systemctl daemon-reload || return 1
    if [[ "$requested" == cloudflare-tunnel ]]; then
      systemctl enable --quiet deployops-cloudflared || return 1
      units+=(deployops-cloudflared)
    elif [[ -f /etc/systemd/system/deployops-cloudflared.service ]]; then
      systemctl disable --now --quiet deployops-cloudflared || return 1
    fi
    if ! quietly "$out" systemctl restart "${units[@]}"; then
      systemctl --no-pager status "${units[@]}" >&2 || true
      return 1
    fi
  fi
}

# Vérifie la route de la console via Traefik sans dépendre du DNS ni du
# certificat public, qui peut n'être provisionné qu'après la bascule.
console_ready() {
  local host scheme=http address=127.0.0.1 port=80 binding="" status
  host="$(console_host "$url")"
  case "$exposure" in
    lan) address="$ipv4"; port="$http_port" ;;
    direct)
      scheme=https
      if [[ "$mode" == compose ]]; then binding="$(env_get "$target/.env" HTTPS_PORT)"; fi
      binding="${binding:-443}"
      port="${binding##*:}"
      if [[ "$binding" == *:* ]]; then address="${binding%:*}"; fi
      if [[ "$address" == 0.0.0.0 ]]; then address=127.0.0.1; fi
      if [[ "$address" == '[::]' ]]; then address='[::1]'; fi
      ;;
  esac
  if [[ "${native_without_docker:-false}" == true ]]; then
    scheme=http
    address=127.0.0.1
    port=8080
  fi
  status="$(curl -ksS --noproxy '*' --max-time 4 --resolve "$host:$port:$address" \
    -o /dev/null -w '%{http_code}' "$scheme://$host:$port/ready")" || return 1
  [[ "$status" == 200 ]]
}

restore_exposure() {
  local file
  for file in "${previous_files[@]}"; do
    if [[ -f "$backup_dir/$file" ]]; then
      cp -p -- "$backup_dir/$file" "$target/$file" || return 1
    else
      rm -f -- "$target/$file" || return 1
    fi
  done
  restart_exposure "$previous_exposure" "$tmp/rollback.log"
}

# Le sous-shell conserve le trap de nettoyage de l'installateur appelant.
reconfigure_install() (
  target="$1"
  if [[ "$mode" == compose ]]; then
    [[ -f "$target/compose.lan.yaml" ]] ||
      die "$target/compose.lan.yaml absent : mettez d'abord DeployOps à jour (relancez la commande d'installation)"
    previous_files=(.env)
    dc() { docker compose --project-directory "$target" "$@"; }
  else
    previous_files=(deployops.env traefik.env cloudflared.env)
  fi
  previous_exposure="$(exposure_of "$target/${previous_files[0]}")"
  backup_dir="$(mktemp -d "$target/.reconfigure.XXXXXX")"
  for file in "${previous_files[@]}"; do
    if [[ -f "$target/$file" ]]; then cp -p -- "$target/$file" "$backup_dir/"; fi
  done
  trap '
    status=$?
    trap - EXIT HUP INT TERM
    if ((status == 0)); then
      rm -rf -- "${backup_dir:?}"
    elif restore_exposure; then
      rm -rf -- "${backup_dir:?}"
      warn "La configuration précédente a été restaurée et les services relancés."
    else
      warn "Le retour à la configuration précédente a échoué. Les réglages sauvegardés sont dans $backup_dir."
    fi
    exit "$status"
  ' EXIT
  trap 'exit 1' HUP INT TERM

  step "Configuration"
  if [[ "$mode" == compose ]]; then
    write_exposure_compose "$target/.env" "$target"
  else
    write_exposure_native "$target/deployops.env" "$target"
  fi
  step "Redémarrage"
  restart_exposure "$exposure" "$tmp/up.log" || die "les services n'ont pas redémarré"
  wait_for "console via Traefik" 120 console_ready
  log "Services en marche."
)

# ------------------------------------------------------------------ Récapitulatif

summary() {
  local config console exposure address host
  if [[ "$mode" == compose ]]; then config="$COMPOSE_DIR/.env"; else config="$NATIVE_ENV"; fi
  console="$(env_get "$config" DEPLOYOPS_PUBLIC_URL)"
  exposure="$(exposure_of "$config")"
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
  if $reconfigure; then
    printf '  %sDeployOps est reconfiguré%s.\n\n' "$bold" "$reset"
  elif ! $first_install; then
    printf '  %sDeployOps est à jour%s (%s).\n\n' "$bold" "$reset" "$label"
  else
    printf '  %sDeployOps est installé%s (%s).\n\n' "$bold" "$reset" "$label"
  fi
  printf '  Console        : %s%s%s\n' "$bold" "$console" "$reset"
  printf '  Exposition     : %s\n' "$(exposure_label "$exposure")"
  if [[ "$mode" == compose ]]; then
    printf '  Mode           : Docker Compose, projet « deployops »\n'
    printf '  Configuration  : %s\n' "$config"
    printf '  Sauvegarde     : sudo %s/backup.sh backup\n' "$COMPOSE_DIR"
  else
    printf '  Mode           : natif, services systemd deployops-*\n'
    if [[ "${native_without_docker:-false}" == true ]]; then
      printf '  API            : http://127.0.0.1:8080\n'
      printf '  Sans Docker    : Traefik et BuildKit ne sont pas démarrés.\n'
    fi
    printf '  Configuration  : %s\n' "$config"
    printf '  Sauvegarde     : sudo DEPLOYOPS_MODE=native deployops-backup backup\n'
  fi
  printf '  Données        : %s\n' "$DATA_DIR"
  printf '  Mise à jour    : relancez la même commande d'"'"'installation (exposition conservée)\n'
  printf '  Reconfigurer   : sudo deployops-reconfigure (changer d'"'"'exposition)\n'

  if $reconfigure; then
    host="$(console_host "$console")"
    printf '\n  %sÀ faire maintenant%s\n' "$bold" "$reset"
    case "$exposure" in
      lan) printf '  Ouvrez %s depuis un poste du réseau local ; les domaines des applications\n  doivent résoudre vers %s dans le DNS local.\n' "$console" "$address" ;;
      direct) printf '  Faites pointer %s et les domaines vers %s (ports 80 et 443 ouverts).\n' "$host" "$address" ;;
      cloudflare-tunnel) printf '  Dans le tunnel Cloudflare, publiez %s vers http://deployops-traefik:80.\n' "$host" ;;
    esac
  fi

  if $first_install; then
    printf '\n  %sÀ faire maintenant%s\n' "$bold" "$reset"
    printf '  1. %sCopiez DEPLOYOPS_ENCRYPTION_KEY hors du serveur%s (%s) :\n' "$yellow" "$reset" "$config"
    printf '     sans elle, les secrets sont irrécupérables, même avec une sauvegarde.\n'
    host="$(console_host "$console")"
    case "$exposure" in
      lan) printf '  2. Ouvrez %s depuis un poste du réseau local (aucun accès depuis Internet) ;\n     les noms locaux des applications doivent résoudre vers %s.\n' "$console" "$address" ;;
      cloudflare-tunnel) printf '  2. Dans le tunnel Cloudflare, publiez %s vers http://deployops-traefik:80.\n' "$host" ;;
      *) printf '  2. Faites pointer %s vers %s (ports 80 et 443 ouverts).\n' "$host" "$address" ;;
    esac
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
  local first_install=false install_dir marker
  mode="" url="" ipv4="" ipv6="" tunnel=false admin_email="" acme_email="" acme_ca=""
  version="" image="" source_dir="" install_docker=false assume_yes=false
  label="" src="" existing="" admin_later="" exposure="" http_port=80 reconfigure=false
  native_without_docker=false compose_version="" curl_used_ipv4=false curl_https_detail=""
  # Copie installée (deployops-reconfigure) : reconfiguration seulement.
  if [[ "${0##*/}" == "${RECONFIGURE_BIN##*/}" ]]; then reconfigure=true; fi
  tunnel_token="${DEPLOYOPS_TUNNEL_TOKEN:-}"
  admin_password="${DEPLOYOPS_ADMIN_PASSWORD:-}"

  while (($#)); do
    case "$1" in
      --mode) mode="${2:-}"; shift ;;
      --url) url="${2:-}"; shift ;;
      --ipv4) ipv4="${2:-}"; shift ;;
      --ipv6) ipv6="${2:-}"; shift ;;
      --tunnel) tunnel=true ;;
      --exposure) exposure="${2:-}"; shift ;;
      --reconfigure) reconfigure=true ;;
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
  if $tunnel; then
    [[ -z "$exposure" || "$exposure" == cloudflare-tunnel ]] || die "--tunnel et --exposure $exposure sont incompatibles"
    exposure=cloudflare-tunnel
  fi
  [[ -z "$exposure" || " ${EXPOSURES[*]} " == *" $exposure "* ]] || die "--exposure : lan, direct ou cloudflare-tunnel"

  tmp="$(mktemp -d)"
  trap 'status=$?; rm -rf -- "${tmp:?}"; if ((status != 0)); then printf "\n%s%s%s\n" "$red" "L'"'"'installation n'"'"'a pas abouti. Corrigez la cause indiquée, puis relancez le script." "$reset" >&2; fi' EXIT

  if $reconfigure; then
    printf '\n  %sDeployOps%s  %sreconfiguration de l'"'"'exposition%s\n' "$bold" "$reset" "$dim" "$reset"
  else
    printf '\n  %sDeployOps%s  %sinstallation et mise à jour%s\n' "$bold" "$reset" "$dim" "$reset"
  fi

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
  elif $reconfigure; then
    die "aucune installation de DeployOps à reconfigurer ($COMPOSE_DIR, $ETC_DIR) : installez-la d'abord"
  fi
  # Mise à jour : l'exposition enregistrée est conservée, sans question.
  if [[ -n "$existing" ]] && ! $reconfigure; then
    if [[ "$mode" == compose ]]; then keep_exposure "$COMPOSE_DIR/.env"; else keep_exposure "$NATIVE_ENV"; fi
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
  if [[ "$mode" == compose ]]; then install_dir="$COMPOSE_DIR"; else install_dir="$ETC_DIR"; fi
  marker="$install_dir/.installation-incomplete"
  if [[ -z "$existing" || -f "$marker" ]]; then
    first_install=true
    if $reconfigure; then
      die "installation inachevée : relancez install.sh avant de changer son exposition"
    fi
  fi
  if [[ "$mode" == native ]]; then
    [[ -d /run/systemd/system ]] || die "le mode natif requiert systemd comme gestionnaire de services"
    command -v apt-get >/dev/null 2>&1 ||
      die "le mode natif s'installe sur Debian ou Ubuntu (apt) ; ailleurs : --mode compose, ou docs/installation/native.md"
    install_native_dependencies
    if command -v docker >/dev/null 2>&1; then
      step "Docker"
      verify_docker_toolchain
      configure_unprivileged_userns
    else
      native_without_docker=true
      log "Docker est absent : PostgreSQL et Redis viennent de la distribution, les binaires seront compilés sur l'hôte."
    fi
  else
    local mem_kb
    mem_kb="$(awk '/^MemTotal:/ { print $2 }' /proc/meminfo 2>/dev/null || echo 0)"
    warn_compose_image_memory "$mem_kb"
    step "Docker"
    if docker_install_prompt_applies; then
      if $install_docker || { $interactive && confirm "Docker Engine est absent. L'installer depuis le dépôt officiel de Docker ?"; }; then
        install_docker_engine
      else
        die "Docker Engine 25+ est requis (https://docs.docker.com/engine/install/), ou relancez avec --install-docker"
      fi
    fi
    verify_docker_toolchain
    configure_unprivileged_userns
  fi

  # ---------------------------------------------------------------- Exposition et configuration
  # Première installation ou reconfiguration : mode choisi parmi trois,
  # indépendants (ADR-017) ; jamais Cloudflare Tunnel sans le choisir.
  if [[ -z "$existing" ]] || $reconfigure; then
    local suggested
    suggested="$(default_exposure)"
    if $reconfigure && [[ -z "$exposure$url" ]] && ! $tunnel; then
      if [[ "$mode" == compose ]]; then suggested="$(exposure_of "$COMPOSE_DIR/.env")"; else suggested="$(exposure_of "$NATIVE_ENV")"; fi
    fi
    if [[ -z "$exposure" ]]; then
      if $interactive; then choose_exposure "$suggested"; else exposure="$suggested"; fi
    fi
    step "Configuration"
    log "Exposition : $(exposure_label "$exposure")"
    configure_exposure
  fi
  # La surcharge compose.lan.yaml (balise !override) demande Compose 2.24.4.
  if [[ "$mode" == compose && "$exposure" == lan ]] &&
    [[ "$(printf '%s\n' 2.24.4 "$compose_version" | sort -V | head -n 1)" != 2.24.4 ]]; then
    die "Docker Compose $compose_version : le mode lan requiert la version 2.24.4 ou plus récente (paquet docker-compose-plugin ou docker-compose-v2)"
  fi

  if $reconfigure; then
    reconfigure_install "$install_dir"
    summary
    return 0
  fi

  if $first_install; then
    if [[ -z "$admin_email" ]]; then
      ask admin_email "E-mail de l'administrateur (connexion à la console)"
    fi
    [[ -z "$admin_email" || "$admin_email" =~ ^[^[:space:]@\']+@[^[:space:]@\']+\.[^[:space:]@\']+$ ]] ||
      die "e-mail de l'administrateur invalide : $admin_email"

    if [[ -z "$existing" ]]; then
      log "Console : $url"
      case "$exposure" in
        lan) log "Réseau local : port $http_port sur $ipv4 seulement, aucun port 443, aucun Cloudflare" ;;
        direct) log "Ports 80 et 443 (${ipv4}${ipv4:+${ipv6:+ et }}${ipv6})" ;;
        cloudflare-tunnel) log "Cloudflare Tunnel : aucun port entrant" ;;
      esac
    else
      log "Reprise de l'installation ; configuration et secrets conservés."
    fi
    log "Administrateur : ${admin_email:-à créer plus tard}"
  else
    log "Exposition conservée : $(exposure_label "$exposure")"
  fi

  # ---------------------------------------------------------------- Version et image
  if [[ -n "$image" && "$native_without_docker" == true ]]; then
    die "--image requiert Docker, qui n'est pas installé"
  fi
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
    version="$(select_install_version "$version" "$tmp/release.json")"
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
    download_install_source "$commit" "$tmp"
    src="$tmp/src"
  fi

  if [[ "$native_without_docker" == true ]]; then
    build_native_from_source "$src"
  elif [[ -z "$image" ]]; then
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
  if $first_install; then
    install -d -m 0750 "$install_dir"
    install -m 0600 /dev/null "$marker"
  fi
  if [[ "$mode" == compose ]]; then
    compose_install
  else
    native_install
  fi
  if $first_install; then rm -f -- "$marker"; fi
  summary
}

# Chargé par les tests (DEPLOYOPS_INSTALL_LIB=1) : fonctions seules.
if [[ "${DEPLOYOPS_INSTALL_LIB:-}" != 1 ]]; then
  main "$@"
fi
