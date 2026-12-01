# ADR-002 — Accès à la base de données

- **Statut :** Accepté
- **Date :** 2026-12-01
- **Références :** spécification §2, §7, §26.9

## Contexte

La spécification impose PostgreSQL, `pgx` et `sqlc`, avec des requêtes SQL
versionnées dans `queries/`, des migrations dans `migrations/`, et interdit de
faire remonter les structures générées dans les use cases. L'outil de migration
n'est pas imposé (« outil de migration SQL versionné »).

## Décision

### Connexion

- `pgx/v5` avec `pgxpool`. Paramètres (taille du pool, délais) issus de la
  configuration centralisée. Le DSN est traité comme un secret.
- Fuseau de session forcé à `UTC` (§7.1).

### Migrations : goose

- Outil : [`pressly/goose`](https://github.com/pressly/goose) v3.30.2, exécuté
  par `go run github.com/pressly/goose/v3/cmd/goose@v3.30.2` (version épinglée,
  sommes de contrôle vérifiées par le proxy Go) avec les tags de build excluant
  les pilotes autres que PostgreSQL. La directive `tool` de `go.mod` a été
  écartée : elle ajoutait ~57 dépendances indirectes (pilotes ClickHouse,
  MySQL, Vertica…) au module.
- La bibliothèque goose est utilisée par les tests d'intégration ; les
  migrations sont embarquées via `migrations.FS` (`embed`).
- Un fichier SQL par migration, numérotation séquentielle
  (`00001_init_users_sessions.sql`), sections `-- +goose Up` / `-- +goose Down`.
- Chaque migration fournit une section `Down` exploitable en développement et
  vérifiée en CI (up → down → up). En production, la stratégie est la
  **migration avant uniquement** ; les retours arrière se font par une nouvelle
  migration.
- Une migration publiée n'est jamais modifiée.

### Requêtes : sqlc

- `sqlc` v1.31.1 exécuté via l'image Docker épinglée `sqlc/sqlc:1.31.1`
  (sqlc nécessite cgo et alourdirait fortement `go.mod`).
- Schéma lu depuis `migrations/` (sqlc comprend le format goose), requêtes dans
  `queries/`, code généré dans `internal/repository/postgres/sqlcgen`.
- Le code généré est versionné ; la CI vérifie qu'une régénération ne produit
  aucune différence.
- `uuid` est mappé sur `github.com/google/uuid`.

### Conventions de schéma

- Identifiants `uuid` générés par `gen_random_uuid()` (non prédictibles, §7.1).
- Dates en `timestamptz`.
- Contraintes `CHECK`, `UNIQUE` et clés étrangères explicites ; index sur les
  colonnes de recherche.
- Emails uniques sans tenir compte de la casse (index unique sur `lower(email)`).
- Jetons de session stockés uniquement sous forme de hash (`bytea`, 32 octets).

### Frontière

`sqlcgen` n'est importé que par `internal/repository/postgres`. Les
repositories convertissent les modèles générés en entités du domaine.

## Alternatives considérées

| Option | Raison du rejet |
|---|---|
| golang-migrate | Deux fichiers par migration, CLI séparée ; pas d'avantage décisif |
| tern | Bien intégré à pgx mais moins répandu ; écosystème plus restreint |
| Atlas | Approche déclarative plus lourde ; certaines fonctions sous licence commerciale |
| sqlc via `go tool` | Nécessite cgo et ajoute un grand nombre de dépendances indirectes à `go.mod` |
| goose via `go tool` | Ajoute ~57 dépendances indirectes à `go.mod` pour des pilotes inutilisés |

## Conséquences

- Docker est nécessaire pour régénérer le code sqlc (déjà requis par le projet).
- Les migrations pourront être embarquées dans le binaire (`embed.FS`) pour
  offrir une commande de migration en installation native et lors des mises à
  jour (§26.9) — à décider en phase 6.
- Le mapping SQL ↔ domaine est écrit à la main dans les repositories.
