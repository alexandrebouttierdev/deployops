#!/usr/bin/env bash
# Sauvegarde et restauration de DeployOps (ADR-014).
#
#   backup.sh backup  [RÉPERTOIRE]   archive dans RÉPERTOIRE (défaut /var/backups/deployops)
#   backup.sh restore ARCHIVE        restaure ARCHIVE (arrête puis relance l'API et le Worker)
#
# L'archive contient la base (pg_dump, format custom), les rapports de
# sécurité et les projets Compose actifs du répertoire de données, et un
# manifeste avec l'identifiant PUBLIC de la clé de chiffrement. Elle ne
# contient JAMAIS la clé : sauvegardez-la séparément (docs/installation/backup.md).
# Sans la clé, les secrets de l'archive sont irrécupérables.
#
# Mode (variable DEPLOYOPS_MODE) :
#   compose (défaut) : installation Docker Compose dans DEPLOYOPS_COMPOSE_DIR
#                      (défaut : répertoire de ce script) ;
#   native           : installation systemd, configuration dans
#                      DEPLOYOPS_ENV_FILE (défaut /etc/deployops/deployops.env).
# DEPLOYOPS_BACKUP_KEEP : nombre d'archives conservées (défaut 14).
set -euo pipefail
umask 077

MODE="${DEPLOYOPS_MODE:-compose}"
COMPOSE_DIR="${DEPLOYOPS_COMPOSE_DIR:-$(cd "$(dirname "$0")" && pwd)}"
ENV_FILE="${DEPLOYOPS_ENV_FILE:-/etc/deployops/deployops.env}"
KEEP="${DEPLOYOPS_BACKUP_KEEP:-14}"
# Sous-répertoires du répertoire de données à conserver ; les autres
# (builds, scan-cache, traefik) sont régénérés.
DATA_SUBDIRS=(reports compose)

WORK=""
trap 'rm -rf "${WORK:-}"' EXIT

die() { echo "backup.sh: $*" >&2; exit 1; }
log() { echo "[$(date -u +%H:%M:%S)] $*" >&2; }

