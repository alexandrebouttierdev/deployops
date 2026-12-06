# Guide de développement

## Prérequis

| Outil | Version | Usage |
|---|---|---|
| Go | 1.26 | Backend |
| Node.js | 22 LTS | Frontend |
| pnpm | 10+ | Gestionnaire de paquets frontend |
| Docker Engine + plugins Compose v2 et buildx | récent | PostgreSQL, Redis, sqlc ; builds et déploiements du Worker |
| git | 2.30+ | Récupération des sources par le Worker |
| GNU Make | — | Commandes du projet |

goose est exécuté via `go run …/goose@v3.30.2` et sqlc via l'image
`sqlc/sqlc:1.31.1` : aucune installation globale n'est nécessaire.

## Démarrage rapide

```bash
make env                      # .env de développement + clé de chiffrement générée
make dev-up                   # PostgreSQL + Redis
make migrate-up               # applique les migrations
make builder                  # démon BuildKit rootless non privilégié (ADR-008)
make create-admin email=admin@example.com   # administrateur initial (mot de passe demandé)
make run-api                  # terminal 1 — http://127.0.0.1:8080
make run-worker               # terminal 2 — santé sur http://127.0.0.1:8081
make web-install && make web-dev   # terminal 3 — http://127.0.0.1:5173
```

Vérification :

```bash
curl -s http://127.0.0.1:8080/health
curl -s http://127.0.0.1:8080/ready
curl -s http://127.0.0.1:8081/ready
```

## Commandes

`make help` liste toutes les cibles. Les principales :

| Commande | Effet |
|---|---|
| `make dev-up` / `make dev-down` | Démarre / arrête PostgreSQL et Redis |
| `make dev-reset` | Arrête les services et **supprime** leurs volumes |
| `make migrate-up` / `make migrate-down` / `make migrate-status` | Migrations goose |
| `make migrate-create name=xxx` | Crée une migration SQL séquentielle |
| `make create-admin email=xxx` | Crée l'administrateur initial (mot de passe saisi sans écho) |
| `make sqlc` | Régénère le code sqlc |
| `make sqlc-check` | Vérifie que le code généré est à jour |
| `make fmt` / `make fmt-check` | Formatage Go |
| `make vet` | `go vet` |
| `make test` | Tests unitaires Go |
| `make test-integration` | Tests d'intégration (PostgreSQL et Redis requis) |
| `make builder` | Crée le démon BuildKit rootless et le builder buildx `deployops` |
| `make traefik` | Lance Traefik (configuration générée dans `var/traefik`, ports 8880/8443/8082 sur 127.0.0.1) |
| `make test-docker` | Build isolé, Compose, Traefik et scanners de sécurité sur un Docker réel |
| `make test-acme` | Émission de certificats contre Pebble (HTTP-01, DNS-01, wildcard) |
| `make test-e2e` | Pipeline complet (PostgreSQL, Docker, builder) |
| `make build` | Binaires `bin/deployops-api` et `bin/deployops-worker` |
| `make web-install` | Installe les dépendances frontend (lockfile figé) |
| `make web-lint` / `make web-typecheck` / `make web-test` / `make web-build` | Frontend |
| `make openapi-lint` | Valide `api/openapi.yaml` |
| `make check` | Toutes les vérifications exécutées par la CI |

## Administrateur initial

La sous-commande `deployops-api create-admin --email <email>` crée le premier
compte `administrator`. Le mot de passe (12 à 128 caractères) est lu sur
l'entrée standard : saisi deux fois sans écho dans un terminal, ou première
ligne d'un tube. Il ne transite jamais par les arguments ni l'environnement.

```bash
make create-admin email=admin@example.com
# ou, depuis un fichier secret :
deployops-api create-admin --email admin@example.com < /run/secrets/admin_password
```

La commande échoue si un administrateur existe déjà. En développement HTTP
local, `DEPLOYOPS_SESSION_COOKIE_SECURE=false` (valeur de `.env.example`) est
nécessaire pour que le navigateur renvoie le cookie de session.

Les autres comptes se créent dans la console (**Utilisateurs**, ADR-015) :
l'administrateur choisit l'e-mail et le rôle, puis transmet le lien
d'activation affiché une seule fois (`DEPLOYOPS_PUBLIC_URL/set-password#…`,
valable 72 heures). La personne y choisit son mot de passe. En cas d'oubli,
l'administrateur émet un lien de réinitialisation depuis la même page.

## Clé de chiffrement (ADR-005)

