# ADR-014 — Livraison, installation et sauvegarde

- **Statut :** Accepté
- **Date :** 2026-12-03
- **Références :** spécification §20, §21, §25 ; [ADR-005](ADR-005-encryption-at-rest.md),
  [ADR-008](ADR-008-build-isolation.md), [ADR-010](ADR-010-traefik-integration.md),
  [ADR-011](ADR-011-domains-dns-certificates.md)

## Contexte

DeployOps doit s'installer sur un VPS unique de deux façons : Docker Compose
et service natif systemd (§20), se mettre à jour sans perte, et se
sauvegarder puis se restaurer avec sa clé de chiffrement (§21). Jusqu'ici,
l'API et le Worker se lançaient depuis les sources, l'interface web via Vite,
les migrations via `goose` et la console n'avait pas de route publique.

## Décision

### Une image, deux binaires, l'interface servie par l'API

Le `Dockerfile` multi-étapes produit **une seule image** : interface web
(Node 22, `pnpm build`), binaires Go statiques (`CGO_ENABLED=0`, `-trimpath`),
puis une étape d'exécution basée sur l'image officielle
`docker:<version>-cli-alpine3.24`. Celle-ci fournit, à des versions fixées
par l'étiquette, la CLI Docker, buildx, Compose, git et ssh dont le Worker a
besoin. `apk upgrade` y applique les correctifs de sécurité de la branche
Alpine publiés après l'étiquette. Toutes les images de base et les images
d'outils sont épinglées à une version exacte.

Les processus tournent sous l'UID/GID **10001** (`deployops`), aussi utilisé
par Traefik pour lire les clés privées en `0600`.

L'API sert l'interface construite (`DEPLOYOPS_WEB_DIR`) pour toute requête
GET ou HEAD hors de `/api/`, `/health`, `/ready`, `/metrics` et
`/.well-known/` : le fichier s'il existe, sinon `index.html` (routes côté
client). Les ressources fingerprintées `assets/` sont mises en cache un an
(`immutable`) ; `index.html` est revalidé à chaque chargement (`no-cache`)
pour qu'une mise à jour soit visible immédiatement. Un fichier absent sous
`assets/` renvoie 404, jamais `index.html`. Les en-têtes de sécurité restent
ceux de l'interface (CSP `appCSP`).

### Migrations intégrées

`deployops-api migrate [up|status]` applique les migrations embarquées
(`migrations.FS`) avec un verrou de session PostgreSQL (`pg_advisory_lock`) :
deux exécutions simultanées sont sérialisées et la seconde n'a rien à faire.
Le Compose l'exécute dans un service à usage unique dont dépendent l'API et
le Worker ; systemd l'exécute en `ExecStartPre` de l'API.

### Console publique via Traefik

`DEPLOYOPS_TRAEFIK_CONSOLE_ROUTE=true` ajoute au fichier commun
`deployops.yaml` :

- `deployops-console-https` : `Host(<hôte de DEPLOYOPS_PUBLIC_URL>)` sur
  `websecure` vers le service `deployops-api`, avec
  `tls.certResolver: console` ;
- `deployops-console-http` : redirection permanente vers HTTPS.

Le résolveur `console` est déclaré dans la configuration statique de Traefik
avec le défi **TLS-ALPN-01** : il n'entre pas en conflit avec la route
HTTP-01 par laquelle DeployOps répond lui-même aux défis des domaines
d'applications (ADR-011). Le validateur n'accepte un `certResolver` que sur ce
routeur, avec ce résolveur et ce service. L'hôte de la console est déjà
réservé : aucune application ne peut le déclarer.

L'API ne fait confiance à `X-Forwarded-For` que depuis l'adresse fixe de
Traefik (`172.31.250.10` sur le réseau `edge`/`deployops-edge`,
`172.31.250.0/24`) ; Traefik remplace l'en-tête envoyé par le client.

### Installation Docker Compose (`deploy/compose/`)

