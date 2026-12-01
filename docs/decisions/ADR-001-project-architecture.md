# ADR-001 — Architecture du projet

- **Statut :** Accepté
- **Date :** 2026-12-01
- **Références :** spécification §4.3, §5, §5.1, §5.2

## Contexte

DeployOps combine une API d'administration, un exécuteur de tâches longues
(builds, scans, déploiements) et de nombreuses intégrations techniques (Docker,
Traefik, Git, Cloudflare, scanners). La spécification impose une architecture
modulaire inspirée de Clean Architecture, la séparation API/Worker et un
domaine indépendant des frameworks. Elle fournit une arborescence indicative
qui peut être ajustée si les responsabilités restent séparées.

## Décision

1. **Un module Go unique `deployops`, deux binaires** : `cmd/api` et
   `cmd/worker`. Ils partagent `internal/` mais ont chacun leur assemblage de
   dépendances, explicite dans `main.go` (pas de framework d'injection).
2. **Couches** : `domain` → `usecase` → `delivery` / `repository` /
   `infrastructure`, avec les règles d'import décrites dans
   [backend-architecture.md](../architecture/backend-architecture.md).
3. **Interfaces côté consommateur** : un use case déclare l'interface minimale
   dont il a besoin ; les adaptateurs l'implémentent implicitement. Pas
   d'interface sans deuxième implémentation ou besoin de test.
4. **Pas de package vide** : un package est créé avec son premier code utile.
5. **Ajustements de l'arborescence indicative** :
   - `internal/delivery/http` devient `internal/delivery/httpapi` : un package
     nommé `http` masquerait `net/http`, constamment importé dans cette couche.
   - Les sous-packages `handler/`, `middleware/`, `request/`, `response/` sont
     regroupés dans `httpapi` tant que leur taille ne justifie pas un découpage.
   - `internal/delivery/probe` regroupe les handlers `/health` et `/ready` en
     `net/http`, réutilisés par l'API (via `gin.WrapH`) et par le Worker, afin
     de ne pas dupliquer la logique.
   - `internal/domain/apperror` remplace `domain/shared` pour les erreurs : un
     nom explicite plutôt qu'un package fourre-tout.
   - `internal/logging` porte la configuration slog et la propagation de
     l'identifiant de corrélation (préoccupation transverse, sans dépendance
     tierce).
   - Le code sqlc est généré dans `internal/repository/postgres/sqlcgen`
     (voir ADR-002).
6. **Logs** : `log/slog` de la bibliothèque standard, sortie JSON.

## Raisons

- Deux binaires d'un même module permettent de partager le domaine sans
  duplication tout en gardant des responsabilités et des cycles de vie
  distincts (§4.1).
- L'injection explicite dans `main.go` rend le graphe de dépendances lisible et
  évite la magie d'un conteneur DI.
- Les interfaces côté consommateur gardent le domaine indépendant et les use
  cases testables sans PostgreSQL, Redis ni Docker (§21.1), sans multiplier les
  abstractions génériques (§4.3).
- `slog` couvre le besoin de logs structurés sans dépendance supplémentaire.

## Conséquences

- Positives : frontières claires, tests unitaires rapides, ajout de modules
  incrémental, aucun couplage du domaine aux frameworks.
- Négatives : un peu de code de mapping (DTO ↔ domaine ↔ SQL) ; il est
  assumé car exigé par §4.3.
- Le respect des règles d'import repose sur la revue de code. Un contrôle
  automatique (par exemple `depguard` via golangci-lint) pourra être ajouté
  si nécessaire.
