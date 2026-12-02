# ADR-011 — Domaines, DNS Cloudflare et certificats Let's Encrypt

- **Statut :** Accepté
- **Date :** 2026-12-02
- **Références :** spécification §14.3, §14.4, §14.5, §14.6, §18.1, §18.4 ;
  [ADR-005](ADR-005-encryption-at-rest.md),
  [ADR-007](ADR-007-applications-environments.md),
  [ADR-010](ADR-010-traefik-integration.md)

## Contexte

Une application doit pouvoir recevoir plusieurs domaines, dont un principal,
avec vérification DNS, enregistrements Cloudflare gérés et certificats
Let's Encrypt (HTTP-01, DNS-01, wildcard), renouvelés et suivis (§14.3–14.5).
Les jetons Cloudflare et les clés privées sont des secrets (§14.4, §14.5).

## Décision

### Domaine

Un **domaine** appartient à un environnement d'application (application,
environnement) et porte :

| Champ | Règle |
|---|---|
| `hostname` | nom DNS en ASCII (IDN déjà converti en punycode), minuscules, 2 labels au moins, labels LDH de 1 à 63 caractères, 253 au plus ; `*.` en tête pour un wildcard (un seul niveau) ; ni adresse IP, ni `localhost` ; **unique** dans DeployOps |
| `target_port` | port interne du service `app` (1–65535), par défaut celui de l'application |
| `tls` | `none`, `http01` ou `dns01` ; un wildcard exige `dns01` |
| `redirect_https` | redirection permanente HTTP → HTTPS ; exige `tls ≠ none` ; vrai par défaut |
| `is_primary` | au plus un domaine principal par environnement (index unique partiel) ; le premier domaine non wildcard le devient ; un wildcard ne peut pas l'être |
| `redirect_to_primary` | redirige (308, chemin conservé) vers le domaine principal ; interdit sur le principal |
| `dns_provider_id` | fournisseur DNS (Cloudflare) facultatif ; exigé par `dns01` et par `manage_dns` |
| `manage_dns` | DeployOps crée et supprime les enregistrements A/AAAA |

Le service Compose ciblé est toujours `app` : DeployOps ne génère qu'un
service par projet (ADR-007).

**Conflits détectés** à l'écriture : nom déjà utilisé (contrainte unique),
nom égal à celui de DeployOps (`DEPLOYOPS_PUBLIC_URL`), changement de
principal laissant des redirections vers un domaine absent, suppression du
principal tant que d'autres domaines existent (choisir d'abord un autre
principal). Un nom exact couvert par le wildcard d'une autre application
est autorisé : le nom exact est prioritaire (ADR-010).

### Vérification DNS (§14.3)

`DEPLOYOPS_PUBLIC_IPV4` / `DEPLOYOPS_PUBLIC_IPV6` déclarent les adresses
attendues. La vérification résout A/AAAA (CNAME suivis) — pour un wildcard,
le nom `deployops-dns-check.<base>` — via un résolveur injecté
(`DEPLOYOPS_DNS_RESOLVER` facultatif, sinon celui du système) :

| État | Condition |
|---|---|
| `ok` | au moins une adresse, toutes attendues (ou aucune adresse attendue configurée) |
| `mismatch` | au moins une adresse non attendue (détail : adresses trouvées) |
| `unresolved` | aucune adresse |
| `error` | échec du résolveur (délai, SERVFAIL…) |

Elle est lancée à la création, à la demande, et par la tâche quotidienne de
certificats avant toute émission.

### Fournisseurs DNS : Cloudflare (§14.4)

Un **fournisseur DNS** (`dns_providers`, type `cloudflare`) contient un nom
et un **jeton d'API chiffré** (ADR-005, contexte
`dns_provider:<id>:token`). Le jeton est vérifié à l'enregistrement
(`GET /user/tokens/verify`), n'est jamais renvoyé par l'API, ni journalisé ;
il est déchiffré uniquement dans le Worker ou l'API au moment de l'appel.

Permissions minimales documentées : `Zone:Read` et `DNS:Edit`, limitées aux
zones concernées.

- **Zone** : recherchée en remontant les labels du nom (`GET /zones?name=`),
  identifiant mémorisé sur le domaine.
