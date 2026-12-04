# Roadmap de développement

> Référence : spécification §24 (phases) et §25 (critères d'acceptation).
> Chaque tâche est terminée lorsque son critère de vérification est satisfait
> et que la CI passe. Un module complexe à la fois.

Légende : `[x]` fait · `[ ]` à faire

## Phase 0 — Socle technique (session initiale)

| Tâche | Vérification |
|---|---|
| [x] Documentation initiale, ADR 001–003, copie de la spécification | `cmp` spécification ; documents présents |
| [x] Module Go, configuration centralisée, logs slog JSON | `go test ./internal/config/... ./internal/logging/...` |
| [x] API Gin : `/health`, `/ready`, erreurs normalisées, request ID, arrêt propre | Tests HTTP ; `curl` sur `/health` et `/ready` |
| [x] PostgreSQL : pool pgx, migration `users`/`sessions`, sqlc | `make migrate-up` ; `make sqlc-check` ; tests d'intégration |
| [x] Redis/Asynq : client, contrôle de disponibilité | `/ready` renvoie 503 si Redis est arrêté |
| [x] Worker Asynq : démarrage, santé, arrêt propre | `curl` santé Worker ; arrêt SIGTERM propre |
| [x] Frontend : Vite/React/TS strict, routes, client API, layout, pages provisoires | `pnpm lint`, `pnpm test`, `pnpm build` |
| [x] Environnement de dev : `compose.yaml`, `.env.example`, `Makefile` | `make dev-up && make migrate-up && make test` |
| [x] CI GitHub Actions sans secrets | Pipeline verte sur `dev` |

## Phase 1 — Fondations (fin) — [ADR-004](../decisions/ADR-004-authentication.md)

| Tâche | Vérification |
|---|---|
| [x] ADR authentification : sessions, CSRF, création de l'administrateur initial | ADR validé |
| [x] Domaine `user` (rôles Administrator/Developer/Viewer) | Tests unitaires du domaine |
| [x] Hash Argon2id, création de session (jeton aléatoire, hash stocké) | Tests unitaires |
| [x] `POST /auth/login`, `POST /auth/logout`, `GET /auth/me` | Tests HTTP + intégration |
| [x] Cookie `HttpOnly`/`Secure`/`SameSite`, protection CSRF | Tests HTTP |
| [x] Limitation de débit sur `/auth/login` | Test HTTP |
| [x] Expiration, révocation et purge des sessions | Tests d'intégration |
| [x] Service d'autorisation par rôle | Tests des règles d'autorisation |
| [x] Commande de création de l'administrateur initial | Test + documentation |
| [x] Frontend : connexion réelle, garde de routes, déconnexion | Tests Vitest |
| [x] Contrat OpenAPI des routes d'authentification | Lint OpenAPI en CI |

## Phase 2 — Applications et Git — [ADR-005](../decisions/ADR-005-encryption-at-rest.md), [ADR-006](../decisions/ADR-006-git-connections.md), [ADR-007](../decisions/ADR-007-applications-environments.md)

| Tâche | Vérification |
|---|---|
| [x] ADR chiffrement (clé principale, rotation, §26.3) | ADR-005 |
| [x] Service de chiffrement des secrets au repos, commande `reencrypt` | Tests unitaires (round-trip, contexte, altération, rotation) + rotation de bout en bout sur PostgreSQL |
| [x] ADR connexions Git et renouvellement des tokens (§26.4) | ADR-006 |
| [x] Interface `GitProvider` ; adaptateurs GitHub puis GitLab | Tests avec doubles HTTP (`httptest`) |
| [x] Connexions Git, dépôts, branches (modèle `repositories`), vérification quotidienne | Tests d'intégration |
| [x] ADR environnements logiques et format de configuration d'application (§26.1) | ADR-007 |
| [x] Applications : CRUD, pagination, autorisations | Tests HTTP + autorisation + intégration |
| [x] Variables d'environnement et secrets (masquage API/UI) | Tests : jamais de valeur secrète renvoyée |
| [x] Webhooks : signature, déduplication, mise en file | Tests de validation webhook + essai de bout en bout API → Worker |
| [x] Interface : connexions Git, applications, environnements, variables, webhook | Tests Vitest + parcours vérifié dans Chromium |

Le Worker enregistre aujourd'hui le déclenchement reçu par webhook
(`webhook:delivery`) ; la création des déploiements correspondants arrive avec
la machine à états du pipeline (phase 3).

## Phase 3 — Build et déploiement — [ADR-008](../decisions/ADR-008-build-isolation.md), [ADR-009](../decisions/ADR-009-deployment-pipeline.md)

| Tâche | Vérification |
|---|---|
| [x] Machine à états du déploiement et des étapes (§11.2) | Matrice complète des transitions testée |
| [x] Pipeline : persistance puis mise en file, réconciliation (ADR-003) ; déclenchement depuis `webhook:delivery` | Tests d'idempotence (rejeu, tâche orpheline, livraison retraitée) |
| [x] ADR isolation des builds et limites (§26.6) | ADR-008, essais sur Docker 29 / BuildKit 0.35 |
| [x] Build BuildKit isolé (rootless, non privilégié, sans socket), tag par commit, identifiant d'image | `make test-docker`, `make test-e2e` |
| [x] ADR stockage des logs et rapports volumineux (§26.2) | ADR-009 |
| [x] Logs de build/déploiement consultables, secrets masqués | Tests HTTP + tests du masquage |
| [x] Génération Compose par application/environnement | Golden files + `docker compose config` |
| [x] Déploiement Compose et health checks | `make test-e2e` (Docker réel) |
| [x] Redéploiement d'une version précédente par digest | `make test-e2e` |
| [x] Politique de rétention des images et des logs (§26.7) | Tests unitaires + intégration |
| [x] Interface : déclenchement, historique, étapes, logs en direct, annulation, redéploiement | Tests Vitest + vérification Chromium |

## Phase 4 — Traefik et domaines

| Tâche | Vérification |
|---|---|
| [x] ADR génération/validation des fichiers Traefik et mode d'intégration (§26.5, §26.10) | ADR validé : [ADR-010](../decisions/ADR-010-traefik-integration.md), [ADR-011](../decisions/ADR-011-domains-dns-certificates.md) |
| [x] Écriture atomique de la configuration dynamique, copie de la dernière valide | Tests unitaires (`internal/infrastructure/traefik`) |
| [x] Domaines multiples par application, domaine principal, conflits | Tests (cas d'usage, PostgreSQL, API, interface) |
| [x] Vérification DNS | Tests avec résolveur simulé |
| [x] Intégration Cloudflare (zone, enregistrements gérés) | Tests avec doubles HTTP |
| [x] Let's Encrypt HTTP-01, DNS-01, wildcard, renouvellement | `make test-acme` (Pebble) ; procédure staging dans le guide de développement |
| [x] Redirection HTTP → HTTPS | Test d'intégration Traefik (`make test-docker`) |

## Phase 5 — DevSecOps

| Tâche | Vérification |
|---|---|
| [x] Exécution contrôlée des scanners (Semgrep, Gitleaks, Trivy, Grype, Syft, Hadolint) | Tests par adaptateur (sorties réelles) et exécution réelle (`make test-docker`) ; [ADR-012](../decisions/ADR-012-security-scans.md) |
| [x] Génération SBOM | Test sur image d'exemple (CycloneDX par Syft) |
| [x] Agrégation et persistance des rapports (sans secret en clair) | Tests (analyseurs, PostgreSQL, API) |
| [x] Security Gate configurable par application | Tests des politiques |
| [x] Blocage des déploiements, raison exploitable | Tests de bout en bout du pipeline (`make test-e2e`) |

## Phase 6 — Finition et distribution

| Tâche | Vérification |
|---|---|
| [x] Notifications Gotify, Telegram, email, webhooks (asynchrones) | Tests avec doubles HTTP et serveur SMTP factice (STARTTLS, TLS) ; envoi réel API → Worker → webhook signé ; [ADR-013](../decisions/ADR-013-notifications.md) |
| [x] Journal d'audit des actions sensibles | Tests (middleware, PostgreSQL, API, interface) |
| [x] Gestion des utilisateurs (invitation, rôles, désactivation, mot de passe) | Tests (cas d'usage, PostgreSQL dont concurrence, API, interface) et parcours Playwright d'un compte Viewer ; [ADR-015](../decisions/ADR-015-user-management.md) |
| [x] Métriques techniques minimales | Test des endpoints (`/metrics` API et Worker, jeton Bearer) |
| [x] Durcissement de sécurité (en-têtes, CORS, revue) | [Revue de sécurité](../security/security-review.md) |
| [x] Tests end-to-end des parcours critiques | `make test-e2e` (pipeline réel : build, Security Gate, déploiement) et `make test-browser` (Playwright : connexion, Git, application, secret, déploiement, notification, audit, utilisateurs et rôles), en CI |
| [x] Images de livraison épinglées, scans du dépôt en CI | Job CI « Livraison » : hadolint, Trivy, test d'installation ; [ADR-014](../decisions/ADR-014-distribution.md) |
| [x] Installation Docker Compose documentée et testée | `make test-install` (CI, mise à jour comprise) ; VM vierge avec vrai domaine : à faire avant la release |
| [x] Installation native systemd documentée et testée | `make test-native` (job CI sur VM Ubuntu jetable : guide déroulé sous systemd, durcissement du Worker, sauvegarde, restauration, mise à jour, redémarrage de Docker) ; redémarrage complet d'un vrai serveur : validation sur VM |
| [x] Sauvegarde/restauration (base + clé de chiffrement) testée | Restauration testée (Compose en CI, natif à la main) ; [backup.md](../installation/backup.md) |
| [x] Exposition par Cloudflare Tunnel (homelab sans port ouvert) | Tests (domaines, routage, rendu Traefik, configuration, API, interface) ; `make test-install` bascule en mode tunnel avec un `cloudflared` simulé ; [ADR-016](../decisions/ADR-016-cloudflare-tunnel.md), [guide homelab](../installation/homelab-cloudflare-tunnel.md) |
| [ ] Première release stable | Critères §25 cochés : [état des preuves](acceptance-v1.md), validation sur VM restante |
