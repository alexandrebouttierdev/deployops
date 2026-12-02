# ADR-010 — Intégration de Traefik et génération de sa configuration

- **Statut :** Accepté
- **Date :** 2026-12-02
- **Références :** spécification §14.1, §14.2, §14.6, §18.4, §26.5, §26.10 ;
  [ADR-007](ADR-007-applications-environments.md),
  [ADR-009](ADR-009-deployment-pipeline.md),
  [ADR-011](ADR-011-domains-dns-certificates.md)

## Contexte

Traefik est le reverse proxy de DeployOps (§14.1). DeployOps doit générer sa
configuration dynamique de façon atomique et validée, en garder la dernière
version valide (§14.2), sans exposer ni l'API d'administration de Traefik, ni
les ports des applications (§14.6, §18.4). La spécification demande de fixer
la stratégie de génération et de validation (§26.5) et le mode d'intégration
dans les deux méthodes d'installation (§26.10).

## Décision

### Mode d'intégration (§26.10)

Traefik tourne **toujours dans un conteneur** dédié, quel que soit le mode
d'installation de DeployOps : les applications sont des conteneurs, Docker
est donc toujours présent, et un conteneur rend la version et la
configuration de Traefik identiques partout.

| | Installation Docker Compose | Installation native |
|---|---|---|
| Traefik | service `traefik` du fichier Compose de DeployOps | conteneur lancé par le fichier Compose fourni avec l'installation native |
| Nom du conteneur | `deployops-traefik` (`DEPLOYOPS_TRAEFIK_CONTAINER`) | idem |
| Répertoire géré | volume monté dans le Worker et dans Traefik | `DEPLOYOPS_TRAEFIK_DIR` sur l'hôte, monté dans Traefik |
| API DeployOps (défi HTTP-01) | `http://api:8080` sur le réseau interne | `http://host.docker.internal:8080` (`host-gateway`) |

En développement, `make traefik` (`scripts/dev/traefik.sh`) lance le même
conteneur, ports liés à `127.0.0.1`.

- Image épinglée : `traefik:v3.7.18`.
- Le conteneur s'exécute avec l'**UID/GID du Worker** (pour lire les clés
  privées en `0600`), `cap_drop: ALL`, `no-new-privileges`, système de
  fichiers en lecture seule ; Docker autorise la liaison des ports 80/443 sans
  capacité dans l'espace réseau du conteneur.
- Il n'a **pas accès au socket Docker** : pas de provider Docker, pas de
  labels de routage (§18.4 « aucun secret dans les labels »).
- Configuration statique ([`deploy/traefik/traefik.yaml`](../../deploy/traefik/traefik.yaml)) :
  entrypoints `web` (:80) et `websecure` (:443), entrypoint `traefik` (:8082)
  réservé à l'API, File Provider sur `…/dynamic` avec `watch`, dashboard
  désactivé, vérification de version et statistiques anonymes désactivées,
  journaux JSON.
- **API Traefik** : servie uniquement sur l'entrypoint `traefik`, jamais
  publiée publiquement (en développement : `127.0.0.1:8082`). DeployOps la
  lit en lecture seule (`DEPLOYOPS_TRAEFIK_API_URL`, optionnel) pour vérifier
  qu'une configuration activée est acceptée.

### Réseaux (§18.4)

Chaque environnement d'application garde son réseau `dop-<slug>-<env>`
(ADR-009) ; aucun port n'est publié sur l'hôte. Le Worker **connecte le
conteneur Traefik à ce réseau** (`docker network connect`, idempotent) après
chaque `docker compose up` et lors de la réconciliation, et l'en déconnecte
avant `docker compose down`.

Ce choix est préféré à un réseau « edge » partagé par toutes les
applications : deux applications ne peuvent pas se joindre, seul Traefik
voit les réseaux de toutes.

Le service `app` reçoit l'alias réseau `dop-<slug>-<env>` (le nom du projet,
unique) : Traefik cible `http://dop-<slug>-<env>:<port>`, sans ambiguïté
alors qu'il est relié à plusieurs réseaux contenant chacun un service `app`.

### Répertoire géré

`DEPLOYOPS_TRAEFIK_DIR` (défaut `$DEPLOYOPS_DATA_DIR/traefik`), propriété du
Worker, `0750` :

```text
traefik/
├── dynamic/      # lu par Traefik (File Provider) : uniquement des fichiers générés
├── certs/        # certificats (0644) et clés privées (0600), ADR-011
├── last-valid/   # copie de la dernière version valide de chaque fichier
└── staging/      # fichiers temporaires, même système de fichiers que dynamic/
```

