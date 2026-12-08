<p align="center">
  <img src="docs/assets/banner.svg" alt="DeployOps — plateforme self-hosted de déploiement, du commit au conteneur" width="100%">
</p>

<p align="center">
  <a href="https://github.com/alexandrebouttierdev/deployops/actions/workflows/ci.yml"><img src="https://github.com/alexandrebouttierdev/deployops/actions/workflows/ci.yml/badge.svg?branch=dev" alt="CI"></a>
  <img src="https://img.shields.io/badge/Go-1.26-0B6E69?logo=go&logoColor=white" alt="Go 1.26">
  <img src="https://img.shields.io/badge/React-19-0B6E69?logo=react&logoColor=white" alt="React 19">
  <img src="https://img.shields.io/badge/PostgreSQL-18-0B6E69?logo=postgresql&logoColor=white" alt="PostgreSQL 18">
  <img src="https://img.shields.io/badge/Redis-8-0B6E69?logo=redis&logoColor=white" alt="Redis 8">
  <img src="https://img.shields.io/badge/statut-V1%20en%20validation-9A6614" alt="Statut : V1 en validation avant la première release">
</p>

<p align="center">
  <a href="https://alexandrebouttierdev.github.io/deployops/">Site du projet</a> ·
  <a href="#démarrage-rapide">Démarrage rapide</a> ·
  <a href="#architecture">Architecture</a> ·
  <a href="docs/development/roadmap.md">Roadmap</a> ·
  <a href="docs/specification/specification-technique.md">Spécification</a>
</p>

---

**DeployOps** construit, analyse et déploie vos applications depuis GitHub ou
GitLab sur votre propre serveur Docker. Chaque déploiement passe par une
chaîne d'étapes traçables — build de l'image, scans de sécurité, Security Gate,
déploiement Docker Compose, vérification de santé — puis Traefik publie
l'application sous vos domaines, en HTTPS avec Let's Encrypt.

Pensé pour un seul serveur, sans Kubernetes : vous gardez la main sur
l'infrastructure, les secrets et les données.

<p align="center">
  <img src="site/screens/console.webp" alt="Console DeployOps : historique des déploiements d'une application, en staging et en production" width="100%">
  <br><sub>Capture de l'interface réelle, avec des données d'exemple</sub>
</p>

> [!NOTE]
> Toutes les fonctions de la V1 sont en place et testées en CI : pipeline
> complet, Security Gate, domaines et certificats, notifications, audit,
> utilisateurs, installation Docker Compose et systemd ; exposition sur le
> réseau local, directe ou par Cloudflare Tunnel.
> Avant la première release, il reste à valider l'installation sur un vrai
> serveur ([état des preuves](docs/development/acceptance-v1.md)).

## Fonctionnalités

| Domaine | Fonctions de la V1 | Phase |
|---|---|:---:|
| **Accès** | Connexion par session sécurisée, comptes invités par lien à usage unique, rôles Administrator / Developer / Viewer | 1, 6 |
| **Sources** | Connexion GitHub et GitLab, dépôts, branches, webhooks signés | 2 |
| **Applications** | Configuration, variables d'environnement et secrets chiffrés au repos | 2 |
| **Build et déploiement** | Images Docker BuildKit isolées, digest OCI, Docker Compose, health checks, retour à une version précédente | 3 |
| **Réseau** | Domaines multiples, Traefik (File Provider), DNS Cloudflare, Let's Encrypt HTTP-01 et DNS-01, wildcard ; trois expositions au choix : réseau local (HTTP, sans domaine public ni Cloudflare), Internet direct, Cloudflare Tunnel | 4, 6 |
| **DevSecOps** | Semgrep, Gitleaks, Trivy, Grype, Syft (SBOM), Hadolint, Security Gate configurable | 5 |
| **Exploitation** | Notifications (Gotify, Telegram, email, webhooks), journal d'audit, installation Compose et systemd | 6 |

## Architecture

```mermaid
flowchart LR
    UI["Console React"] -- "REST /api/v1" --> API["API<br/>Go, Gin"]
    GIT["GitHub / GitLab"] -- "webhooks" --> API
    API -- "état" --> PG[("PostgreSQL<br/>source de vérité")]
    API -- "tâches" --> RD[("Redis<br/>file Asynq")]
    RD --> WK["Worker<br/>Go, Asynq"]
    WK -- "état" --> PG
    WK --> DK["Docker Engine<br/>build et Compose"]
    WK --> TR["Traefik<br/>routes et TLS"]
```

- **L'API et le Worker sont deux processus distincts.** L'API valide, persiste
  et met en file ; le Worker exécute les opérations longues.
- **PostgreSQL est la source de vérité.** Redis ne fait que distribuer les
  tâches : perdre Redis ne perd aucun déploiement.
- **Le domaine ne dépend d'aucun framework.** Gin reste dans la couche HTTP,
  le code généré par sqlc dans la couche de persistance.
- **Les builds sont du code non fiable.** Ils n'ont jamais accès au socket
  Docker de l'hôte.

