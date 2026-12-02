# ADR-009 — Pipeline de déploiement, logs, reprise et rétention

- **Statut :** Accepté
- **Date :** 2026-12-02
- **Références :** spécification §11, §12, §13, §17, §26.2, §26.7, §26.8 ;
  [ADR-003](ADR-003-background-jobs.md) (ce document confirme son modèle
  d'exécution), [ADR-007](ADR-007-applications-environments.md),
  [ADR-008](ADR-008-build-isolation.md)

## Décision

### Déploiement et étapes

Un **déploiement** vise un couple (application, environnement) et un commit.
Il est créé par un webhook (`webhook`), une action manuelle (`manual`) ou le
redéploiement d'un déploiement réussi (`redeploy`, sans build : même digest).

États (§11.2) et transitions autorisées :

```text
queued ─► preparing ─► building ─► scanning ─► deploying ─► verifying ─► succeeded
                 │                     └─► blocked             (Security Gate, ADR-012)
                 └──────────────────────────► deploying     (redeploy : pas de build)
tout état non terminal ─► failed | cancelled
```

Étapes tracées, chacune avec état (`pending`, `running`, `succeeded`,
`failed`, `skipped`, `cancelled`), dates et synthèse d'erreur **non
sensible** : `prepare`, `clone`, `build`, `scan`, `deploy`, `verify`.
L'étape `scan` exécute les scanners et le Security Gate
([ADR-012](ADR-012-security-scans.md)) ; un redéploiement saute `clone`,
`build` et `scan` (son image a déjà été analysée).

Chaque transition est une mise à jour conditionnelle
(`UPDATE … WHERE id = $1 AND status = $2`).

### Exécution

1. **Persister puis mettre en file** (ADR-003) : le déploiement est créé en
   `queued` dans une transaction, puis la tâche `deployment:run` est mise en
   file avec `TaskID = deployment:<id>`.
2. Un webhook crée au plus **un déploiement par (livraison, environnement)**
   (contrainte unique) : retraiter une livraison ne duplique rien.
3. Un seul déploiement actif par (application, environnement) : le Worker
   prend un **verrou consultatif PostgreSQL** pour ce couple pendant tout le
   pipeline ; les suivants attendent en `queued`.
4. Les builds sont **sérialisés** (ADR-008).
5. `deployment:run` n'a **pas de retry automatique** (`MaxRetry 0`, délai 45
   min) : un échec est définitif, visible et rejouable par un nouveau
   déploiement. Si le handler reprend un déploiement déjà avancé (tâche
   orpheline récupérée par Asynq), il ne le relance pas : il le marque en
   échec « interrompu ».
6. **Annulation** : `cancel_requested_at` est posé en base puis le contexte
   de la tâche active est annulé (`Inspector.CancelProcessing`) ; un
   déploiement encore `queued` passe directement à `cancelled`.

### Réconciliation (§26.8)

Tâche périodique `deployment:reconcile` (toutes les 2 min) :

- remet en file les déploiements `queued` depuis plus d'une minute
  (idempotent grâce au `TaskID`) et les livraisons de webhook acceptées non
  traitées ;
- passe en `failed` (« Worker interrompu ») les déploiements restés dans un
  état actif sans mise à jour depuis plus que le délai de la tâche.

### Compose

DeployOps génère `compose.yaml` (ADR-007), écrit dans
`DEPLOYOPS_DATA_DIR/compose/<projet>/` et conservé avec le déploiement :

- un service `app`, image `deployops/<slug>@sha256:…`,
  `restart: unless-stopped`, `security_opt: no-new-privileges`, journaux
  `json-file` bornés, labels `io.deployops.*` ;
- les variables sont déclarées **par nom seulement** (`environment: [KEY]`)
  et leurs valeurs passées par l'environnement du processus
  `docker compose` : aucune valeur, secrète ou non, n'est écrite sur disque ;
- réseau `dop-<slug>-<environment>`, aucun port publié (Traefik en phase 4).

`docker compose up -d --wait --pull never --remove-orphans`, puis
**vérification** : le conteneur doit rester en marche pendant la période de
stabilisation (`DEPLOYOPS_DEPLOY_STABILIZATION`, 15 s) et, si
`health_check_path` est défini, répondre en 2xx/3xx en HTTP sur son port
avant `DEPLOYOPS_HEALTH_TIMEOUT` (60 s). En cas d'échec, les derniers logs
du conteneur sont ajoutés aux logs du déploiement (§13.3). Le retour à la
version précédente est une action explicite (redéploiement, §13.4).

### Logs (§26.2)

- Table `deployment_logs` (numéro de séquence, étape, flux, horodatage,
  ligne) : simple à sauvegarder avec la base et à lire en continu
  (`GET /deployments/{id}/logs?after=<seq>`).
- Plafond par déploiement : 20 000 lignes et 4 KiB par ligne ; au-delà, une
  ligne indique la troncature.
- **Masquage** : avant écriture, le Worker remplace par `***` le token Git et
  toutes les valeurs des variables secrètes de l'environnement.
- Les SBOM sont des fichiers sous `DEPLOYOPS_DATA_DIR/reports/`, référencés
  en base ; les constats des scanners sont en base (ADR-012).

### Rétention (§26.7)

- **Images** : par (application, environnement), DeployOps garde les images
  des 5 derniers déploiements réussis (`DEPLOYOPS_IMAGE_RETENTION`) et celle
  en service ; les autres images `deployops/<slug>` sont supprimées par la
  tâche quotidienne `images:prune` (une image encore utilisée par un
  conteneur n'est jamais forcée).
- **Logs** : supprimés après 90 jours (`DEPLOYOPS_LOG_RETENTION`) ; les
  déploiements et leurs étapes sont conservés.
- **Cache de build** : borné par le ramasse-miettes BuildKit (ADR-008).

## Conséquences

- La file `deployment:run` peut attendre derrière un déploiement long du même
  environnement : c'est voulu, l'ordre des déploiements est préservé.
- Un redéploiement réutilise l'image et la configuration figées du
  déploiement source, mais les **variables actuelles** de l'environnement :
  la documentation le précise.
- Les logs en base imposent un plafond ; un build très bavard est tronqué
  plutôt que de faire grossir la base sans limite.