`make env` génère `DEPLOYOPS_ENCRYPTION_KEY` dans `.env`. Elle protège les
tokens Git et les variables secrètes : la perdre rend ces valeurs
irrécupérables.

Rotation :

```bash
deployops-api generate-encryption-key          # nouvelle clé
# DEPLOYOPS_ENCRYPTION_KEY=<nouvelle>, DEPLOYOPS_ENCRYPTION_PREVIOUS_KEYS=<ancienne>
# puis redémarrer l'API et le Worker
deployops-api reencrypt                        # idempotent, relançable
# une fois « en échec : 0 », vider DEPLOYOPS_ENCRYPTION_PREVIOUS_KEYS et redémarrer
```

## Builds et déploiements (ADR-008, ADR-009)

- `make builder` lance `deployops-buildkitd` (BuildKit rootless, **non
  privilégié**, sans socket Docker, mémoire/CPU/PID limités) et l'enregistre
  dans buildx sous le nom `deployops`. Derrière un proxy TLS d'entreprise :
  `BUILDKIT_CA_FILE=/chemin/ca.pem make builder`.
- Le Worker clone le commit exact dans `DEPLOYOPS_DATA_DIR/builds`, construit
  avec ce builder, puis déploie `dop-<slug>-<environnement>` avec Docker
  Compose. Les valeurs des variables passent par l'environnement de
  `docker compose`, jamais par un fichier.
- Les commandes externes ne reçoivent pas l'environnement du Worker (clé de
  chiffrement), seulement une liste blanche (`PATH`, `DOCKER_*`, proxy).

## Domaines, Traefik et certificats (ADR-010, ADR-011)

- `make traefik` lance `deployops-traefik` (`traefik:v3.7.18`, sans socket
  Docker, sans capacité, même UID que vous). Le Worker écrit sa configuration
  dynamique dans `DEPLOYOPS_TRAEFIK_DIR` (`var/traefik`) : fichiers validés,
  activés atomiquement, dernière version valide dans `last-valid/`, et
  vérifiés par l'API privée de Traefik (`127.0.0.1:8082`). Au démarrage puis
  toutes les 10 minutes, le Worker régénère tout depuis la base.
- Essai local : ajoutez un domaine (par exemple `app.deployops.test`) puis
  `curl -H 'Host: app.deployops.test' http://127.0.0.1:8880/`. Tant
  qu'aucun déploiement n'a réussi, Traefik répond 502.
- Certificats : DeployOps les obtient lui-même avec lego. Le défi HTTP-01
  exige `DEPLOYOPS_TRAEFIK_ACME_UPSTREAM` (l'API vue depuis Traefik, par
  exemple `http://host.docker.internal:8080` avec une API écoutant sur une
  adresse joignable depuis Docker) ; le défi DNS-01 exige un fournisseur
  Cloudflare (Paramètres).
