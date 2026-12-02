# ADR-006 — Connexions Git, renouvellement des tokens et webhooks

- **Statut :** Accepté
- **Date :** 2026-12-02
- **Références :** spécification §10, §18.1, §18.2, §25 (Gestion et Git), §26.4 ;
  [ADR-005](ADR-005-encryption-at-rest.md)

## Contexte

DeployOps doit lister les dépôts et branches d'un compte GitHub ou GitLab
(y compris GitLab auto-hébergé), lire les commits, cloner les sources pour le
build et recevoir des webhooks. L'instance est auto-hébergée, souvent derrière
un pare-feu, sans URL publique connue à l'installation.

## Décision

### Type d'identifiant en V1 : token d'accès

| Fournisseur | Identifiant accepté | Droits minimaux |
|---|---|---|
| GitHub (github.com ou Enterprise Server) | *Fine-grained personal access token* (recommandé) ou token classique | Contents: read, Metadata: read (classique : `repo`) |
| GitLab (gitlab.com ou auto-hébergé) | *Personal*, *group* ou *project access token* | `read_api`, `read_repository` |

- Le token est saisi par un administrateur, vérifié immédiatement auprès du
  fournisseur, puis **chiffré** (ADR-005, contexte
  `git_connection:<id>:token`). Il n'est **jamais** renvoyé par l'API.
- Les applications OAuth et GitHub Apps sont **reportées** : elles exigent une
  URL de rappel publique et l'enregistrement d'une application chez le
  fournisseur. Le modèle prévoit `credential_kind` pour les ajouter sans
  migration destructrice.

### Modèle

- `git_connections` : fournisseur, nom d'affichage, URL de l'API, compte
  (identifiant externe et login), token chiffré, date d'expiration du token
  si connue, état (`active`, `invalid`), dernière vérification et dernière
  erreur (message public, sans secret). Unicité : (fournisseur, URL de l'API,
  identifiant externe du compte).
- `repositories` : un dépôt n'est enregistré que lorsqu'une application le
  sélectionne (identifiant externe, nom complet, branche par défaut, URL de
  clonage HTTPS, URL web). Unicité : (connexion, identifiant externe). Les
  listes de dépôts et de branches sont lues en direct chez le fournisseur,
  paginées.
- Une connexion utilisée par un dépôt ne peut pas être supprimée
  (`ON DELETE RESTRICT`).

### URL de l'API

- Par défaut `https://api.github.com` et `https://gitlab.com/api/v4`.
- Instance auto-hébergée : URL fournie par l'administrateur, **HTTPS
  obligatoire**, sans identifiants, requête ni fragment. HTTP n'est accepté que
  si `DEPLOYOPS_GIT_ALLOW_INSECURE_HTTP=true` (tests, laboratoire).

### Interface `GitProvider`

Déclarée côté use case ; une implémentation par fournisseur
(`infrastructure/gitprovider/github`, `…/gitlab`), construite à partir du
fournisseur, de l'URL de l'API et du token :

- `Verify` — compte associé au token et expiration annoncée ;
- `ListRepositories`, `GetRepository` — dépôts accessibles, paginés ;
- `ListBranches`, `GetCommit` — branches d'un dépôt, commit d'une référence ;
- les URL et identifiants de clonage HTTPS (utilisés en phase 3).

Les clients HTTP ont un délai global (15 s), limitent la taille des réponses
lues (8 MiB), ne suivent pas de redirection vers un autre hôte et ne
journalisent jamais l'en-tête `Authorization`. Les erreurs sont traduites en
erreurs typées (`invalid credentials`, `not found`, `rate limited`,
`unavailable`).

### Renouvellement et surveillance

- Les tokens d'accès ne se renouvellent pas automatiquement. DeployOps
  enregistre leur date d'expiration lorsqu'elle est connue (en-tête
  `github-authentication-token-expiration` chez GitHub,
  `GET /personal_access_tokens/self` chez GitLab).
- Une tâche quotidienne du Worker (`git:verify-connections`) revérifie chaque
  connexion : un `401` la passe à `invalid` ; une expiration à moins de 14
  jours est signalée dans l'interface (puis notifiée en phase 6).
- Renouveler = saisir un nouveau token (`PUT /git-connections/{id}/token`) :
  il doit appartenir **au même compte** (même identifiant externe), sinon les
  dépôts liés deviendraient incohérents.

### Webhooks

- Configuration **documentée** en V1 : DeployOps affiche l'URL et un secret
  propre à chaque application (affiché une seule fois, chiffré au repos) que
  l'utilisateur colle chez le fournisseur. La création automatique par l'API
  du fournisseur demanderait des droits d'administration du dépôt ; elle est
  reportée.
- Route : `POST /api/v1/webhooks/{provider}/{application_id}`, hors session et
  hors contrôle CSRF, limitée en débit par IP.
- Authentification : GitHub — HMAC-SHA256 du corps brut (`X-Hub-Signature-256`) ;
  GitLab — comparaison en temps constant de `X-Gitlab-Token`. Échec : `401`
  sans détail.
- Déduplication : identifiant de livraison (`X-GitHub-Delivery`,
  `X-Gitlab-Event-UUID`) enregistré avec une contrainte unique ; une livraison
  rejouée renvoie `202` sans nouvel effet.
- Seuls les événements `push` sur une branche suivie sont retenus ; les autres
  (ping, tags, branches non suivies) sont acquittés et ignorés.
- Le handler persiste l'événement puis met une tâche en file (ADR-003) et
  répond `202` : aucun build dans le handler.

## Alternatives écartées

- **Clés SSH de déploiement** : un couple de clés par dépôt à gérer, ajouté à
  la main chez le fournisseur ; elles ne donnent pas accès à l'API (branches,
  commits). Possible plus tard pour le clonage seul.
- **Stocker la liste complète des dépôts** : coûteuse à synchroniser et vite
  obsolète ; la lecture en direct suffit à la sélection.

## Conséquences

- Un token compromis donne accès aux dépôts qu'il couvre : la documentation
  recommande des tokens à portée minimale et à durée limitée.
- Sans URL publique, les webhooks ne peuvent pas atteindre l'instance ; le
  déploiement manuel reste possible (phase 3).
