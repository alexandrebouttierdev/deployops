# Architecture backend

> Références : spécification §5, §7, §8, §17, §20 ;
> [ADR-001](../decisions/ADR-001-project-architecture.md),
> [ADR-002](../decisions/ADR-002-database-access.md),
> [ADR-003](../decisions/ADR-003-background-jobs.md).

## Organisation du code

```text
cmd/
  api/main.go            Assemblage et démarrage de l'API (Gin)
  worker/main.go         Assemblage et démarrage du Worker (Asynq)
internal/
  config/                Configuration centralisée, validée au démarrage
  logging/               Logger slog JSON + identifiant de corrélation
  domain/                Entités, règles métier, erreurs métier (stdlib + google/uuid)
    apperror/            Vocabulaire d'erreurs partagé (Kind + message public)
    user/                Comptes, rôles, règles sur emails et mots de passe
    session/             Sessions, jeton opaque et politique d'expiration
    authz/               Politique d'autorisation rôle → action
    git/                 Fournisseurs Git, connexions, dépôts, pagination
    application/         Applications et environnements logiques
    envvar/              Variables d'environnement
    webhook/             Signatures et lecture des livraisons de webhooks
    secret/              Valeurs chiffrées (rotation)
    deployment/          Déploiements, étapes, machine à états
  usecase/               Cas d'usage ; définissent les interfaces dont ils ont besoin
    health/              Disponibilité des dépendances
    auth/                Connexion, authentification, déconnexion, purge, administrateur initial
    gitconn/             Connexions Git, dépôts, branches
    apps/                Applications et environnements
    envvars/             Variables et secrets
    webhooks/            Réception, déduplication, mise en file
    rotation/            Rechiffrement après rotation de clé
    pipeline/            Déclencheurs, exécution, annulation, réconciliation, rétention
  delivery/
    httpapi/             Gin : routeur, middlewares, DTO, traduction des erreurs
    probe/               Handlers /health et /ready (net/http), réutilisés par l'API et le Worker
    tasks/               Handlers Asynq et tâches périodiques du Worker
  repository/
    postgres/            Pool pgx, adaptateurs de persistance
      sqlcgen/           Code généré par sqlc (jamais importé hors de repository/)
  wiring/                Assemblage des use cases partagés par l'API et le Worker
  infrastructure/
    queue/               Client Redis, serveur, planificateur et client Asynq
    password/            Hash Argon2id (format PHC)
    encryption/          Keyring AES-256-GCM (ADR-005)
    gitprovider/         Clients REST GitHub et GitLab
    cmdexec/             Exécution de commandes (environnement en liste blanche)
    gitsource/           Récupération d'un commit (git CLI)
    docker/              Build buildx, génération et exécution Compose, images
    httpprobe/           Vérification HTTP des conteneurs
    ratelimit/           Seaux à jetons en mémoire par clé
migrations/              Migrations SQL goose versionnées
queries/                 Requêtes SQL source de sqlc
api/openapi.yaml         Contrat HTTP
```

Les packages sont créés lorsqu'un besoin réel apparaît : `domain/user`,
`infrastructure/docker`, `infrastructure/traefik`, etc. arriveront avec leurs
modules respectifs.

## Règles de dépendance

| Couche | Peut importer | Ne doit jamais importer |
|---|---|---|
| `domain/...` | bibliothèque standard, `google/uuid` | Gin, pgx, Redis, Docker, `usecase`, `delivery` |
| `usecase/...` | `domain` | Gin, pgx, `sqlcgen`, clients techniques |
| `delivery/httpapi` | `usecase`, `domain` (erreurs, types) | `repository`, `sqlcgen` |
| `repository/postgres` | `domain`, pgx, `sqlcgen` | Gin, `delivery` |
| `infrastructure/...` | `domain`, SDK techniques | Gin, `delivery` |
| `cmd/...` | tout | — |

- `*gin.Context` ne sort jamais de `delivery/httpapi`. Les handlers extraient
  les données de la requête, appellent le use case avec un `context.Context`
  puis sérialisent la réponse.
