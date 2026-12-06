# ADR-017 — Exposition sur le réseau local et choix explicite du mode

- **Statut :** Accepté
- **Date :** 2026-12-05
- **Références :** [ADR-010](ADR-010-traefik-integration.md),
  [ADR-011](ADR-011-domains-dns-certificates.md), [ADR-014](ADR-014-distribution.md),
  [ADR-016](ADR-016-cloudflare-tunnel.md)

## Contexte

`install.sh` connaissait deux expositions : `direct` (ports 80 et 443 ouverts,
Let's Encrypt) et `cloudflare-tunnel` (ADR-016). Une seule question les
départageait : « Le serveur est-il joignable directement depuis Internet ? ».
Répondre **non** activait Cloudflare Tunnel et réclamait un jeton.

Or le cas le plus courant d'un homelab est un serveur **qui n'a pas à être
joignable depuis Internet** : une machine Debian à `192.168.1.28`, utilisée
depuis le réseau de la maison ou du bureau. Ce cas exigeait jusqu'ici un
domaine public, un certificat public et un compte Cloudflare, sans en avoir
besoin.

## Décision

### Trois modes indépendants, choisis explicitement

`DEPLOYOPS_EXPOSURE` accepte un troisième mode, `lan`. `install.sh` présente
les trois modes dans un menu, **réseau local en premier et par défaut** :

| Mode | Console | Certificats | Ports entrants | Cloudflare |
|---|---|---|---|---|
| `lan` | `http://192.168.1.28` ou `http://deployops.lan` | aucun | port HTTP sur l'adresse locale | non |
| `direct` | `https://deploy.example.com` | Let's Encrypt | 80 et 443 | non (DNS géré facultatif) |
| `cloudflare-tunnel` | `https://deploy.example.com` | Cloudflare | aucun | tunnel, jeton requis |

Règles :

- **Cloudflare Tunnel n'est jamais activé sans être choisi** : par le menu,
  `--exposure cloudflare-tunnel` ou l'ancien `--tunnel`. Aucune réponse à une
  autre question n'y mène, et un `DEPLOYOPS_TUNNEL_TOKEN` présent dans
  l'environnement ne l'active pas.
- Le jeton du tunnel n'est demandé que dans ce mode.
- Sans `--exposure` (installation sans question), une `--url https://…`
  désigne le mode `direct`, comme avant ; sinon le mode est `lan`.
- Lu dans la configuration, un `DEPLOYOPS_EXPOSURE` absent vaut `direct` :
  les installations antérieures ne changent pas.

### Le mode `lan`

**API et Worker** (`internal/config`) :

- `DEPLOYOPS_PUBLIC_URL`, si définie, est une URL `http://` dont l'hôte est
  une adresse IPv4 ou un nom local, éventuellement à une seule étiquette
  (`route.ValidConsoleHost`).
- Le cookie de session n'a pas l'attribut `Secure` (les navigateurs refusent
  un cookie `Secure` reçu en HTTP) ; `DEPLOYOPS_SESSION_COOKIE_SECURE=true`
  est refusé au démarrage, plutôt qu'une connexion qui échouerait sans
  message. Aucun en-tête HSTS n'est envoyé (console en HTTP).
- `DEPLOYOPS_PUBLIC_IPV4` porte l'adresse locale du serveur : la vérification
  DNS des domaines compare leur résolution (DNS local) à cette adresse. Elle
  n'est **jamais publiée** chez un fournisseur DNS : pour un domaine dont les
  enregistrements étaient gérés avant un passage en `lan`, la synchronisation
  n'a aucune adresse à publier (comme derrière le tunnel).

**Traefik** : la console est servie sur le point d'entrée HTTP, sans
redirection ni résolveur de certificat, comme derrière le tunnel. Sa règle
`Host()` accepte une adresse IPv4 ou un nom à une étiquette, **pour le seul
routeur de la console** : la grammaire des fichiers générés (ADR-010) reste
stricte pour les applications.

**Domaines** : HTTP uniquement. Un domaine se crée sans certificat
(`tls: none`), sans redirection vers HTTPS et sans enregistrement géré chez
un fournisseur DNS ; un wildcard n'exige pas de défi DNS-01. Les domaines
créés avant un passage en `lan` gardent leur réglage en base mais sont servis
en HTTP, redirection vers le domaine principal comprise. L'émission et le
renouvellement des certificats sont arrêtés : aucune autorité publique ne
joint un serveur du réseau local, et des échecs répétés n'auraient produit que
des notifications.

**Réseau** : Traefik ne publie que le port HTTP, **sur l'adresse locale du
serveur** (`192.168.1.28:80`), jamais le port 443 :

- Compose : surcharge `compose.lan.yaml`, chargée par
  `COMPOSE_FILE=/opt/deployops/compose.yaml:/opt/deployops/compose.lan.yaml`
  (chemins absolus : Compose les résout depuis le répertoire courant) et
  `LAN_BIND_ADDR`. La balise `!override` demande Compose 2.24.4 ; le script
  le vérifie.
- Natif : `/etc/deployops/traefik.env` remplace les ports publiés par défaut
  de `deployops-traefik.service` (`TRAEFIK_PUBLISH`). Sans ce fichier, l'unité
  publie 80 et 443 comme avant.

Aucun conteneur `cloudflared` n'est démarré.

### Mode enregistré, conservé, modifiable

Le mode est écrit dans la configuration (`.env` ou `deployops.env`). Une mise
à jour le relit et le conserve **sans rien redemander** ; un `--exposure`
différent est refusé avec l'indication de la commande de reconfiguration.

`install.sh --reconfigure` (installé aussi en `deployops-reconfigure`) change
le mode d'une installation existante : mêmes questions ou options, écriture
de la configuration (les réglages de l'ancien mode, jeton du tunnel compris,
sont retirés), redémarrage de Traefik, de l'API, du Worker et, selon le cas,
démarrage ou arrêt de `cloudflared`. Données, secrets et image ne changent
pas ; aucune sauvegarde n'est nécessaire.

## Conséquences

- Un homelab fonctionne sans domaine public, sans certificat public et sans
  compte Cloudflare. Les noms des applications (`app.lan`) sont à déclarer
  dans le DNS local (box, Pi-hole, fichier hosts).
- La console et les applications circulent **en clair sur le réseau local** :
  le mode n'a de sens que sur un réseau de confiance. Pour un accès depuis
  Internet, `direct` ou `cloudflare-tunnel`.
- La liaison de Traefik à l'adresse locale exige qu'elle soit fixe
  (réservation DHCP) : si elle change, Traefik ne démarre plus, et
  `deployops-reconfigure --ipv4 <nouvelle adresse>` la corrige.
- Un passage de `direct` à `lan` laisse les certificats déjà obtenus en base,
  inutilisés ; un retour en `direct` reprend leur renouvellement.

## Tests

- Go : configuration du mode, console HTTP sur une IP (rendu et validation
  Traefik), projection des routes en HTTP, règles des domaines, arrêt de
  l'émission des certificats, endpoint `/platform`.
- Interface : formulaire de domaine sans certificat ni DNS géré en mode `lan`.
- `scripts/test/install-exposure.sh` (sans root ni démon Docker) : choix du
  mode, questions et refus de chacun, configuration écrite en Compose et en
  natif, passages d'un mode à l'autre, conservation lors d'une mise à jour, et
  rendu réel de `docker compose config` (ports publiés, `cloudflared`).
- `scripts/test/installer.sh` (VM jetable, CI) : reconfiguration d'une
  installation réelle en `lan` sur l'adresse privée de la machine (console en
  HTTP, connexion, aucun port 443, rien sur 127.0.0.1), puis retour en
  `direct` avec une configuration identique.