- `make test-acme` compile Pebble et `pebble-challtestsrv` (autorité ACME de
  test de Let's Encrypt) depuis leurs sources Go et valide réellement les
  défis HTTP-01 et DNS-01 (wildcard compris).

### Vérification contre Let's Encrypt staging

Elle exige un serveur joignable depuis Internet sur le port 80 et un nom
pointant vers lui :

1. `DEPLOYOPS_ACME_DIRECTORY_URL=https://acme-staging-v02.api.letsencrypt.org/directory`,
   `DEPLOYOPS_ACME_EMAIL`, `DEPLOYOPS_PUBLIC_IPV4` et
   `DEPLOYOPS_TRAEFIK_ACME_UPSTREAM` renseignés ; Traefik publié sur 80/443.
2. Ajouter le domaine (HTTP-01), vérifier le DNS, puis attendre l'état
   « Certificat jusqu'au … » (émetteur `(STAGING) …`).
3. Wildcard : compte Cloudflare (jeton `Zone:Read` + `DNS:Edit`), domaine
   `*.exemple.fr` en DNS-01.
4. Renouvellement : `DEPLOYOPS_ACME_RENEW_BEFORE=2200h` (plus que la durée
   de validité) force un renouvellement à la tâche horaire suivante.

Repasser ensuite à l'annuaire de production (valeur par défaut).

## Analyses de sécurité (ADR-012)

- L'étape `scan` du pipeline lance, selon la politique de l'application,
  Gitleaks, Hadolint, Semgrep, Trivy, Grype et Syft, chacun dans un
  conteneur épinglé, non root, en lecture seule, sans capacité ni socket
  Docker (l'image est exportée par `docker save`). Les bases de
  vulnérabilités sont mises en cache dans `$DEPLOYOPS_DATA_DIR/scan-cache`.
- Le Security Gate (`passed`, `warning`, `failed`) applique la politique de
  l'application (panneau « Politique de sécurité ») ; `failed` en mode
  bloquant passe le déploiement à `blocked` avec la raison, sans jamais la
  valeur d'un secret.
- Rapport, constats et SBOM (CycloneDX) : page du déploiement, section
  « Sécurité ».
- Le premier déploiement télécharge les images des scanners (Semgrep pèse
  ~1,6 Go) et les bases Trivy/Grype. Derrière un proxy TLS :
  `DEPLOYOPS_SCAN_CA_FILE=/chemin/ca.pem`. Sans accès au registre Semgrep :
  `DEPLOYOPS_SEMGREP_CONFIG=/chemin/absolu/regles.yaml`.
- `make test-docker` exécute réellement les six scanners sur un projet
  d'exemple (secret généré à la volée, règles Semgrep de
  `internal/infrastructure/scanner/testdata`).

## Notifications (ADR-013)

- Paramètres → Notifications (administrateurs) : canaux Gotify, Telegram,
  e-mail (serveur `DEPLOYOPS_SMTP_*`) et webhooks signés, événements
  abonnés, envoi de test et historique des livraisons.
- Les émetteurs (pipeline, certificats, tâches planifiées) n'appellent que
  `Publish`, qui enregistre une livraison par canal puis met en file
  `notification:send` ; le Worker envoie avec 8 nouvelles tentatives. Une
  panne d'un canal ne change jamais le résultat d'un déploiement.
- Essai local d'un webhook : `DEPLOYOPS_NOTIFICATIONS_ALLOW_INSECURE_HTTP=true`
  sur l'API et le Worker, puis un canal vers `http://127.0.0.1:<port>`.
  Vérifier `X-DeployOps-Signature: sha256=HMAC(secret, horodatage + "." + corps)`
  avec `X-DeployOps-Timestamp`.
- Les adaptateurs sont testés contre des doubles HTTP et un serveur SMTP
  factice (STARTTLS, TLS implicite, refus de destinataire, certificat non
  reconnu) : `go test ./internal/infrastructure/notify/`.

## Image et installation (ADR-014)

`make image` construit l'image de livraison (`deployops:local`) : interface
web, `deployops-api` et `deployops-worker`. En production l'API sert
l'interface (`DEPLOYOPS_WEB_DIR`) et applique les migrations
(`deployops-api migrate`). Guides : [docs/installation](../installation/README.md).

```sh
make image image-lint image-scan
make test-install       # installation Compose complète sur 127.0.0.1:18080/18443
make test-native        # installation native systemd : MACHINE JETABLE uniquement
```

`make test-install` utilise le nom de conteneur `deployops-traefik` et le
sous-réseau `172.31.250.0/24` : arrêtez d'abord le Traefik de développement
(`docker rm -f deployops-traefik`).

`make test-native` installe réellement DeployOps sur la machine (paquets
PostgreSQL et Redis, utilisateur `deployops`, `/etc/deployops`, unités
systemd, ports 80 et 443) en suivant le guide natif : à lancer seulement
sur une VM jetable. Le script refuse de démarrer sans
`DEPLOYOPS_NATIVE_TEST=1`, que la cible positionne.

## Tests navigateur (Playwright)

`make test-browser` déroule les parcours critiques dans Chromium contre
l'API compilée qui sert l'interface construite (`web/e2e`) : connexion et
déconnexion, connexion GitHub, création d'une application, variable secrète
masquée, déploiement mis en file puis annulé, canal webhook et notification
de test signée, journal d'audit sans valeurs saisies, invitation d'un
Viewer, activation par lien à usage unique, droits limités du Viewer (écrans
et API) et désactivation qui ferme ses sessions.

```sh
make test-browser                       # PostgreSQL, Redis, Go, pnpm, psql, openssl
cd web && pnpm exec playwright test --ui   # mode interactif
```

- `scripts/test/browser-e2e-server.sh` **vide la base
  `DEPLOYOPS_TEST_DATABASE_URL`** (Redis : base 14), applique les migrations,
  crée l'administrateur et lance l'API sur `127.0.0.1:18090`. Aucune variable
  `DEPLOYOPS_*` du `.env` de développement n'est reprise.
- Faux GitHub (`127.0.0.1:18766`) et récepteur de webhooks (`:18767`, qui
  vérifie la signature HMAC) tournent en HTTPS avec un certificat généré à
  chaque lancement, seule autorité reconnue par l'API (`SSL_CERT_FILE`) :
  l'API garde les exigences HTTPS de la production. Aucun Worker ne tourne ;
  les builds réels sont couverts par `make test-e2e`.
- Une seule connexion pour tous les parcours (`e2e/auth.setup.ts`) : l'API
  limite les tentatives par compte.
- Les navigateurs viennent de `pnpm exec playwright install chromium` (version
  de `@playwright/test`, épinglée dans `web/package.json`). Traces des échecs :
  `web/test-results/`.

## Intégration continue

`.github/workflows/ci.yml` exécute neuf jobs sans aucun secret externe :

- **Backend** : formatage, `go vet`, tests unitaires, tests d'intégration sur
  des conteneurs de service PostgreSQL et Redis (dont migrations
  up → down → up), CLI goose, `sqlc diff`, build des binaires.
- **Frontend** : installation avec lockfile figé, ESLint, TypeScript, Vitest,
  build.
- **Parcours navigateur** : `make test-browser` (Playwright, Chromium) sur des
  conteneurs de service PostgreSQL et Redis.
- **Pipeline** : `make builder`, puis `make test-docker` (Traefik réel :
  redirection HTTP → HTTPS, certificat servi ; les six scanners sur un
  projet d'exemple) et `make test-e2e` (build d'un dépôt d'exemple, Security
  Gate, déploiement Compose, vérification HTTP, redéploiement par digest,
  build en échec, déploiement bloqué par un secret).
- **Certificats ACME** : `make test-acme` contre Pebble.
- **Sécurité du dépôt** : `make security-scan` (govulncheck sur le code
  atteignable, Gitleaks sur tout l'historique, `pnpm audit`, osv-scanner sur
  `go.mod` et `web/pnpm-lock.yaml`). Rejoué chaque lundi par le workflow
  « Sécurité hebdomadaire » (`.github/workflows/security.yml`), pour les
  vulnérabilités publiées après le dernier commit. Pour écarter un faux
  positif d'osv-scanner, ajouter une entrée `[[IgnoredVulns]]` (identifiant,
  raison, `effectiveUntil`) dans un `osv-scanner.toml` placé à côté du
  fichier analysé.