| Service | Réseaux | Particularités |
|---|---|---|
| `postgres`, `redis` | `internal` (sans Internet) | Redis avec mot de passe et AOF |
| `buildkitd` | `build` | rootless, aucune capacité ajoutée (ADR-008) |
| `traefik` | `edge` (IP fixe) | lecture seule, sans capacité, UID 10001, ports 80/443 |
| `migrate` | `internal` | usage unique, avant l'API et le Worker |
| `api` | `internal`, `edge` | répertoire de données en lecture seule, port local 127.0.0.1:8080 |
| `worker` | `internal`, `edge`, `build` | socket Docker, répertoire de données |

Les conteneurs DeployOps sont en lecture seule, sans capacité, avec
`no-new-privileges`. Le **répertoire de données est monté au même chemin**
que sur l'hôte, car le démon Docker résout côté hôte les montages des
applications, des scanners et de Traefik. Les répertoires montés par Traefik
sont créés par `setup.sh` (UID 10001) et jamais par Docker
(`create_host_path: false`) : un répertoire créé en root par Docker
empêcherait le Worker d'y écrire.

Au démarrage, le Worker enregistre le builder buildx `deployops` avec le
pilote `remote` vers `DEPLOYOPS_BUILDKIT_ADDR` s'il n'existe pas.

`setup.sh` crée `.env` (0600), génère les secrets vides (mots de passe,
clé de chiffrement), renseigne le GID du socket Docker et prépare le
répertoire de données. Il ne remplace jamais une valeur déjà définie.

### Installation native (`deploy/systemd/`)

L'API et le Worker sont des binaires sous systemd, avec PostgreSQL et Redis
de la distribution ; Traefik et BuildKit restent des conteneurs, pilotés par
deux unités (`deployops-traefik`, `deployops-buildkitd`). L'unité Traefik crée
le réseau `deployops-edge` dont la passerelle `172.31.250.1` porte l'API :
Traefik la joint sans que l'API écoute sur une interface publique.

Seul le Worker reçoit le groupe `docker` (`SupplementaryGroups`), jamais
l'API. Les deux unités sont durcies (`ProtectSystem=strict`,
`CapabilityBoundingSet=` vide, filtre d'appels système, etc.) :
`systemd-analyze security` les note 1,3 (API) et 1,7 (Worker), « OK ».

### Sauvegarde et restauration (`deploy/backup.sh`)

Une archive `deployops-<date>.tar.gz` (0600) contient :

- `database.dump` : `pg_dump --format=custom` ;
- `data.tar` : `reports/` (rapports de sécurité, SBOM) et `compose/` (projets
  des applications actives) ; `builds/`, `scan-cache/` et `traefik/` sont
  régénérés ;
- `manifest` : date, mode, schéma, **identifiant public** de la clé ;
- `SHA256SUMS`.

La **clé de chiffrement n'est jamais dans l'archive** : une archive volée ne
révèle aucun secret, et la clé doit être sauvegardée séparément. Avant
d'écrire l'archive, `deployops-api verify-secrets` déchiffre chaque secret
(sans écrire) : une sauvegarde dont la clé ne lit pas la base est refusée.

