# ADR-003 — Tâches d'arrière-plan

- **Statut :** Accepté (socle). La stratégie de mise en file et de
  réconciliation (section « Modèle d'exécution ») est **proposée** et sera
  confirmée lors de l'implémentation du pipeline (phase 3).
- **Date :** 2026-12-01
- **Références :** spécification §2, §4.1, §11.3, §16, §17, §26.8

## Contexte

Les builds, scans, déploiements, renouvellements de certificats et
notifications sont longs ou dépendent de services externes. La spécification
impose Redis et Asynq, un Worker séparé, des tâches idempotentes à retries
bornés et délais d'exécution, et fait de PostgreSQL la source de vérité.

## Décision

### Socle

- **Asynq v0.26** sur **Redis 8**, client `go-redis/v9`.
- Le Worker est un processus distinct (`cmd/worker`) exécutant un
  `asynq.Server`. L'API ne fait que mettre des tâches en file.
- Files pondérées : `critical` (6), `default` (3), `low` (1). Concurrence
  configurable (`DEPLOYOPS_WORKER_CONCURRENCY`).
- Arrêt propre : délai de grâce configurable pour terminer les tâches en cours.
- Le Worker expose `/health` et `/ready` (PostgreSQL et Redis) sur une adresse
  dédiée (§17).
- Les logs Asynq sont redirigés vers `slog`.

### Modèle d'exécution (proposé, phase 3)

1. **Persister d'abord** : l'API crée la ligne (par exemple `deployments`,
   état `queued`) dans PostgreSQL et valide la transaction.
2. **Mettre en file ensuite**, avec `asynq.TaskID` égal à l'identifiant de la
   ressource : une mise en file répétée est rejetée par Asynq
   (`ErrTaskIDConflict`), ce qui la rend idempotente.
3. **Réconcilier** : une tâche périodique remet en file les ressources restées
   `queued` sans tâche Asynq correspondante, et marque comme échouées ou
   relance celles bloquées dans un état intermédiaire au-delà d'un délai
   (arrêt brutal du Worker ou de la machine, §26.8).
4. **Transitions conditionnelles** : chaque handler vérifie l'état courant en
   base et effectue la transition par une mise à jour conditionnelle
   (`UPDATE … WHERE id = $1 AND status = $2`). Une tâche rejouée sur une
   ressource déjà avancée devient un no-op.
5. **Retries bornés** : `MaxRetry` défini par type de tâche ; les erreurs
   permanentes renvoient `asynq.SkipRetry`.
6. **Délais** : chaque type de tâche a un `Timeout` ; le `context.Context`
   est propagé à toutes les opérations (Docker, Git, HTTP).
7. **Annulation** : état demandé en base, contexte annulé lorsque la tâche
   s'exécute, nettoyage des ressources temporaires.

### Payloads

Les payloads contiennent uniquement des identifiants (jamais de secret ni
d'état métier complet) ; le handler relit l'état depuis PostgreSQL.

## Raisons

- Asynq offre files pondérées, retries, délais, déduplication par `TaskID`,
  tâches planifiées et inspection, sans infrastructure supplémentaire.
- Persister avant de mettre en file garantit qu'aucune opération n'existe
  seulement dans Redis : une perte de Redis est récupérable par réconciliation.

## Conséquences

- Redis devient une dépendance de disponibilité pour l'exécution, pas pour la
  conservation des données.
- Il existe une fenêtre entre commit et mise en file ; elle est couverte par la
  réconciliation plutôt que par une transaction distribuée.
- Chaque handler doit être testé pour l'idempotence (§21.1).
