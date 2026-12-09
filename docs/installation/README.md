# Installation de DeployOps

DeployOps s'installe sur un serveur Linux unique, de deux façons
([ADR-014](../decisions/ADR-014-distribution.md)) :

| Mode | Pour qui | Guide |
|---|---|---|
| **Docker Compose** (recommandé) | tout est conteneurisé : PostgreSQL, Redis, BuildKit, Traefik, API, Worker | [docker-compose.md](docker-compose.md) |
| **Natif systemd** | API et Worker en services système, PostgreSQL et Redis de la distribution | [native.md](native.md) |

Dans les deux cas : [sauvegarde et restauration](backup.md).

Trois expositions, au choix, indépendantes du mode d'installation
([ADR-016](../decisions/ADR-016-cloudflare-tunnel.md),
[ADR-017](../decisions/ADR-017-lan-exposure.md)) :

| Exposition | Console | Pour qui | Guide |
|---|---|---|---|
| **Réseau local** (`lan`, défaut) | `http://192.168.1.28`, HTTP sans certificat | homelab ou bureau, aucun accès depuis Internet ; ni domaine public, ni compte Cloudflare | [lan.md](lan.md) |
| **Internet direct** (`direct`) | `https://deploy.example.com`, Let's Encrypt | serveur joignable sur les ports 80 et 443 | ci-dessous |
| **Cloudflare Tunnel** (`cloudflare-tunnel`) | `https://deploy.example.com`, HTTPS par Cloudflare | accès Internet sans port entrant ; jeton du tunnel | [homelab-cloudflare-tunnel.md](homelab-cloudflare-tunnel.md) |

Cloudflare Tunnel n'est jamais activé sans être choisi.

## Installation en une commande

Le script [`install.sh`](../../install.sh) déroule l'un ou l'autre guide :

```sh
curl -fsSL https://alexandrebouttierdev.github.io/deployops/install.sh | sudo bash                                        # Docker Compose
curl -fsSL https://alexandrebouttierdev.github.io/deployops/install.sh | sudo bash -s -- --mode native                    # systemd natif
curl -fsSL https://alexandrebouttierdev.github.io/deployops/install.sh | sudo bash -s -- --exposure direct                # Internet, Let's Encrypt
curl -fsSL https://alexandrebouttierdev.github.io/deployops/install.sh | sudo bash -s -- --exposure cloudflare-tunnel     # Internet, Cloudflare Tunnel
```

Il demande l'exposition (menu à trois choix, réseau local par défaut), puis
ce qu'elle seule requiert : en réseau local, l'adresse du serveur et de la
console ; en direct, l'adresse de la console et l'IP publique ; avec
Cloudflare Tunnel, l'adresse de la console et le jeton du tunnel. Il demande
enfin l'e-mail de l'administrateur, puis :

1. en mode Docker Compose, vérifie Docker Engine 25+, Compose v2 et buildx,
   et propose d'installer Docker depuis son dépôt officiel s'il manque
   (Debian, Ubuntu). Si `download.docker.com:443` est injoignable, y compris
   en IPv4 forcé, il installe les paquets de la distribution (`docker.io`,
   Compose v2 via `docker-compose-v2` ou `docker-compose`, et buildx). Le
   dépôt officiel reste le premier choix lorsqu'il répond. Docker Engine 25+
   reste exigé : si le paquet de la distribution est plus ancien, le script
   le dit et l'installe tout de même, puis le contrôle de version s'applique ;
2. en mode natif, n'exige pas Docker et ne propose pas de l'installer. Il
   installe PostgreSQL, Redis et OpenSSL de la distribution s'ils manquent.
   Si `docker` est déjà utilisable, il construit l'image ; sinon il compile
   l'API, le Worker et l'interface sur l'hôte ;
3. autorise les espaces de noms utilisateur lorsque Docker est utilisé et que
   la distribution les restreint (BuildKit rootless, voir les prérequis) ;
4. télécharge le code de la dernière release stable à un **commit exact**.
   En mode Compose (ou en natif si Docker est déjà là), il construit l'image
   sur le serveur. Tant qu'aucune release stable n'est publiée, GitHub signale
   son absence et le script utilise `dev`. En cas d'erreur de récupération,
   réessayez ou indiquez `--version` ;
5. installe la configuration, génère les secrets et la clé de chiffrement,
   démarre les services et crée l'administrateur (mot de passe saisi sans
   écho).

