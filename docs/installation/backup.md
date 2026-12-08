# Sauvegarde et restauration

`deploy/backup.sh` sauvegarde et restaure une installation Compose (défaut)
ou native (`DEPLOYOPS_MODE=native`) ([ADR-014](../decisions/ADR-014-distribution.md)).

## Ce qui est sauvegardé, et ce qui ne l'est pas

| Élément | Où | Sauvegarde |
|---|---|---|
| Base PostgreSQL (tout l'état, secrets chiffrés) | archive | `pg_dump` format custom |
| Rapports de sécurité et SBOM, projets Compose actifs | archive | `reports/`, `compose/` |
| **Clé de chiffrement** | **jamais dans l'archive** | **à sauvegarder vous-même, séparément** |
| Sources de build, cache des scanners, fichiers Traefik | — | régénérés |
| Images et volumes des applications déployées | — | redéployez ; sauvegardez vos propres données d'application |

Sans la clé, les jetons Git et DNS, les variables secrètes, les secrets de
webhook et de notification et les clés privées des certificats de l'archive
sont **irrécupérables**. Gardez-la hors du serveur (gestionnaire de mots de
passe, coffre), à part des archives : une archive seule ne révèle aucun
secret.

```sh
sudo grep '^DEPLOYOPS_ENCRYPTION_KEY=' /opt/deployops/.env          # Compose
sudo grep '^DEPLOYOPS_ENCRYPTION_KEY=' /etc/deployops/deployops.env # natif
```

## Sauvegarder

```sh
cd /opt/deployops && sudo ./backup.sh backup            # → /var/backups/deployops
sudo DEPLOYOPS_MODE=native ./backup.sh backup /srv/backups
```

Le script vérifie d'abord que la clé configurée déchiffre tous les secrets
(`deployops-api verify-secrets`) et refuse sinon. L'archive
`deployops-<date>.tar.gz` (0600) contient un manifeste avec l'identifiant
**public** de la clé et les sommes SHA-256. Les 14 archives les plus
récentes sont gardées (`DEPLOYOPS_BACKUP_KEEP`).

Planification quotidienne (exemple, Compose) :

```sh
echo '17 3 * * * root /opt/deployops/backup.sh backup >/var/log/deployops-backup.log 2>&1' | sudo tee /etc/cron.d/deployops-backup
```

Copiez ensuite les archives hors du serveur (rsync, rclone, restic…).

## Restaurer

Sur la même machine ou une machine neuve installée à l'identique (même mode,
même `DEPLOYOPS_DATA_DIR`), avec **la clé d'origine** dans la configuration :

```sh
cd /opt/deployops && sudo ./backup.sh restore /var/backups/deployops/deployops-20261203T031700Z.tar.gz
```

Étapes : contrôle des sommes, arrêt de l'API et du Worker, copie de secours
des fichiers, chargement du dump, restauration des fichiers, migrations
(archive d'une version antérieure), vérification que la clé configurée
déchiffre tous les secrets restaurés, redémarrage. La copie de secours de la
base n'est supprimée qu'après ce redémarrage.

En Compose, le dump est chargé dans une base `deployops_restore`, vérifiée
(table `goose_db_version`), puis la base en service est renommée
`deployops_previous` et la base préparée prend le nom `deployops`. En mode
natif, le chargement se fait dans une seule transaction, après un `pg_dump`
de la base courante.

Si le chargement, le remplacement, les migrations, la clé ou le redémarrage
échouent, le script remet l'ancienne base et les anciens fichiers, puis
relance les conteneurs **déjà créés** (Compose : `up --no-recreate`, pour ne
pas prendre un `.env` modifié entre-temps). Le message final dit si la base,
les fichiers et les services sont réellement revenus à l'état précédent.
Une mauvaise clé ne laisse donc pas l'archive en service : corrigez la clé,
puis relancez la restauration. Si le retour arrière de la base échoue, le
message le dit ; ne relancez pas une restauration tant que `deployops` et
`deployops_previous` n'ont pas été identifiées.

Après restauration sur une machine neuve, redéployez les applications depuis
la console : leurs images et conteneurs ne font pas partie de la sauvegarde.

## Rotation de la clé

1. Générez une nouvelle clé ; placez l'ancienne dans
   `DEPLOYOPS_ENCRYPTION_PREVIOUS_KEYS` et la nouvelle dans
   `DEPLOYOPS_ENCRYPTION_KEY` ; redémarrez l'API et le Worker.
2. `deployops-api reencrypt` (Compose :
   `docker compose run --rm migrate deployops-api reencrypt`) rechiffre toutes
   les colonnes chiffrées.
3. `deployops-api verify-secrets` doit afficher 0 illisible ; videz alors
   `DEPLOYOPS_ENCRYPTION_PREVIOUS_KEYS`, redémarrez, et faites une sauvegarde.
   Gardez l'ancienne clé tant que d'anciennes archives peuvent servir.

## Ce qui a été testé

`make test-install` (CI) : sauvegarde, absence de la clé dans l'archive,
suppression d'un canal à secret, restauration, présence du canal et lisibilité
du secret, refus d'un dump invalide, d'un échec au renommage et d'un échec au
redémarrage (les données d'origine restent servies), refus avec une mauvaise
clé puis restauration relancée avec la bonne, mise à jour vers une nouvelle
image (clé, session et données conservées). À la main : archive corrompue
refusée avant tout arrêt, installation neuve sans rapports, mode natif contre
PostgreSQL (arrêt et redémarrage systemd simulés).