# ------------------------------------------------------------ Accès selon le mode
case "$MODE" in
  compose)
    [[ -f "$COMPOSE_DIR/compose.yaml" ]] || die "compose.yaml introuvable dans $COMPOSE_DIR"
    dc() { docker compose --project-directory "$COMPOSE_DIR" "$@"; }
    env_value() { sed -n "s/^$1=//p" "$COMPOSE_DIR/.env" | tail -n 1; }
    data_dir() { local d; d="$(env_value DEPLOYOPS_DATA_DIR)"; echo "${d:-/var/lib/deployops}"; }
    pg_dump_db() { dc exec -T postgres pg_dump -U deployops -d deployops --format=custom; }
    # La base en service n'est renommée qu'une fois le dump chargé et vérifié
    # dans deployops_restore. Elle reste sous deployops_previous jusqu'au
    # redémarrage validé.
    psql_admin() { dc exec -T postgres psql -q -U deployops -d postgres -v ON_ERROR_STOP=1 "$@" </dev/null; }
    stage_database() {
      psql_admin -c "DROP DATABASE IF EXISTS deployops_restore WITH (FORCE)" \
        -c "CREATE DATABASE deployops_restore OWNER deployops" || return 1
      if ! dc exec -T postgres pg_restore -U deployops -d deployops_restore --no-owner --exit-on-error; then
        psql_admin -c "DROP DATABASE IF EXISTS deployops_restore WITH (FORCE)" || true
        return 1
      fi
      # Une base DeployOps a une table goose : on ne bascule pas un dump illisible.
      if ! dc exec -T postgres psql -q -U deployops -d deployops_restore -v ON_ERROR_STOP=1 \
        -c "SELECT version_id FROM goose_db_version LIMIT 1" </dev/null; then
        psql_admin -c "DROP DATABASE IF EXISTS deployops_restore WITH (FORCE)" || true
        return 1
      fi
    }
    switch_database() {
      local existing
      existing="$(psql_admin -tA -c "SELECT datname FROM pg_database WHERE datname = 'deployops_previous'")" || return 1
      if [[ -n "$existing" ]]; then
        echo "backup.sh: la base de secours deployops_previous existe déjà (restauration précédente non finalisée)." >&2
        echo "backup.sh: la base en service est deployops. Vérifiez les deux avant d'en supprimer une." >&2
        return 1
      fi
      psql_admin -c "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = 'deployops' AND pid <> pg_backend_pid()" || true
      if ! psql_admin -c "ALTER DATABASE deployops RENAME TO deployops_previous"; then
        return 1
      fi
      psql_admin -c "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = 'deployops_restore' AND pid <> pg_backend_pid()" || true
      if ! psql_admin -c "ALTER DATABASE deployops_restore RENAME TO deployops"; then
        if ! psql_admin -c "ALTER DATABASE deployops_previous RENAME TO deployops"; then
          return 2
        fi
        return 1
      fi
    }
    drop_staging() { psql_admin -c "DROP DATABASE IF EXISTS deployops_restore WITH (FORCE)"; }
    rollback_database() {
      psql_admin -c "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = 'deployops' AND pid <> pg_backend_pid()" || true
      if ! psql_admin -c "ALTER DATABASE deployops RENAME TO deployops_abandoned"; then
        return 1
      fi
      psql_admin -c "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = 'deployops_previous' AND pid <> pg_backend_pid()" || true
      if ! psql_admin -c "ALTER DATABASE deployops_previous RENAME TO deployops"; then
        psql_admin -c "ALTER DATABASE deployops_abandoned RENAME TO deployops" || true
        return 1
      fi
      psql_admin -c "DROP DATABASE IF EXISTS deployops_abandoned WITH (FORCE)"
    }
    discard_spare() { psql_admin -c "DROP DATABASE IF EXISTS deployops_previous WITH (FORCE)"; }
    api_cmd() { dc run --rm --no-deps -T migrate deployops-api "$@"; }
    stop_app() { dc stop api worker; }
    start_app() { dc up -d --wait; }
    # --no-recreate : un échec ne recycle pas l'API avec un .env déjà modifié
    # (mauvaise clé, par exemple). Les conteneurs gardent la configuration
    # avec laquelle ils tournaient.
    resume_app() { dc up -d --wait --no-recreate; }
    ;;
  native)
    [[ -r "$ENV_FILE" ]] || die "$ENV_FILE illisible (lancer en root)"
    set -a; # shellcheck disable=SC1090
    . "$ENV_FILE"; set +a
    [[ -n "${DEPLOYOPS_DATABASE_URL:-}" ]] || die "DEPLOYOPS_DATABASE_URL absent de $ENV_FILE"
    data_dir() { echo "${DEPLOYOPS_DATA_DIR:-/var/lib/deployops}"; }
    pg_dump_db() { pg_dump --dbname="$DEPLOYOPS_DATABASE_URL" --format=custom; }
    # Le dump courant est conservé jusqu'à la validation du redémarrage.
    # pg_restore du chargement lit l'entrée standard (l'archive).
    stage_database() {
      pg_dump --dbname="$DEPLOYOPS_DATABASE_URL" --format=custom > "$WORK/previous.dump" || return 1
      [[ -s "$WORK/previous.dump" ]] || return 1
      pg_restore --dbname="$DEPLOYOPS_DATABASE_URL" --clean --if-exists --no-owner --exit-on-error --single-transaction
    }
    switch_database() { return 0; }
    drop_staging() { return 0; }
    rollback_database() {
      [[ -s "${WORK:-}/previous.dump" ]] || return 1
      pg_restore --dbname="$DEPLOYOPS_DATABASE_URL" --clean --if-exists --no-owner --exit-on-error --single-transaction < "$WORK/previous.dump"
    }
    discard_spare() { rm -f "$WORK/previous.dump"; }
    api_cmd() { /usr/local/bin/deployops-api "$@"; }
    stop_app() { systemctl stop deployops-worker deployops-api; }
    start_app() { systemctl start deployops-api deployops-worker; }
    resume_app() { start_app; }
    ;;
  *) die "DEPLOYOPS_MODE inconnu : $MODE (compose ou native)" ;;
esac

# key_id : identifiant public de la clé courante, lu par verify-secrets, qui
# échoue si un secret de la base n'est pas lisible.
key_id() {
  local out
  out="$(api_cmd verify-secrets)" || { echo "$out" >&2; return 1; }
  echo "$out" >&2
  sed -n 's/^Clé courante : //p' <<<"$out"
}

