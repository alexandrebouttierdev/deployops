#!/usr/bin/env bash
# Désinstalle DeployOps installé par install.sh (ADR-014), dans l'un ou
# l'autre mode (Docker Compose ou systemd natif), détecté automatiquement.
#
#   curl -fsSL https://alexandrebouttierdev.github.io/deployops/uninstall.sh | sudo bash
#
# Par défaut, les services de DeployOps sont arrêtés et retirés, mais la
# configuration, la clé de chiffrement, la base et le répertoire de données
# sont conservés : relancer install.sh réinstalle DeployOps avec eux.
# --purge supprime aussi les données, après une dernière sauvegarde.
# Les applications déployées ne sont supprimées qu'avec --remove-apps.
# Docker, et en mode natif les paquets PostgreSQL et Redis, restent installés.
set -Eeuo pipefail
umask 022

readonly COMPOSE_DIR=/opt/deployops
readonly ETC_DIR=/etc/deployops
readonly NATIVE_ENV="$ETC_DIR/deployops.env"
readonly DEFAULT_DATA_DIR=/var/lib/deployops
readonly SHARE_DIR=/usr/local/share/deployops
readonly BACKUP_DIR=/var/backups/deployops
readonly USERNS_CONF=/etc/sysctl.d/60-deployops-userns.conf
readonly RECONFIGURE_BIN=/usr/local/sbin/deployops-reconfigure
readonly UNITS=(deployops-cloudflared deployops-worker deployops-api deployops-traefik deployops-buildkitd)

