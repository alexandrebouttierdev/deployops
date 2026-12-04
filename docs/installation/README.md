# Installation de DeployOps

DeployOps s'installe sur un serveur Linux unique, de deux façons
([ADR-014](../decisions/ADR-014-distribution.md)) :

| Mode | Pour qui | Guide |
|---|---|---|
| **Docker Compose** (recommandé) | tout est conteneurisé : PostgreSQL, Redis, BuildKit, Traefik, API, Worker | [docker-compose.md](docker-compose.md) |
| **Natif systemd** | API et Worker en services système, PostgreSQL et Redis de la distribution | [native.md](native.md) |

Dans les deux cas : [sauvegarde et restauration](backup.md).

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