# ------------------------------------------------------------ Sauvegarde
backup() {
  local dest="${1:-/var/backups/deployops}" stamp work archive data id version
  install -d -m 0700 "$dest"
  stamp="$(date -u +%Y%m%dT%H%M%SZ)"
  WORK="$(mktemp -d)"; work="$WORK"

  log "Vérification de la clé et des secrets…"
  id="$(key_id)" || die "secrets illisibles : sauvegarde annulée"
  version="$(api_cmd migrate status | awk '$1 == "applied" {v = $2} END {print v}')"

  log "Base de données…"
  pg_dump_db > "$work/database.dump"
  [[ -s "$work/database.dump" ]] || die "dump vide"

  log "Répertoire de données…"
  data="$(data_dir)"
  local present=()
  for d in "${DATA_SUBDIRS[@]}"; do
    [[ -d "$data/$d" ]] && present+=("$d")
  done
  # --files-from=/dev/null : archive vide valide sur une installation neuve.
  tar -C "$data" -cf "$work/data.tar" --numeric-owner --files-from=/dev/null "${present[@]}"

  cat > "$work/manifest" <<EOF
format=1
created_at=$stamp
mode=$MODE
encryption_key_id=$id
schema=$version
data_dir=$data
EOF
  (cd "$work" && sha256sum database.dump data.tar > SHA256SUMS)
  archive="$dest/deployops-$stamp.tar.gz"
  tar -C "$work" -czf "$archive.partial" manifest SHA256SUMS database.dump data.tar
  mv "$archive.partial" "$archive"
  log "Archive : $archive ($(du -h "$archive" | cut -f1)), clé $id"

  # Rotation : garde les KEEP archives les plus récentes.
  find "$dest" -maxdepth 1 -name 'deployops-*.tar.gz' -printf '%f\n' | sort -r | tail -n +"$((KEEP + 1))" |
    while read -r old; do rm -f -- "$dest/$old"; log "Supprimée : $old"; done
  echo "$archive"
}

# ------------------------------------------------------------ Fichiers de données
# Copie de secours avant remplacement, pour remettre l'état précédent si la
# restauration échoue après la bascule.
snapshot_data() {
  local data snap="$WORK/data-previous" d
  data="$(data_dir)"
  [[ -d "$data" ]] || return 1
  rm -rf "$snap"
  mkdir -p "$snap"
  for d in "${DATA_SUBDIRS[@]}"; do
    if [[ -d "$data/$d" ]]; then
      mkdir -p "$snap/$d"
      cp -a "$data/$d/." "$snap/$d/"
    else
      touch "$snap/.$d.absent"
    fi
  done
}

replace_data() {
  local data d
  data="$(data_dir)"
  for d in "${DATA_SUBDIRS[@]}"; do rm -rf -- "${data:?}/$d"; done
  tar -C "$data" -xf "$WORK/data.tar" --numeric-owner --same-permissions
}

restore_data_snapshot() {
  local data d
  data="$(data_dir)"
  for d in "${DATA_SUBDIRS[@]}"; do
    rm -rf -- "${data:?}/$d"
    if [[ ! -e "$WORK/data-previous/.$d.absent" && -d "$WORK/data-previous/$d" ]]; then
      mkdir -p "$data/$d"
      cp -a "$WORK/data-previous/$d/." "$data/$d/"
    fi
  done
}

# SWITCHED : la base en service contient déjà l'archive.
# FILES_REPLACED : les fichiers de données ont déjà été remplacés.
SWITCHED=0
FILES_REPLACED=0