usage() {
  cat <<'EOF'
Désinstalle DeployOps (mode Docker Compose ou natif, détecté).

  curl -fsSL https://alexandrebouttierdev.github.io/deployops/uninstall.sh | sudo bash
  curl -fsSL https://alexandrebouttierdev.github.io/deployops/uninstall.sh | sudo bash -s -- [options]

Sans option, les services de DeployOps sont retirés mais la configuration, la
clé de chiffrement, la base et les données sont conservées : relancer la
commande d'installation réinstalle DeployOps avec elles.

Options :
  --purge          supprime aussi les données : base, configuration, clé de
                   chiffrement, répertoire de données, images construites
                   (une sauvegarde est faite d'abord dans /var/backups/deployops)
  --remove-apps    avec --purge : supprime aussi les applications déployées
                   (projets Compose dop-*), leurs volumes et leurs images
  --no-backup      avec --purge : aucune sauvegarde préalable
  -y, --yes        aucune question ni confirmation
  -h, --help       cette aide

Docker, et en mode natif PostgreSQL et Redis, restent installés. Les
sauvegardes de /var/backups/deployops ne sont jamais supprimées.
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
cancel() { printf '\n    Annulé : %s\n\n' "$*"; exit 0; }

# ------------------------------------------------------------------ Questions

# Lu depuis un tube (curl | bash) : les réponses viennent du terminal.
interactive=false
# confirm QUESTION : vrai si oui (réponse par défaut : oui).
confirm() {
  local answer=""
  read -r -p "    $1 [O/n] : " answer </dev/tty || true
  [[ -z "$answer" || "$answer" =~ ^[oOyY] ]]
}
# confirm_no QUESTION : vrai seulement si oui (réponse par défaut : non).
confirm_no() {
  local answer=""
  read -r -p "    $1 [o/N] : " answer </dev/tty || true
  [[ "$answer" =~ ^[oOyY] ]]
}

# ------------------------------------------------------------------ Outils

env_get() { [[ -f "$1" ]] || return 0; sed -n "s/^$2=//p" "$1" | tail -n 1; }

# quietly COMMANDE… : sortie dans un journal, affichée (fin) seulement en cas d'échec.
quietly() {
  local out="$tmp/command.log"
  if ! "$@" >"$out" 2>&1; then
    tail -n 30 "$out" | sed 's/^/    | /' >&2
    return 1
  fi
}

# remove_tree CHEMIN : supprime un répertoire de DeployOps. Garde-fou : chemin
# absolu dont le dernier élément contient « deployops » (jamais /, /var…).
remove_tree() {
  local path="${1%/}"
  [[ -e "$path" ]] || return 0
  if [[ "$path" != /* || "$(basename -- "$path")" != *deployops* ]]; then
    warn "$path n'est pas supprimé automatiquement (nom inattendu) : supprimez-le vous-même si besoin."
    return 0
  fi
  rm -rf -- "${path:?}"
  log "Supprimé : $path"
}

have_docker() { command -v docker >/dev/null 2>&1 && docker info >/dev/null 2>&1; }

# Retire les conteneurs, réseaux (et volumes si demandé) d'un projet Compose,
# d'après ses étiquettes : fonctionne même sans ses fichiers.
remove_project_resources() {
  local project="$1" with_volumes="$2" ids
  mapfile -t ids < <(docker ps -aq --filter "label=com.docker.compose.project=$project")
  if ((${#ids[@]})); then docker rm -f "${ids[@]}" >/dev/null; fi
  mapfile -t ids < <(docker network ls -q --filter "label=com.docker.compose.project=$project")
  if ((${#ids[@]})); then docker network rm "${ids[@]}" >/dev/null 2>&1 || true; fi
  if [[ "$with_volumes" == true ]]; then
    mapfile -t ids < <(docker volume ls -q --filter "label=com.docker.compose.project=$project")
    if ((${#ids[@]})); then docker volume rm "${ids[@]}" >/dev/null; fi
  fi
}

# ------------------------------------------------------------------ Étapes

final_backup() {
  step "Sauvegarde finale"
  if [[ "$mode" == compose ]]; then
    [[ -x "$COMPOSE_DIR/backup.sh" ]] || die "$COMPOSE_DIR/backup.sh absent : relancez avec --no-backup pour supprimer sans sauvegarde"
    quietly docker compose --project-directory "$COMPOSE_DIR" up -d --wait postgres ||
      die "PostgreSQL ne démarre pas : relancez avec --no-backup pour supprimer sans sauvegarde"
    quietly "$COMPOSE_DIR/backup.sh" backup "$BACKUP_DIR" ||
      die "la sauvegarde a échoué : rien n'a été supprimé (--no-backup pour supprimer sans sauvegarde)"
  else
    command -v deployops-backup >/dev/null 2>&1 ||
      die "deployops-backup absent : relancez avec --no-backup pour supprimer sans sauvegarde"
    quietly env DEPLOYOPS_MODE=native deployops-backup backup "$BACKUP_DIR" ||
      die "la sauvegarde a échoué : rien n'a été supprimé (--no-backup pour supprimer sans sauvegarde)"
  fi
  backup_file="$(find "$BACKUP_DIR" -maxdepth 1 -name 'deployops-*.tar.gz' -printf '%T@ %p\n' 2>/dev/null | sort -rn | head -n 1 | cut -d' ' -f2-)"
  log "Archive : ${backup_file:-$BACKUP_DIR}"
}

delete_apps() {
  local project images
  step "Applications déployées"
  for project in "${apps[@]}"; do
    quietly docker compose -p "$project" down --remove-orphans --timeout 30 || true
    remove_project_resources "$project" true
    log "Supprimée : $project (conteneurs, réseau, volumes)"
  done
  # Images des applications, construites par DeployOps : deployops/<application>.
  mapfile -t images < <(docker image ls --format '{{.Repository}}:{{.Tag}}' | grep '^deployops/' || true)
  if ((${#images[@]})); then
    docker image rm "${images[@]}" >/dev/null 2>&1 || warn "certaines images d'applications n'ont pas pu être supprimées."
    log "${#images[@]} image(s) d'applications supprimée(s)."
  fi
}

compose_uninstall() {
  local down=(down --remove-orphans --timeout 30)
  step "Services Docker Compose (projet « deployops »)"
  if $purge; then down+=(--volumes); fi
  if [[ -f "$COMPOSE_DIR/compose.yaml" ]]; then
    quietly docker compose --project-directory "$COMPOSE_DIR" "${down[@]}" ||
      warn "docker compose down a échoué : suppression d'après les étiquettes du projet."
  fi
  # Ce qui resterait (fichiers absents, profil non actif) : d'après les étiquettes.
  remove_project_resources deployops "$purge"
  if $purge; then
    log "Conteneurs, réseaux et volumes (base, Redis, cache de build) supprimés."
    remove_tree "$data_dir"
    remove_tree "$COMPOSE_DIR"
  else
    log "Conteneurs et réseaux supprimés ; volumes (base, Redis) conservés."
  fi
}

native_uninstall() {
  local unit path
  step "Services systemd"
  for unit in "${UNITS[@]}"; do
    if [[ -f "/etc/systemd/system/$unit.service" ]]; then
      systemctl disable --now --quiet "$unit" 2>/dev/null || true
      rm -f -- "/etc/systemd/system/$unit.service"
      log "Retiré : $unit"
    fi
  done
  systemctl daemon-reload
  systemctl reset-failed 'deployops-*' 2>/dev/null || true
  if have_docker; then
    docker rm -f deployops-traefik deployops-buildkitd deployops-cloudflared >/dev/null 2>&1 || true
    docker network rm deployops-edge >/dev/null 2>&1 || true
  fi
  rm -f -- /usr/local/bin/deployops-worker
  remove_tree "$SHARE_DIR"
  # deployops-api et deployops-backup restent tant que les données restent :
  # la sauvegarde et la restauration en ont besoin (vérification de la clé),
  # comme la réinstallation, qui sauvegarde d'abord.
  log "Worker et interface web supprimés ; deployops-api et deployops-backup conservés pour les sauvegardes."

  if $purge; then
    step "Données"
    if command -v psql >/dev/null 2>&1 && runuser -u postgres -- psql -qAtc 'SELECT 1' >/dev/null 2>&1; then
      runuser -u postgres -- psql -q -c 'DROP DATABASE IF EXISTS deployops WITH (FORCE)' >/dev/null
      runuser -u postgres -- psql -q -c 'DROP ROLE IF EXISTS deployops' >/dev/null
      log "Base et rôle PostgreSQL « deployops » supprimés."
    else
      warn "PostgreSQL ne répond pas : base « deployops » non supprimée."
    fi
    remove_tree "$data_dir"
    remove_tree "$ETC_DIR"
    rm -f -- /usr/local/bin/deployops-api /usr/local/bin/deployops-backup
    # userdel signale l'absence de boîte aux lettres : sans intérêt ici.
    if getent passwd deployops >/dev/null; then userdel deployops 2>/dev/null || warn "utilisateur deployops non supprimé"; fi
    if getent group deployops >/dev/null; then groupdel deployops 2>/dev/null || warn "groupe deployops non supprimé"; fi
    log "Utilisateur et groupe « deployops » supprimés."
    if have_docker; then
      docker volume rm deployops-buildkitd-cache >/dev/null 2>&1 || true
    fi
  fi
}

purge_system() {
  local images
  if [[ -f "$USERNS_CONF" ]]; then
    rm -f -- "$USERNS_CONF"
    log "Supprimé : $USERNS_CONF (réglage du noyau rétabli au prochain redémarrage)"
  fi
  if have_docker; then
    # Images construites par install.sh (deployops:<version>) ; deployops:local,
    # celle du développement, est laissée.
    mapfile -t images < <(docker image ls deployops --format '{{.Repository}}:{{.Tag}}' | grep -v ':local$' | grep -v ':<none>$' || true)
    if ((${#images[@]})); then
      docker image rm "${images[@]}" >/dev/null 2>&1 || warn "certaines images DeployOps n'ont pas pu être supprimées."
      log "Image(s) supprimée(s) : ${images[*]}"
    fi
  fi
}

summary() {
  printf '\n  %s%s%s\n\n' "$green" "DeployOps est désinstallé." "$reset"
  if $purge; then
    log "Configuration, clé de chiffrement, base et données : supprimées."
    if [[ -n "$backup_file" ]]; then
      log "Dernière sauvegarde : $backup_file"
      log "Ses secrets ne se restaurent qu'avec la copie de DEPLOYOPS_ENCRYPTION_KEY faite hors du serveur."
    fi
    log "Sauvegardes conservées dans $BACKUP_DIR (à supprimer vous-même si besoin)."
    if [[ "$mode" == native ]]; then
      log "PostgreSQL et Redis restent installés : sudo apt purge postgresql redis-server si plus rien ne s'en sert."
    fi
  else
    if [[ "$mode" == compose ]]; then
      log "Conservés : $COMPOSE_DIR/.env (configuration et clé), volumes de la base et de Redis, $data_dir."
    else
      log "Conservés : $ETC_DIR (configuration et clé), base PostgreSQL « deployops », $data_dir,"
      log "et les outils de sauvegarde (deployops-api, deployops-backup)."
    fi
    log "Réinstaller avec ces données : relancez la commande d'installation."
    log "Tout supprimer : relancez ce script avec --purge."
  fi
  if ((${#apps[@]})) && ! $remove_apps; then
    log "${#apps[@]} application(s) déployée(s) laissée(s) en place (${apps[*]}) :"
    log "sans Traefik, elles ne sont plus joignables par leurs domaines."
  fi
  log "Docker reste installé."
  printf '\n'
}

# ------------------------------------------------------------------ Programme principal

# Tout le travail se fait dans main(), appelée à la dernière ligne : lu depuis
# un tube, le script est entièrement chargé avant de s'exécuter.
main() {
  purge=false remove_apps=false backup=true assume_yes=false
  mode="" data_dir="$DEFAULT_DATA_DIR" backup_file="" apps=()

  while (($#)); do
    case "$1" in
      --purge) purge=true ;;
      --remove-apps) remove_apps=true ;;
      --no-backup) backup=false ;;
      -y | --yes) assume_yes=true ;;
      -h | --help) usage; exit 0 ;;
      *) die "option inconnue : $1 (--help pour l'aide)" ;;
    esac
    shift
  done
  if ! $assume_yes && { : </dev/tty; } 2>/dev/null; then
    interactive=true
  fi

  tmp="$(mktemp -d)"
  trap 'status=$?; rm -rf -- "${tmp:?}"; if ((status != 0)); then printf "\n%s%s%s\n" "$red" "La désinstallation n'"'"'a pas abouti. Corrigez la cause indiquée, puis relancez le script." "$reset" >&2; fi' EXIT

  printf '\n  %sDeployOps%s  %sdésinstallation%s\n' "$bold" "$reset" "$dim" "$reset"

  [[ "$(id -u)" == 0 ]] || die "lancez ce script en root : curl … | sudo bash"
  [[ "$(uname -s)" == Linux ]] || die "DeployOps s'installe sur Linux."

  # ---------------------------------------------------------------- Installation trouvée
  if [[ -f "$COMPOSE_DIR/.env" || -f "$COMPOSE_DIR/compose.yaml" ]]; then
    mode=compose
    data_dir="$(env_get "$COMPOSE_DIR/.env" DEPLOYOPS_DATA_DIR)"
  elif [[ -f "$NATIVE_ENV" || -f /etc/systemd/system/deployops-api.service || -x /usr/local/bin/deployops-api ]]; then
    mode=native
    data_dir="$(env_get "$NATIVE_ENV" DEPLOYOPS_DATA_DIR)"
  else
    log "Aucune installation de DeployOps trouvée ($COMPOSE_DIR, $ETC_DIR) : rien à faire."
    exit 0
  fi
  data_dir="${data_dir:-$DEFAULT_DATA_DIR}"
  if [[ "$mode" == compose ]] && ! have_docker; then
    die "Docker ne répond pas : il est nécessaire pour retirer les services (systemctl start docker ?)"
  fi
  if have_docker; then
    mapfile -t apps < <(docker compose ls -aq --filter name=dop- 2>/dev/null | grep '^dop-' || true)
  fi

  # ---------------------------------------------------------------- Choix
  if $interactive && ! $purge; then
    if confirm_no "Supprimer aussi les données (base, configuration, clé de chiffrement) ? Irréversible."; then
      purge=true
    fi
  fi
  if $interactive && $purge && ! $remove_apps && ((${#apps[@]})); then
    if confirm_no "Supprimer aussi les ${#apps[@]} application(s) déployée(s) (${apps[*]}) et leurs volumes ?"; then
      remove_apps=true
    fi
  fi
  if $remove_apps && ! $purge; then
    die "--remove-apps va avec --purge : les applications sont décrites par la base de DeployOps"
  fi
  step "Désinstallation ($([[ "$mode" == compose ]] && echo "Docker Compose" || echo "natif, systemd"))"
  log "Retirés  : services DeployOps (API, Worker, Traefik, BuildKit$([[ "$mode" == compose ]] && echo ", PostgreSQL, Redis"))."
  if $purge; then
    log "Supprimés : base, configuration, clé de chiffrement, $data_dir, images construites."
    if $backup; then
      log "Sauvegarde finale d'abord, dans $BACKUP_DIR."
    else
      warn "aucune sauvegarde (--no-backup) : les données seront perdues."
    fi
  else
    log "Conservés : configuration, clé de chiffrement, base et $data_dir."
  fi
  if ((${#apps[@]})); then
    if $remove_apps; then
      log "Applications supprimées, avec leurs volumes : ${apps[*]}."
    else
      log "Applications laissées en place : ${apps[*]}."
    fi
  fi

  if $interactive; then
    if $purge; then
      printf '    %sLa clé DEPLOYOPS_ENCRYPTION_KEY sera supprimée : sans copie hors du serveur, aucune sauvegarde ne pourra restaurer les secrets.%s\n' "$yellow" "$reset"
      local word=""
      read -r -p "    Tapez « supprimer » pour confirmer : " word </dev/tty || true
      [[ "$word" == supprimer ]] || cancel "rien n'a été supprimé."
    else
      confirm "Désinstaller ?" || cancel "rien n'a été modifié."
    fi
  elif ! $assume_yes; then
    die "aucun terminal pour confirmer : relancez avec --yes"
  fi

  # ---------------------------------------------------------------- Exécution
  if $purge && $backup; then
    final_backup
  fi
  if $remove_apps && ((${#apps[@]})); then
    delete_apps
  fi
  if [[ "$mode" == compose ]]; then
    compose_uninstall
  else
    native_uninstall
  fi
  # Commande de reconfiguration (install.sh --reconfigure) : sans services,
  # elle n'a plus d'objet ; la réinstallation la remet en place.
  rm -f -- "$RECONFIGURE_BIN"
  if $purge; then
    purge_system
  fi
  summary
}

main "$@"
