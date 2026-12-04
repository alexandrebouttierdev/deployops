# Installation de DeployOps

DeployOps s'installe sur un serveur Linux unique, de deux façons
([ADR-014](../decisions/ADR-014-distribution.md)) :

| Mode | Pour qui | Guide |
|---|---|---|
| **Docker Compose** (recommandé) | tout est conteneurisé : PostgreSQL, Redis, BuildKit, Traefik, API, Worker | [docker-compose.md](docker-compose.md) |
| **Natif systemd** | API et Worker en services système, PostgreSQL et Redis de la distribution | [native.md](native.md) |

Dans les deux cas : [sauvegarde et restauration](backup.md).

## Installation en une commande

Le script [`install.sh`](../../install.sh) déroule l'un ou l'autre guide :

```sh
curl -fsSL https://alexandrebouttierdev.github.io/deployops/install.sh | sudo bash                       # Docker Compose
curl -fsSL https://alexandrebouttierdev.github.io/deployops/install.sh | sudo bash -s -- --mode native   # systemd natif
curl -fsSL https://alexandrebouttierdev.github.io/deployops/install.sh | sudo bash -s -- --tunnel        # homelab, Cloudflare Tunnel
```

Il demande l'adresse de la console, l'adresse IP publique (ou le jeton du
tunnel) et l'e-mail de l'administrateur, puis :

1. vérifie Docker Engine 25+, Compose v2 et buildx, et propose d'installer
   Docker depuis son dépôt officiel s'il manque (Debian, Ubuntu) ;
2. autorise les espaces de noms utilisateur si la distribution les restreint
   (BuildKit rootless, voir les prérequis) ;
3. télécharge le code de la dernière release (sinon de la branche `dev`) à un
   **commit exact**, et construit l'image sur le serveur ;
4. installe la configuration, génère les secrets et la clé de chiffrement,
   démarre les services et crée l'administrateur (mot de passe saisi sans
   écho).

**Mise à jour : relancez la même commande.** Le script reconnaît
l'installation existante et son mode, fait une sauvegarde, puis met à jour
sans toucher à la configuration ni aux secrets. Changer de mode n'est pas pris
en charge.

Sans question (automatisation) :

```sh
curl -fsSL https://alexandrebouttierdev.github.io/deployops/install.sh | sudo DEPLOYOPS_ADMIN_PASSWORD='…' bash -s -- \
  --url https://deploy.example.com --ipv4 203.0.113.10 \
  --admin-email vous@example.com --install-docker --yes
```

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
l'administrateur créé, mise à jour (sauvegarde, configuration et données
conservées), désinstallation simple (application déployée et données
intactes), réinstallation sur ces données, puis désinstallation complète
(sauvegarde finale, plus aucun conteneur, volume, fichier, base ni
utilisateur).

**À domicile (homelab), sans port ouvert sur la box** : DeployOps peut être
exposé par Cloudflare Tunnel, qui assure aussi HTTPS. Voir
[homelab-cloudflare-tunnel.md](homelab-cloudflare-tunnel.md)
([ADR-016](../decisions/ADR-016-cloudflare-tunnel.md)).

## Prérequis communs

- Linux x86_64 ou arm64, 2 vCPU et 4 Go de RAM au minimum (8 Go conseillés :
  le démon de build est limité à 4 Go par défaut).
- Docker Engine 25 ou plus récent, avec le plugin Compose v2.
- Ports 80 et 443 ouverts vers Internet ; rien d'autre n'a besoin d'être
  exposé (l'API écoute en local, la console passe par Traefik). En mode
  Cloudflare Tunnel, aucun port entrant.
- Un nom de domaine pour la console (ex. `deploy.example.com`) dont les
  enregistrements A/AAAA pointent vers le serveur (en mode tunnel : publié
  dans le tunnel).
- **Espaces de noms utilisateur non privilégiés** pour BuildKit rootless
  (ADR-008). Sur Ubuntu 23.10 et suivantes :

  ```sh
  echo 'kernel.apparmor_restrict_unprivileged_userns=0' | sudo tee /etc/sysctl.d/60-deployops-userns.conf
  sudo sysctl --system
  ```

## Après l'installation

1. Ouvrez `https://<console>` : Traefik obtient le certificat de la console
   au premier accès (TLS-ALPN-01, quelques secondes).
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