- **Livraison** : `make image-lint` (hadolint, shellcheck, Compose),
  `make image`, `make image-scan` (Trivy, exceptions dans `.trivyignore`) et
  `make test-install` (installation Compose de bout en bout, sauvegarde,
  restauration et mise à jour comprises, ADR-014).
- **Installation native (systemd)** : `make image` puis `make test-native`
  sur la VM jetable du runner (guide natif déroulé sous systemd).
- **Contrat OpenAPI** : `make openapi-lint` (Redocly CLI épinglé, règles
  `recommended`, configuration dans `redocly.yaml`).

Les actions GitHub sont épinglées par SHA de commit.

## Configuration

Toutes les variables sont décrites dans `.env.example`. Le `Makefile` charge
`.env` s'il existe. Une variable sensible `DEPLOYOPS_X` peut être fournie via
`DEPLOYOPS_X_FILE` (chemin vers un fichier contenant la valeur).

## Conventions

### Architecture

Respecter les règles de [backend-architecture.md](../architecture/backend-architecture.md) :
pas de Gin hors de `internal/delivery/httpapi`, pas de `sqlcgen` hors de
`internal/repository/postgres`, interfaces déclarées côté consommateur.

### Base de données

1. `make migrate-create name=add_xxx` puis écrire les sections Up et Down.
2. `make migrate-up`, puis vérifier `make migrate-down && make migrate-up`.
3. Ajouter les requêtes dans `queries/`, puis `make sqlc`.
4. Ne jamais modifier une migration déjà publiée.

### Tests

- Unitaires : à côté du code (`xxx_test.go`), sans dépendance externe.
- Intégration : fichiers avec `//go:build integration`, base de test
  `deployops_test` (créée à l'initialisation du volume par
  `scripts/dev/postgres-init.sql`) et base Redis 15. Les tests refusent de
  s'exécuter sur une base PostgreSQL dont le nom ne finit pas par `_test`.
- Si le volume PostgreSQL existait avant l'ajout du script, créez la base à la
  main : `docker compose exec postgres createdb -U deployops deployops_test`.
- Frontend : `*.test.tsx` à côté des composants.

### Git

- Branche de travail `dev` ; `main` reçoit les versions stables.
- Un commit par étape vérifiée, message à l'impératif décrivant l'intention.
- Ne jamais committer `.env` ni aucun secret.

### Décisions

Tout changement architectural notable fait l'objet d'un ADR dans
`docs/decisions/` (numérotation continue, statut, contexte, décision,
conséquences).