La restauration vérifie les sommes, arrête l'API et le Worker, restaure la
base de façon **atomique** (base temporaire puis substitution en Compose,
transaction unique en natif : un échec laisse la base précédente intacte et
relance les services), restaure les fichiers, applique les migrations (archive
d'une version antérieure), puis exige que la clé configurée déchiffre tous les
secrets restaurés, avant de relancer les services.

Corollaire : la rotation de clé (`reencrypt`) couvre désormais **toutes** les
colonnes chiffrées (jetons Git et DNS, variables, secrets de webhook et de
notification, clés de certificats et de comptes ACME). Les quatre dernières
manquaient : elles seraient devenues illisibles au retrait de l'ancienne clé.

### Vérification en CI

Job « Livraison » : hadolint, shellcheck et validation du Compose
(`make image-lint`), construction de l'image, analyse Trivy
(`make image-scan` : HIGH/CRITICAL corrigeables, exceptions justifiées et
datées dans `.trivyignore`), puis `make test-install` : installation Compose
complète, console via Traefik, création de l'administrateur, connexion,
sauvegarde, perte simulée, restauration, refus d'une mauvaise clé.

### Script d'installation (`install.sh`)

`install.sh`, à la racine du dépôt et servi par le site
(`https://alexandrebouttierdev.github.io/deployops/install.sh`), automatise les deux guides
pour qu'une installation tienne en une commande, comme celle de MonoOps.

- **Aucune image publiée pour l'instant** : le script télécharge le code de la
  dernière release (à défaut, de la branche `dev`) **épinglé à un commit**
  résolu par l'API GitHub, et construit l'image sur le serveur
  (`deployops:<release>` ou `deployops:dev-<commit>`). Une archive dont un
  chemin est absolu ou remonte hors du répertoire est refusée. `--image`
  accepte une image déjà présente.
- **Une installation existante est mise à jour**, dans son mode : sauvegarde
  d'abord (une sauvegarde en échec annule la mise à jour), fichiers et unités
  remplacés, configuration et secrets conservés (seule `DEPLOYOPS_IMAGE`
  change en Compose). Changer de mode est refusé.
- **Lu depuis un tube** (`curl | bash`) : tout le travail est dans une fonction
  appelée à la dernière ligne, le script est donc entièrement chargé avant de
  s'exécuter ; les réponses sont lues sur `/dev/tty`, jamais sur l'entrée
  standard. Sans terminal, ou avec `--yes`, aucune question n'est posée.
- **Secrets** : les mots de passe et la clé sont générés sur le serveur et
  n'apparaissent que dans les fichiers de configuration (0600, root) ; le mot
  de passe de l'administrateur est saisi sans écho par `create-admin`, ou lu
  dans `DEPLOYOPS_ADMIN_PASSWORD`, et le jeton du tunnel dans
  `DEPLOYOPS_TUNNEL_TOKEN` : jamais en argument, visible dans la liste des
  processus.
- **Prérequis système** : Docker Engine est installé depuis le dépôt officiel
  de Docker sur demande (`--install-docker` ou confirmation). Si
  `download.docker.com:443` est injoignable, y compris en IPv4 forcé, les
  paquets de la distribution sont utilisés (`docker.io`, Compose v2, buildx).
  Docker Engine 25+ reste exigé : un paquet plus ancien est signalé et
  installé, puis refusé par ce contrôle. Le mode natif n'installe pas Docker.
  Les espaces de noms utilisateur sont autorisés par
  `/etc/sysctl.d/60-deployops-userns.conf` si la distribution les restreint
  (BuildKit rootless).

`uninstall.sh`, servi de la même façon, retire DeployOps dans le mode détecté.
Sans option, la configuration, la clé, la base et les données restent : le
retrait est réversible, `install.sh` réinstalle sur elles (chemin de mise à
jour). `--purge` supprime aussi les données, après une sauvegarde qui doit
réussir (sauf `--no-backup`) et une confirmation tapée (`supprimer`). Les
applications déployées ne sont supprimées qu'explicitement (`--remove-apps`,
avec `--purge`). Les répertoires ne sont supprimés que si leur nom contient
`deployops`. Docker, PostgreSQL, Redis et les sauvegardes restent.

`make test-installer mode=compose|native` (CI : job « Livraison » pour Compose,
avec l'image déjà construite ; job « Script d'installation (natif) », qui
construit l'image depuis les sources) lance le script comme `curl | bash`,
sans question, puis vérifie console, connexion de l'administrateur créé,
droits des fichiers, absence de la clé et du mot de passe dans la sortie, et
une mise à jour (sauvegarde, configuration et données intactes), puis
`uninstall.sh` : retrait simple, réinstallation sur les données conservées,
et suppression complète vérifiée (aucun conteneur, volume, fichier, base ni
utilisateur restant).

## Conséquences

- Une installation tient dans un répertoire (`/opt/deployops`) et un
  répertoire de données ; la mise à jour est `docker compose pull/build` puis
  `up -d` (migrations comprises).
- Le Worker conteneurisé garde l'accès au socket Docker, équivalent à root
  sur l'hôte (risque déjà accepté par ADR-008 et la revue de sécurité).
- Le sous-réseau `172.31.250.0/24` est fixe ; il se change dans `.env`
  (Compose) ou dans l'unité Traefik et le fichier d'environnement (natif) en
  cas de conflit.
- Les unités systemd sont validées (`systemd-analyze verify` et `security`)
  et l'installation native est déroulée sous systemd sur la VM jetable d'un
  runner CI (`make test-native`), mise à jour et restauration comprises.
