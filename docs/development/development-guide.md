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
| `make test-docker` | Build isolé et Compose sur un Docker réel |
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

## Intégration continue

`.github/workflows/ci.yml` exécute quatre jobs sans aucun secret externe :

- **Backend** : formatage, `go vet`, tests unitaires, tests d'intégration sur
  des conteneurs de service PostgreSQL et Redis (dont migrations
  up → down → up), CLI goose, `sqlc diff`, build des binaires.
- **Frontend** : installation avec lockfile figé, ESLint, TypeScript, Vitest,
  build.
- **Pipeline** : `make builder`, puis `make test-docker` et `make test-e2e`
  (build d'un dépôt d'exemple, déploiement Compose, vérification HTTP,
  redéploiement par digest, build en échec).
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
