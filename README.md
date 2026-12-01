# DeployOps

Plateforme self-hosted de déploiement automatisé : construction d'images
Docker depuis GitHub ou GitLab, analyses DevSecOps, Security Gate,
déploiement Docker Compose, routage Traefik et certificats Let's Encrypt, sur
un seul serveur.

> **État :** socle technique (phase 0). Les fonctionnalités métier sont
> développées module par module selon la [roadmap](docs/development/roadmap.md).

## Composants

| Composant | Technologie | Point d'entrée |
|---|---|---|
| API | Go, Gin | `cmd/api` |
| Worker | Go, Asynq | `cmd/worker` |
| Interface | React, TypeScript, Vite | `web/` |
| Persistance | PostgreSQL (pgx, sqlc, goose) | `migrations/`, `queries/` |
| File de tâches | Redis | — |

## Démarrage rapide

Prérequis : Go 1.26, Node.js 22, pnpm, Docker avec Compose, GNU Make.

```bash
cp .env.example .env
make dev-up            # PostgreSQL et Redis
make migrate-up
make run-api           # http://127.0.0.1:8080
make run-worker        # santé sur http://127.0.0.1:8081
make web-install
make web-dev           # http://127.0.0.1:5173
```

```bash
curl http://127.0.0.1:8080/ready
# {"status":"ready","checks":[{"name":"postgres","status":"up"},{"name":"redis","status":"up"}]}
```

## Vérifications

```bash
make check             # formatage, vet, tests, sqlc, build, lint et tests frontend
make test-integration  # tests avec PostgreSQL et Redis réels
```

## Documentation

- [Spécification technique](docs/specification/specification-technique.md) — référence du projet
- [Vue d'ensemble de l'architecture](docs/architecture/overview.md)
- [Décisions d'architecture (ADR)](docs/decisions/)
- [Guide de développement](docs/development/development-guide.md)
- [Roadmap](docs/development/roadmap.md)
- [Contrat OpenAPI](api/openapi.yaml)