**Mise à jour : relancez la même commande.** Le script reconnaît
l'installation existante, son mode et son exposition, fait une sauvegarde,
puis met à jour sans rien redemander ni toucher à la configuration et aux
secrets. Passer de Compose au natif (ou l'inverse) n'est pas pris en charge.

**Changer d'exposition** : `sudo deployops-reconfigure` (installé avec
DeployOps ; c'est `install.sh --reconfigure`), avec le menu ou les mêmes
options (`--exposure`, `--url`, `--ipv4`, jeton dans `DEPLOYOPS_TUNNEL_TOKEN`).
Données et secrets ne changent pas ; voir [lan.md](lan.md#mises-à-jour-et-changement-de-mode).

Sans question (automatisation) :

```sh
# Réseau local
curl -fsSL https://alexandrebouttierdev.github.io/deployops/install.sh | sudo DEPLOYOPS_ADMIN_PASSWORD='…' bash -s -- \
  --exposure lan --ipv4 192.168.1.28 \
  --admin-email vous@example.com --install-docker --yes
# Internet direct
curl -fsSL https://alexandrebouttierdev.github.io/deployops/install.sh | sudo DEPLOYOPS_ADMIN_PASSWORD='…' bash -s -- \
  --exposure direct --url https://deploy.example.com --ipv4 203.0.113.10 \
  --admin-email vous@example.com --install-docker --yes
```

Sans `--exposure`, une `--url https://…` vaut `--exposure direct` (comme les
versions précédentes) ; sinon l'exposition est `lan`.

`--help` liste les options : `--version` (release, branche ou commit),
`--acme-email`, `--acme-ca` (staging de Let's Encrypt pour un essai),
`--image` et `--source` (image et code déjà présents sur le serveur). Le jeton
d'un tunnel se passe par `DEPLOYOPS_TUNNEL_TOKEN`, jamais en argument (visible
par les autres utilisateurs dans la liste des processus).

### Désinstallation

```sh
curl -fsSL https://alexandrebouttierdev.github.io/deployops/uninstall.sh | sudo bash                                  # données conservées
curl -fsSL https://alexandrebouttierdev.github.io/deployops/uninstall.sh | sudo bash -s -- --purge                    # tout effacer
curl -fsSL https://alexandrebouttierdev.github.io/deployops/uninstall.sh | sudo bash -s -- --purge --remove-apps      # applications comprises
```

Le script reconnaît le mode de l'installation. **Sans option**, il retire les
services de DeployOps (conteneurs, unités systemd, Worker, interface web) et
**conserve la configuration, la clé de chiffrement, la base et le répertoire
de données**, avec, en natif, les outils qui les sauvegardent
(`deployops-api`, `deployops-backup`) :
relancer `install.sh` réinstalle DeployOps sur ces données. En mode
interactif, il demande s'il faut aussi supprimer les données.

**`--purge`** fait d'abord une sauvegarde dans `/var/backups/deployops`
(`--no-backup` pour s'en passer), puis supprime la base, la configuration, la
clé, le répertoire de données, l'utilisateur `deployops` (natif) et les images
construites par `install.sh`. La confirmation se fait en tapant `supprimer`.
Sans copie de `DEPLOYOPS_ENCRYPTION_KEY` hors du serveur, cette sauvegarde ne
peut plus restaurer les secrets.

Les applications déployées (projets Compose `dop-*`) restent en place, sans
Traefik pour les publier, sauf avec **`--remove-apps`** (avec `--purge`
seulement), qui les supprime avec leurs volumes et leurs images. Docker, les
paquets PostgreSQL et Redis (natif) et les sauvegardes ne sont jamais
supprimés.

### Tests

Les deux scripts sont testés en CI dans les deux modes, sur une VM vierge :
installation sans question, console via Traefik, connexion de
l'administrateur créé, mise à jour (sauvegarde, configuration, exposition et
données conservées), reconfiguration en réseau local puis retour en direct,
désinstallation simple (application déployée et données
intactes), réinstallation sur ces données, puis désinstallation complète
(sauvegarde finale, plus aucun conteneur, volume, fichier, base ni
utilisateur). Les trois expositions sont aussi vérifiées sans root ni démon
Docker par `make test-install-exposure`.

## Prérequis communs

- Linux x86_64 ou arm64, 2 vCPU et 4 Go de RAM au minimum (8 Go conseillés :
  le démon de build est limité à 4 Go par défaut).
- Docker Engine 25 ou plus récent, avec le plugin Compose v2, pour le mode
  Docker Compose et pour le mode natif lorsque Traefik et BuildKit tournent
  en conteneurs. `install.sh` l'installe depuis le dépôt officiel, ou depuis
  les paquets de la distribution si ce dépôt est injoignable. Sans Docker,
  `install.sh --mode native` installe PostgreSQL et Redis de la distribution
  et compile les binaires sur l'hôte.
- Exposition `direct` : ports 80 et 443 ouverts vers Internet, et un nom de
  domaine pour la console (ex. `deploy.example.com`) dont les enregistrements
  A/AAAA pointent vers le serveur. Rien d'autre n'a besoin d'être exposé
  (l'API écoute en local, la console passe par Traefik).
- Exposition `cloudflare-tunnel` : aucun port entrant ; un domaine dont la
  zone est gérée par Cloudflare, publié dans le tunnel.
- Exposition `lan` : une adresse IPv4 privée et fixe (réservation DHCP) ; ni
  domaine public, ni port ouvert vers Internet. Docker Compose 2.24.4 ou plus
  récent en mode Compose.
- **Espaces de noms utilisateur non privilégiés** pour BuildKit rootless
  (ADR-008). Sur Ubuntu 23.10 et suivantes :

  ```sh
  echo 'kernel.apparmor_restrict_unprivileged_userns=0' | sudo tee /etc/sysctl.d/60-deployops-userns.conf
  sudo sysctl --system
  ```

## Après l'installation

1. Ouvrez `https://<console>` : Traefik obtient le certificat de la console
   au premier accès (TLS-ALPN-01, quelques secondes). En réseau local :
   `http://192.168.1.28`, sans certificat.
2. Connectez-vous avec l'administrateur créé pendant l'installation.
3. **Sauvegardez la clé de chiffrement hors du serveur** (gestionnaire de
   mots de passe) et planifiez les sauvegardes ([backup.md](backup.md)).
4. Ajoutez une connexion Git, une application, ses domaines.

## Sécurité à connaître

- Le Worker a accès au socket Docker : c'est l'équivalent de root sur le
  serveur. N'installez DeployOps que sur une machine qui lui est dédiée
  ([revue de sécurité](../security/security-review.md)).
- Les secrets (jetons, variables, clés privées) sont chiffrés avec
  `DEPLOYOPS_ENCRYPTION_KEY`. **Sans cette clé, ils sont irrécupérables** :
  une sauvegarde de la base seule ne suffit pas.