# Affiche l'état réel après une tentative de retour arrière, puis s'arrête.
fail_restore() {
  local why="$1" db_ok=0 files_ok=0 svc_ok=0
  set +e
  stop_app
  if [[ "$SWITCHED" == 1 ]]; then
    if rollback_database; then db_ok=1; fi
  else
    drop_staging
    db_ok=1
  fi
  if [[ "$FILES_REPLACED" == 1 ]]; then
    if restore_data_snapshot; then files_ok=1; fi
  else
    files_ok=1
  fi
  if resume_app; then svc_ok=1; fi
  echo "backup.sh: $why" >&2
  if [[ "$db_ok" == 1 ]]; then
    echo "backup.sh: base : l'ancienne base est de nouveau en service." >&2
  elif [[ -s "${WORK:-}/previous.dump" ]]; then
    local spare="${TMPDIR:-/tmp}/deployops-previous.dump"
    if cp -f "$WORK/previous.dump" "$spare"; then
      echo "backup.sh: base : le retour à l'ancienne base a échoué. Son dump a été copié vers $spare." >&2
    else
      echo "backup.sh: base : le retour à l'ancienne base a échoué, et le dump de secours n'a pas pu être copié hors du répertoire temporaire." >&2
    fi
  else
    echo "backup.sh: base : le retour à l'ancienne base a échoué. Si deployops_previous existe, c'est la base d'avant le remplacement ; deployops est celle de l'archive si le second renommage a eu lieu." >&2
  fi
  if [[ "$files_ok" == 1 ]]; then
    echo "backup.sh: fichiers : le répertoire de données précédent est en place." >&2
  else
    echo "backup.sh: fichiers : la copie de secours n'a pas pu être remise en place ($WORK/data-previous)." >&2
  fi
  if [[ "$svc_ok" == 1 ]]; then
    echo "backup.sh: services : l'API et le Worker sont relancés." >&2
  else
    echo "backup.sh: services : le redémarrage a échoué. Relancez-les une fois la base vérifiée." >&2
  fi
  exit 1
}

restart_previous() {
  drop_staging || true
  if resume_app; then
    die "$1 : elle est restée dans son état précédent, l'API et le Worker sont relancés"
  fi
  die "$1 : elle est restée dans son état précédent, mais le redémarrage a échoué"
}

# ------------------------------------------------------------ Restauration
restore() {
  local archive="${1:-}" work expected actual switch_rc=0
  [[ -f "$archive" ]] || die "usage : backup.sh restore ARCHIVE"
  WORK="$(mktemp -d)"; work="$WORK"
  tar -C "$work" -xzf "$archive" manifest SHA256SUMS database.dump data.tar
  (cd "$work" && sha256sum --quiet -c SHA256SUMS) || die "archive corrompue (sommes SHA-256)"
  expected="$(sed -n 's/^encryption_key_id=//p' "$work/manifest")"
  log "Archive du $(sed -n 's/^created_at=//p' "$work/manifest"), clé $expected"

  log "Arrêt de l'API et du Worker…"
  stop_app
  if ! snapshot_data; then
    resume_app || true
    die "échec de la copie de secours des fichiers : la base n'a pas été modifiée"
  fi

  log "Chargement de la base de préparation…"
  if ! stage_database < "$work/database.dump"; then
    restart_previous "échec de la restauration de la base"
  fi
  # En mode natif le chargement a déjà remplacé la base, dans une transaction
  # validée. La bascule Compose n'a pas encore eu lieu.
  if [[ "$MODE" == native ]]; then SWITCHED=1; fi

  log "Remplacement de la base…"
  switch_database || switch_rc=$?
  case "$switch_rc" in
    0) ;;
    1) restart_previous "échec du remplacement de la base" ;;
    *)
      die "le remplacement s'est interrompu après le renommage de la base en service. deployops_previous est l'ancienne base, deployops_restore la base chargée. Aucun service n'a été relancé."
      ;;
  esac
  SWITCHED=1

  log "Restauration du répertoire de données…"
  FILES_REPLACED=1
  if ! replace_data; then
    fail_restore "échec de la restauration des fichiers"
  fi

  log "Migrations (archive d'une version antérieure)…"
  if ! api_cmd migrate >&2; then
    fail_restore "échec des migrations"
  fi
  log "Vérification de la clé configurée…"
  if ! actual="$(key_id)"; then
    fail_restore "la clé configurée ne déchiffre pas les secrets restaurés : renseignez la clé $expected (ou ajoutez-la à DEPLOYOPS_ENCRYPTION_PREVIOUS_KEYS), puis relancez la restauration"
  fi
  if [[ "$actual" != "$expected" ]]; then
    log "Clé courante $actual différente de celle de l'archive ($expected) : elle déchiffre pourtant tous les secrets (rotation déjà faite)."
  fi
  log "Redémarrage…"
  if ! start_app; then
    fail_restore "échec du redémarrage"
  fi
  if ! discard_spare; then
    log "La restauration est en service, mais la copie de secours de la base n'a pas pu être supprimée."
  fi
  log "Restauration terminée."
}

case "${1:-}" in
  backup) shift; backup "$@" ;;
  restore) shift; restore "$@" ;;
  *) sed -n '2,6p' "$0" >&2; exit 2 ;;
esac
