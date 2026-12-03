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
    # Restaure dans une base temporaire, puis la substitue : un échec laisse
    # la base en place intacte.
    psql_admin() { dc exec -T postgres psql -q -U deployops -d postgres -v ON_ERROR_STOP=1 "$@" </dev/null; }
    pg_restore_db() {
      psql_admin -c "DROP DATABASE IF EXISTS deployops_restore" -c "CREATE DATABASE deployops_restore OWNER deployops"
      if ! dc exec -T postgres pg_restore -U deployops -d deployops_restore --no-owner --exit-on-error; then
        psql_admin -c "DROP DATABASE IF EXISTS deployops_restore"
        return 1
      fi
      psql_admin -c "DROP DATABASE deployops WITH (FORCE)" -c "ALTER DATABASE deployops_restore RENAME TO deployops"
    }
    api_cmd() { dc run --rm --no-deps -T migrate deployops-api "$@"; }
    stop_app() { dc stop api worker; }
    start_app() { dc up -d --wait; }
    ;;
  native)
    [[ -r "$ENV_FILE" ]] || die "$ENV_FILE illisible (lancer en root)"
    set -a; # shellcheck disable=SC1090
    . "$ENV_FILE"; set +a
    [[ -n "${DEPLOYOPS_DATABASE_URL:-}" ]] || die "DEPLOYOPS_DATABASE_URL absent de $ENV_FILE"
    data_dir() { echo "${DEPLOYOPS_DATA_DIR:-/var/lib/deployops}"; }
    pg_dump_db() { pg_dump --dbname="$DEPLOYOPS_DATABASE_URL" --format=custom; }
    # Une seule transaction : un échec laisse la base en place intacte.
    pg_restore_db() {
      pg_restore --dbname="$DEPLOYOPS_DATABASE_URL" --clean --if-exists --no-owner --exit-on-error --single-transaction
    }
    api_cmd() { /usr/local/bin/deployops-api "$@"; }
    stop_app() { systemctl stop deployops-worker deployops-api; }
    start_app() { systemctl start deployops-api deployops-worker; }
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

# ------------------------------------------------------------ Restauration
restore() {
  local archive="${1:-}" work expected actual data
  [[ -f "$archive" ]] || die "usage : backup.sh restore ARCHIVE"
  WORK="$(mktemp -d)"; work="$WORK"
  tar -C "$work" -xzf "$archive" manifest SHA256SUMS database.dump data.tar
  (cd "$work" && sha256sum --quiet -c SHA256SUMS) || die "archive corrompue (sommes SHA-256)"
  expected="$(sed -n 's/^encryption_key_id=//p' "$work/manifest")"
  log "Archive du $(sed -n 's/^created_at=//p' "$work/manifest"), clé $expected"

  log "Arrêt de l'API et du Worker…"
  stop_app
  log "Restauration de la base…"
  if ! pg_restore_db < "$work/database.dump"; then
    start_app
    die "échec de la restauration de la base : elle est restée dans son état précédent, l'API et le Worker sont relancés"
  fi
  log "Restauration du répertoire de données…"
  data="$(data_dir)"
  for d in "${DATA_SUBDIRS[@]}"; do rm -rf -- "${data:?}/$d"; done
  tar -C "$data" -xf "$work/data.tar" --numeric-owner --same-permissions

  log "Migrations (archive d'une version antérieure)…"
  api_cmd migrate >&2
  log "Vérification de la clé configurée…"
  actual="$(key_id)" || die "la clé configurée ne déchiffre pas les secrets restaurés : renseignez la clé $expected (ou ajoutez-la à DEPLOYOPS_ENCRYPTION_PREVIOUS_KEYS), puis relancez la restauration"
  if [[ "$actual" != "$expected" ]]; then
    log "Clé courante $actual différente de celle de l'archive ($expected) : elle déchiffre pourtant tous les secrets (rotation déjà faite)."
  fi
  log "Redémarrage…"
  start_app
  log "Restauration terminée."
}

case "${1:-}" in
  backup) shift; backup "$@" ;;
  restore) shift; restore "$@" ;;
  *) sed -n '2,6p' "$0" >&2; exit 2 ;;
esac