Détails : [vue d'ensemble](docs/architecture/overview.md) ·
[backend](docs/architecture/backend-architecture.md) ·
[frontend](docs/architecture/frontend-architecture.md) ·
[déploiement](docs/architecture/deployment-architecture.md)

## Stack

| Couche | Technologies |
|---|---|
| Backend | Go 1.26, Gin, pgx, sqlc, goose, Asynq, `log/slog` |
| Données | PostgreSQL 18, Redis 8 |
| Frontend | React 19, TypeScript strict, Vite, React Router, TanStack Query, React Hook Form, Zod, shadcn/ui, Tailwind CSS |
| Qualité | `go test` (unitaires et intégration), Vitest, Testing Library, ESLint, GitHub Actions |
| Infrastructure cible | Docker Engine, Docker Compose, Traefik, Cloudflare, Let's Encrypt |

## Installation

Sur un serveur Linux, une commande installe DeployOps, et la même le met à
jour :

```bash
curl -fsSL https://alexandrebouttierdev.github.io/deployops/install.sh | sudo bash                       # Docker Compose (recommandé)
curl -fsSL https://alexandrebouttierdev.github.io/deployops/install.sh | sudo bash -s -- --mode native   # services systemd natifs
```

Le script pose les questions nécessaires (adresse de la console, IP publique,
administrateur), construit l'image sur le serveur à partir du code source et
démarre tout ([options et détails](docs/installation/README.md#installation-en-une-commande)).
`uninstall.sh`, à la même adresse, le désinstalle en gardant les données, ou
efface tout avec `--purge` ([désinstallation](docs/installation/README.md#désinstallation)).
Pour une installation manuelle : [Docker Compose](docs/installation/docker-compose.md)
ou [systemd natif](docs/installation/native.md), puis
[sauvegardes](docs/installation/backup.md).

### Accès local sans nom de domaine

Si DeployOps est déjà installé et que vous ouvrez la console depuis le serveur
lui-même, passez en mode LAN avec une écoute sur `127.0.0.1` :

```bash
sudo deployops-reconfigure --exposure lan --ipv4 127.0.0.1 --url http://127.0.0.1
```

Ouvrez ensuite <http://127.0.0.1> dans le navigateur. Pour accéder à la console
depuis un autre poste du réseau, utilisez l'adresse IP privée du serveur à la
place de `127.0.0.1`. Voir le [guide du mode LAN](docs/installation/lan.md).

## Démarrage rapide

**Prérequis :** Go 1.26, Node.js 22, pnpm, Docker avec Compose, GNU Make.

```bash
git clone https://github.com/alexandrebouttierdev/deployops.git
cd deployops
make env                 # .env de développement + clé de chiffrement générée

make dev-up              # PostgreSQL et Redis
make migrate-up          # schéma de la base
make create-admin email=admin@example.com   # premier compte (mot de passe saisi sans écho)
make builder             # démon de build BuildKit rootless et isolé
```

Puis, dans trois terminaux :

```bash
make run-api             # API      → http://127.0.0.1:8080
make run-worker          # Worker   → santé sur http://127.0.0.1:8081
make web-install && make web-dev   # Console → http://127.0.0.1:5173
```

Vérifiez que tout répond :

```console
$ curl -s http://127.0.0.1:8080/ready
{"status":"ready","checks":[{"name":"postgres","status":"up"},{"name":"redis","status":"up"}]}
```

Ouvrez ensuite http://127.0.0.1:5173 et connectez-vous avec le compte créé.

## Commandes utiles

| Commande | Effet |
|---|---|
| `make help` | Liste toutes les commandes |
| `make check` | Formatage, `go vet`, tests, code sqlc à jour, build, lint OpenAPI, lint et tests frontend |
| `make create-admin email=…` | Crée l'administrateur initial |
| `deployops-api reencrypt` | Rechiffre les secrets après une rotation de clé (ADR-005) |
| `make test-integration` | Tests sur PostgreSQL et Redis réels |
| `make migrate-create name=add_xxx` | Nouvelle migration SQL |
| `make sqlc` | Régénère le code d'accès aux données |
| `make build` | Binaires `bin/deployops-api` et `bin/deployops-worker` |
| `make dev-down` | Arrête PostgreSQL et Redis |

## Structure du dépôt

```text
cmd/                 Points d'entrée : api, worker
internal/
  config/            Configuration centralisée et validée
  domain/            Règles métier : applications, déploiements, sécurité, domaines… (stdlib + uuid)
  usecase/           Cas d'usage
  delivery/          HTTP (Gin), tâches Asynq et sondes de santé
  repository/        PostgreSQL (pgx, code sqlc)
  infrastructure/    Docker, BuildKit, Traefik, ACME, Cloudflare, Git, scanners, notifications…
migrations/          Migrations SQL versionnées (goose)
queries/             Requêtes SQL sources de sqlc
api/openapi.yaml     Contrat HTTP
web/                 Console React
deploy/              Docker Compose, unités systemd, sauvegarde
site/                Site de présentation (GitHub Pages)
docs/                Architecture, ADR, roadmap, spécification
```

## Documentation

- [Spécification technique](docs/specification/specification-technique.md) — la référence du projet
- [Décisions d'architecture (ADR)](docs/decisions/)
- [Installation](docs/installation/README.md) — Docker Compose, systemd, sauvegarde et restauration
- [Guide de développement](docs/development/development-guide.md) — conventions, base de données, tests
- [Roadmap](docs/development/roadmap.md) — phases et critères de vérification
- [Contrat OpenAPI](api/openapi.yaml)

## Principes

- **Sécurité par défaut** — aucun secret dans le dépôt, les logs ou les réponses de l'API.
- **Traçabilité** — chaque déploiement est explicable et consultable.
- **Idempotence** — rejouer une tâche ne crée jamais d'état incohérent.
- **Simplicité** — un serveur, Docker Compose, pas de complexité inutile.