- **Enregistrements gérés** (`manage_dns`) : A (et AAAA si IPv6 configurée)
  vers les adresses publiques, non proxifiés, commentaire
  `deployops:<id du domaine>`. Leurs identifiants sont conservés
  (`dns_records`) : DeployOps ne modifie ou ne supprime **que** ce qu'il a
  créé. Un enregistrement existant non géré portant le même nom est un
  conflit signalé, jamais écrasé.
- **DNS-01** : enregistrement TXT `_acme-challenge.<nom>` créé pour le défi,
  supprimé ensuite.

### Certificats (§14.5)

DeployOps gère lui-même ACME avec la bibliothèque **lego v5** (celle que
Traefik utilise), plutôt que le résolveur ACME de Traefik :

- le jeton Cloudflare reste chiffré en base, au lieu d'une variable
  d'environnement statique de Traefik ;
- l'état, l'expiration et les erreurs de chaque certificat sont en base et
  affichés (§14.5 « suivi de l'expiration et de l'état ») ;
- la même logique sert HTTP-01, DNS-01 et wildcard.

**Compte ACME** (`acme_accounts`) : un par annuaire
(`DEPLOYOPS_ACME_DIRECTORY_URL`, défaut Let's Encrypt production ;
`https://acme-staging-v02.api.letsencrypt.org/directory` pour l'essai),
contact `DEPLOYOPS_ACME_EMAIL`, clé ECDSA P-256 chiffrée
(`acme_account:<id>:key`). Une autorité privée (essais, Pebble) se déclare
avec `DEPLOYOPS_ACME_CA_FILE`.

**Certificat** (`certificates`, un par domaine) : état `pending`, `valid`,
`failed` ; dates `not_before` / `not_after`, émetteur, dernière erreur non
sensible, prochaine tentative. Chaîne en clair (publique), **clé privée ECDSA
P-256 chiffrée** (`certificate:<domaine>:key`). Le Worker écrit les fichiers
dans `traefik/certs/<id>.crt` (`0644`) et `<id>.key` (`0600`) — la base
reste la source : les fichiers sont réécrits à la réconciliation.

**Défis** :

- **HTTP-01** : le Worker enregistre la réponse en base
  (`acme_http_challenges`, expiration 1 h) ; l'API la sert sur
  `GET /.well-known/acme-challenge/{token}` (public, jeton validé) ; le
  fichier commun de Traefik y envoie ce chemin pour tous les hôtes, sur
  l'entrypoint `web` (`DEPLOYOPS_TRAEFIK_ACME_UPSTREAM`).
- **DNS-01** : via le fournisseur Cloudflare du domaine ; propagation
  vérifiée par lego sur les serveurs faisant autorité.
- **Wildcard** : `*.base` en DNS-01 uniquement.

**Émission et renouvellement** :

- tâche `certificate:issue` par domaine (unique), mise en file à la création
  d'un domaine TLS et à la demande ;
- tâche `certificates:renew` (toutes les heures) : met en file les domaines
  sans certificat valide ou expirant dans moins de
  `DEPLOYOPS_ACME_RENEW_BEFORE` (30 jours), dont la prochaine tentative est
  échue ;
- échec : attente croissante (1 h, 6 h, puis 24 h) pour respecter les limites
  de Let's Encrypt ; le certificat précédent reste servi tant qu'il est
  valide ;
- succès : `routing:sync` de l'environnement pour déclarer le certificat.

Tant qu'aucun certificat n'est valide, Traefik présente son certificat par
défaut sur HTTPS, et la redirection HTTP → HTTPS n'est **pas** appliquée :
le domaine reste utilisable en HTTP le temps de l'émission ; l'interface
indique « HTTPS forcé dès que le certificat sera valide ».

### Suppression (§14.3)

Supprimer un domaine retire sa route (`routing:sync`), ses enregistrements
DNS gérés (tâche `dns:cleanup`, réessayée), son certificat et ses fichiers.

## Conséquences

- lego et ses dépendances (`go-jose`, `miekg/dns`) entrent dans le Worker.
- Les certificats sont rechargés par Traefik à chaud via le File Provider.
- La validation HTTP-01 suppose que le port 80 public atteigne Traefik et
  que l'API DeployOps soit joignable depuis Traefik.
- La vérification de bout en bout contre Let's Encrypt (staging) exige un
  serveur public : elle est décrite dans le guide de développement ; les
  tests automatisés utilisent Pebble (autorité ACME de test) et des doubles
  HTTP de Cloudflare.