`DEPLOYOPS_TRAEFIK_MOUNT_DIR` (défaut `/etc/traefik/deployops`) est le même
répertoire vu depuis le conteneur Traefik : il sert à écrire les chemins des
certificats dans la configuration.

### Génération (§26.5)

- Un fichier par environnement d'application, `dynamic/dop-<slug>-<env>.yaml`,
  et un fichier commun `dynamic/deployops.yaml` (routeur de l'API Traefik sur
  l'entrypoint `traefik`, routeur du défi HTTP-01 vers l'API DeployOps,
  ADR-011).
- Les fichiers sont produits **uniquement depuis le modèle validé** (domaines,
  ADR-011) : noms d'hôtes vérifiés, ports bornés, identifiants générés. Aucune
  valeur saisie n'est recopiée sans validation (§14.2).
- Le contenu est une structure Go sérialisée en **JSON indenté**, précédé d'un
  commentaire « Généré par DeployOps ». JSON est un sous-ensemble de YAML :
  Traefik le lit comme un fichier `.yaml`, la sortie est déterministe (clés
  triées) et toute valeur est correctement échappée.
- Le File Provider interprète les fichiers comme des modèles Go : le
  validateur refuse toute occurrence de `{{`.
- Pour un domaine, la route associe nom d'hôte, service (alias du projet),
  port interne, entrypoint, politique TLS et redirections (§14.6) :

| Routeur | Entrypoint | Règle | Effet |
|---|---|---|---|
| `<id>-https` | `websecure` | `Host` ou `HostRegexp` (wildcard) | TLS, service ou redirection vers le domaine principal |
| `<id>-http` | `web` | idem | redirection permanente vers HTTPS si demandée, sinon service |

  Priorités explicites : nom exact (100) avant wildcard (50), défi ACME
  (10 000) avant tout le reste.
- Les certificats valides des domaines du fichier y sont déclarés
  (`tls.certificates`, chemins de fichiers, jamais leur contenu).

### Validation et activation atomique (§14.2)

Traefik n'offre pas de validation hors ligne de la configuration dynamique.
DeployOps applique donc, pour chaque fichier :

1. **Validation structurelle avant activation** : le contenu est relu
   strictement (champs inconnus refusés) puis vérifié — références
   routeur → service / middleware / entrypoint existantes, règles conformes à
   la grammaire générée, URL de service `http://<alias>:<port>`, chemins de
   certificats sous le répertoire monté, absence de `{{`, unicité des noms de
   routeurs entre fichiers.
2. **Écriture atomique** : fichier temporaire dans `staging/`, `fsync`,
   `rename` dans `dynamic/`, `fsync` du répertoire. Traefik ne voit jamais de
   fichier partiel.
3. **Copie de la dernière version valide** : l'ancienne version est copiée
   dans `last-valid/` avant le remplacement ; la nouvelle la remplace une fois
   acceptée.
4. **Vérification après activation** (si `DEPLOYOPS_TRAEFIK_API_URL`) : le
   Worker lit les routeurs du fichier dans l'API Traefik ; un routeur en
   erreur entraîne la **restauration** de la version précédente et une erreur
   visible.

Les fichiers de `dynamic/` dont le nom suit la convention DeployOps et qui ne
correspondent plus à aucun environnement sont retirés (après copie dans
`last-valid/`). Un fichier inchangé n'est pas réécrit.

### Réconciliation

La base est la source de vérité, le répertoire n'en est qu'une projection
(§14.2 « ne pas modifier à la main sans mécanisme de réconciliation ») :

- tâche `routing:sync` (par environnement, unique) après chaque modification
  de domaine, de certificat ou d'application, et après chaque déploiement ;
- tâche périodique `routing:reconcile` (toutes les 10 min) : régénère tous les
  fichiers, retire les orphelins, rétablit les connexions réseau de Traefik.

Seul le Worker écrit dans le répertoire ; les écritures sont sérialisées
dans le processus.

## Conséquences

- Une modification manuelle d'un fichier généré est écrasée à la
  réconciliation suivante.
- Une route existe dès qu'un domaine est créé ; tant qu'aucun déploiement
  n'a réussi, Traefik répond 502 pour ce nom.
- Recréer le conteneur Traefik perd ses connexions réseau : la
  réconciliation les rétablit (au plus 10 min, ou immédiatement au démarrage
  du Worker).
- L'API Traefik décrit la configuration (sans secret : les clés ne sont que
  des chemins) ; elle n'est jamais exposée hors de la machine.
