# Vue d'ensemble de l'architecture

> Référence : [`specification-technique.md`](../specification/specification-technique.md) §4.
> Ce document décrit l'architecture cible de la V1 et l'état actuel du socle.

## Composants

| Composant | Rôle | Processus |
|---|---|---|
| Frontend React | Interface d'administration (SPA) | Fichiers statiques |
| API Go/Gin | Authentification, configuration, consultation, déclenchement | `deployops-api` |
| Worker Go/Asynq | Builds, scans, déploiements, tâches planifiées | `deployops-worker` |
| PostgreSQL | Source de vérité persistante | Service externe |
| Redis | Transport et coordination des tâches Asynq | Service externe |
| Docker Engine | Construction et exécution des conteneurs applicatifs | Hôte |
| Traefik | Reverse proxy, terminaison TLS, File Provider | Conteneur ou service |
| Fournisseurs externes | GitHub, GitLab, Cloudflare, Let's Encrypt, notifications | Externe |

```text
             Navigateur
                 │  HTTPS (cookie de session)
                 ▼
   ┌──────────────────────────┐        ┌───────────────────────────┐
   │ deployops-api (Gin)      │        │ deployops-worker (Asynq)  │
   │  /health /ready /api/v1  │        │  :health /health /ready   │
   └───────┬─────────┬────────┘        └──────┬──────────┬─────────┘
           │         │ enqueue                 │ dequeue  │
           │         ▼                         ▼          │
           │     ┌────────┐               ┌────────┐      │
           │     │ Redis  │◄──────────────┤ Redis  │      │
           │     └────────┘   (même instance)            │
           ▼                                              ▼
      ┌──────────────────────── PostgreSQL ────────────────────────┐
      │ source de vérité : utilisateurs, applications, déploiements │
      └─────────────────────────────────────────────────────────────┘
                                                          │
                                   Docker Engine, Traefik, Git, Cloudflare…
```

## Principes structurants

1. **PostgreSQL est la source de vérité.** Toute opération longue est d'abord
   persistée en base, puis distribuée via Redis/Asynq. Perdre Redis ne doit
   jamais perdre un déploiement : un mécanisme de réconciliation repart de
   PostgreSQL (voir [ADR-003](../decisions/ADR-003-background-jobs.md)).
2. **API et Worker sont deux processus.** L'API ne lance jamais de build ni de
   déploiement ; elle valide, persiste et met en file. Le Worker exécute.
3. **Dépendances orientées vers le domaine.** Le domaine ne connaît ni Gin,
   ni pgx, ni Redis, ni Docker (voir [ADR-001](../decisions/ADR-001-project-architecture.md)).
4. **Sécurité par défaut.** Aucun secret dans le dépôt, les logs ou les réponses
   API ; les builds non fiables n'ont jamais accès au socket Docker.
5. **Simplicité.** Un seul serveur, pas de Kubernetes, pas d'abstraction sans
   besoin concret.

## Documents détaillés

- [Architecture backend](backend-architecture.md)
- [Architecture frontend](frontend-architecture.md)
- [Architecture de déploiement](deployment-architecture.md)
- Décisions : [ADR-001](../decisions/ADR-001-project-architecture.md),
  [ADR-002](../decisions/ADR-002-database-access.md),
  [ADR-003](../decisions/ADR-003-background-jobs.md)
- [Roadmap](../development/roadmap.md) et [guide de développement](../development/development-guide.md)

## Ordre de dépendance des modules

```text
Utilisateurs / sessions / rôles ─┬─► Connexions Git ─► Dépôts ─► Applications ─► Variables d'env
Service de chiffrement ──────────┘                                    │
File de tâches + machine à états du pipeline ─► Build ─► Scans ─► Security Gate ─► Déploiement Compose
                                                                                  │
                                Domaines ─► Traefik ─► Cloudflare ─► Certificats
Notifications et audit : transverses, consomment les événements des modules ci-dessus
```

Le service de chiffrement est un prérequis de la phase 2 (tokens Git) et la
machine à états du pipeline un prérequis de toute exécution de build.

## Points ouverts du cahier des charges

Le §26 de la spécification liste dix points à verrouiller avant
implémentation. S'y ajoutent les écarts relevés lors de l'analyse initiale :

| # | Point | Traitement prévu |
|---|---|---|
| 1 | `applications.repository_id` référence une table `repositories` absente du modèle | Phase 2 |
| 2 | Environnements dev/staging/prod (§13.2) absents du modèle de données | Phase 2, ADR dédié |
| 3 | Droits « attribués » du rôle Developer non modélisés | Phase 1 (rôles) / phase 2 |
| 4 | Déduplication des webhooks sans table de stockage | Phase 2 |
| 5 | Persistance de la politique et du résultat du Security Gate sans table | Phase 5 |
| 6 | Stockage des logs de build (§26.2) et format des métriques (§17) | ADR à rédiger |
| 7 | Mécanisme CSRF (cookie + SPA) et création de l'administrateur initial | Phase 1 (authentification) |
| 8 | §5 indique `internal/repository/postgres/query/`, §7.2 indique `queries/` | Résolu : `queries/` à la racine (ADR-002) |

Chaque point sera tranché par un ADR ou une mise à jour du contrat avant son
implémentation, avec validation préalable.