- Les interfaces sont déclarées **côté consommateur** (dans le use case) et
  seulement lorsqu'il existe plusieurs implémentations ou un besoin de test.

## Flux d'une requête HTTP

```text
Requête → RequestID → Recovery → AccessLog → Handler (DTO + validation)
        → Use case (context.Context, types métier)
        → Port (interface) → Adaptateur (pgx/sqlc, Redis, Docker…)
        ← erreur métier (apperror.Kind) ← …
Handler → traduction en {"error":{"code","message","details"}} + statut HTTP
```

## Gestion des erreurs

- Les couches internes retournent des erreurs Go enveloppées (`fmt.Errorf("…: %w", err)`).
- Une erreur destinée au client est un `*apperror.Error` portant un `Kind`
  (`validation`, `not_found`, `conflict`, `unauthorized`, `forbidden`,
  `unavailable`) et un message public.
- `delivery/httpapi` traduit le `Kind` en statut HTTP et code d'erreur
  (`VALIDATION_ERROR`, `NOT_FOUND`…). Toute autre erreur devient
  `500 INTERNAL_ERROR` avec un message générique ; le détail n'apparaît que dans
  les logs, accompagné du `request_id`.

## Logs et corrélation

- `log/slog` avec sortie JSON par défaut (texte autorisé en développement).
- Middleware `RequestID` : réutilise `X-Request-ID` s'il est valide, sinon en génère un,
  le renvoie dans la réponse et l'injecte dans le `context.Context`.
- Le handler slog ajoute automatiquement `request_id` à tout log émis avec un
  contexte qui le porte (`logger.InfoContext(ctx, …)`).
- Les valeurs sensibles de configuration utilisent le type `config.Secret`, qui
  se masque dans `String()`, `slog.LogValuer` et JSON.

## Authentification et autorisations

Voir [ADR-004](../decisions/ADR-004-authentication.md).

- Les routes `/api/v1` passent par `apiGuard` : contrôle CSRF
  (`http.CrossOriginProtection`), `application/json` obligatoire pour les
  requêtes non sûres avec corps, corps limité à 1 MiB, `Cache-Control:
  no-store`.
- `requireSession` résout le cookie de session via `auth.Service.Authenticate`
  et place l'`auth.Identity` dans le contexte Gin. Il n'assure que
  l'authentification : chaque use case appelle `authz.Require(principal,
  action)`.
- Les erreurs `KindRateLimited` deviennent `429 RATE_LIMITED` avec
  `Retry-After`.

## Santé

| Endpoint | Rôle | Dépendances vérifiées |
|---|---|---|
| `GET /health` | Liveness : le processus répond | aucune |
| `GET /ready` | Readiness : le processus peut servir | PostgreSQL, Redis |

`/ready` exécute les contrôles en parallèle avec un délai borné et renvoie
`503` si l'un d'eux échoue. La réponse ne contient que le nom et l'état de
chaque dépendance : la cause détaillée est journalisée, jamais exposée.

Le Worker expose les mêmes endpoints sur une adresse dédiée
(`DEPLOYOPS_WORKER_HEALTH_ADDR`), servis par `net/http`.

## Configuration

Variables d'environnement préfixées `DEPLOYOPS_`. Toute variable sensible
accepte une variante `_FILE` (secret monté depuis un fichier, §20). La
configuration est validée au démarrage ; une erreur arrête le processus avec un
message explicite. Les paramètres Docker, Traefik, Let's Encrypt, Cloudflare et
la clé de chiffrement seront ajoutés avec les modules qui les utilisent.

## Arrêt propre

- API : `signal.NotifyContext` (SIGINT, SIGTERM) → `http.Server.Shutdown` avec
  délai configurable → fermeture du pool PostgreSQL et du client Redis.
- Worker : `asynq.Server.Shutdown` attend la fin des tâches en cours dans la
  limite de `DEPLOYOPS_WORKER_SHUTDOWN_TIMEOUT`, puis ferme les connexions.

## Tests

- Unitaires : `go test ./...` — aucun service externe requis.
- Intégration : `go test -tags integration ./...` — PostgreSQL et Redis réels
  (Compose en local, conteneurs de service en CI).
