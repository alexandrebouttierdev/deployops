# ADR-007 — Applications, environnements logiques et format de configuration

- **Statut :** Accepté
- **Date :** 2026-12-02
- **Références :** spécification §3.1, §7, §8.2, §13.1, §13.2, §18.3, §26.1 ;
  [ADR-006](ADR-006-git-connections.md)

## Contexte

Une application relie un dépôt Git à des déploiements Docker Compose. La
spécification demande des environnements Development, Staging et Production
séparés sur le même serveur, une configuration Compose « générée ou validée »
par DeployOps, et interdit de donner le socket Docker ou des privilèges
élevés à du code non fiable (§18.3).

## Décision

### Application

| Champ | Règle |
|---|---|
| `name` | Nom d'affichage, 1 à 100 caractères. |
| `slug` | Identifiant technique **immuable**, unique : `^[a-z][a-z0-9-]{1,38}[a-z0-9]$` (3 à 40 caractères, sans `--`). Dérivé du nom s'il n'est pas fourni. Il nomme les ressources Docker. |
| `description` | Facultative, 500 caractères au plus. |
| dépôt | Un dépôt d'une connexion Git (table `repositories`, ADR-006), vérifié auprès du fournisseur à la création. |
| build | `build_context` (répertoire relatif, défaut `.`) et `dockerfile_path` (relatif au contexte, défaut `Dockerfile`). Chemins relatifs normalisés : ni chemin absolu, ni `..`. |
| exécution | `container_port` (1–65535, port HTTP écouté par le conteneur) et `health_check_path` facultatif (chemin HTTP commençant par `/`). |

### Environnements logiques

- Ensemble **fermé** : `development`, `staging`, `production` (§13.2).
- Une application en active de 1 à 3 (`application_environments`). Chacun
  porte sa **branche suivie** et `auto_deploy` (déploiement déclenché par un
  push sur cette branche, phase 3). Deux environnements peuvent suivre la même
  branche.
- Les variables d'environnement, domaines et déploiements sont rattachés à un
  couple (application, environnement) : ils sont identifiables séparément.
- Une application garde toujours au moins un environnement.

### Format de configuration et projet Compose

- En V1, **DeployOps génère** le projet Compose ; il n'accepte pas de fichier
  Compose fourni par le dépôt. Un fichier Compose arbitraire pourrait monter le
  socket Docker, des chemins de l'hôte, ou demander `privileged`,
  `network_mode: host`, des capacités supplémentaires (§18.3).
- Une application V1 est **un service web** construit depuis le Dockerfile du
  dépôt. Les services annexes (base de données, cache) et les volumes
  persistants déclarés seront ajoutés par un modèle validé (liste blanche de
  champs), pas par un Compose libre.
- Nommage déterministe (§13.1), à partir du slug :
  - projet Compose et réseau : `dop-<slug>-<environment>` ;
  - image : `deployops/<slug>:<commit>` puis référencée par digest.
  La longueur maximale (`dop-` + 40 + `-` + 11 = 56) reste sous la limite de
  63 caractères d'un label DNS.
- La configuration effective d'un déploiement (application + environnement +
  variables) sera figée avec chaque déploiement (phase 3), pour permettre le
  retour à une version précédente (§13.4).

### API

- `GET/POST /api/v1/applications`, `GET/PATCH/DELETE /api/v1/applications/{id}`,
  `PUT/DELETE /api/v1/applications/{id}/environments/{environment}`.
- Liste paginée (`page`, `per_page` ≤ 100), triée par nom, recherche par
  sous-chaîne sur le nom ou le slug, avec le total.
- Autorisations : `applications:read` (tous les rôles), `applications:write`
  (Administrator, Developer).
- Supprimer une application supprime ses environnements et variables ; son
  dépôt est supprimé s'il n'est plus utilisé (afin de libérer la connexion
  Git). Les conteneurs déployés seront arrêtés par le Worker (phase 3).

## Alternatives écartées

- **Compose fourni par le dépôt, puis validé** : la surface à valider
  (volumes, réseaux, capacités, `extends`, `include`, interpolation) est trop
  large pour la V1 ; une erreur de validation exposerait l'hôte.
- **Environnements libres** : la spécification n'en demande que trois ; un
  ensemble fermé simplifie le nommage et les autorisations.

## Conséquences

- Les applications multi-services devront attendre le modèle de services
  annexes ; la documentation le signale.
- Le slug ne peut pas changer : renommer une application ne touche ni ses
  conteneurs ni ses domaines.
