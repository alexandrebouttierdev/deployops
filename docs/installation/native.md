# Installation native (systemd)

> [!TIP]
> `curl -fsSL https://alexandrebouttierdev.github.io/deployops/install.sh | sudo bash -s -- --mode native`
> installe PostgreSQL et Redis de la distribution s'ils manquent, puis l'API
> et le Worker. Il ne demande pas Docker et ne l'installe pas. Si `docker`
> est déjà utilisable, Traefik et BuildKit restent des conteneurs ; sinon les
> binaires sont compilés sur l'hôte et l'API écoute sur `127.0.0.1:8080`
> ([installation en une commande](README.md#installation-en-une-commande)).
> Ce guide détaille l'installation manuelle, qui utilise Docker.

L'API et le Worker tournent en services systemd ; PostgreSQL et Redis
viennent de la distribution ; Traefik et BuildKit restent des conteneurs
Docker pilotés par systemd ([ADR-014](../decisions/ADR-014-distribution.md)).
Exemple pour Debian 13 ou Ubuntu 24.04 ; les prérequis sont dans
[README.md](README.md). Derrière Cloudflare Tunnel (homelab), voir aussi
[homelab-cloudflare-tunnel.md](homelab-cloudflare-tunnel.md#installation-native).

## 1. Dépendances

```sh
sudo apt install postgresql redis-server
# Docker Engine et le plugin buildx : https://docs.docker.com/engine/install/
```

PostgreSQL 16 ou plus récent. Base et rôle :

```sh
pw="$(openssl rand -hex 24)"; echo "$pw"     # à reporter dans deployops.env
sudo -u postgres psql -c "CREATE ROLE deployops LOGIN PASSWORD '$pw'" -c "CREATE DATABASE deployops OWNER deployops"
```

Redis écoute par défaut sur `127.0.0.1:6379` ; activez la persistance
(`appendonly yes` dans `/etc/redis/redis.conf`) pour ne pas perdre les tâches
en attente à un redémarrage.

## 2. Binaires et interface web

Depuis une copie du dépôt à la version voulue (Go et pnpm requis), ou en les
extrayant de l'image (`make image`) :

```sh
make build web-build
sudo install -m 0755 bin/deployops-api bin/deployops-worker /usr/local/bin/
sudo install -d /usr/local/share/deployops && sudo cp -r web/dist /usr/local/share/deployops/web
```

Sans Go ni Node sur le serveur :

```sh
id="$(sudo docker create deployops:local)"
sudo install -d /usr/local/share/deployops
sudo docker cp "$id:/usr/local/bin/deployops-api" /usr/local/bin/
sudo docker cp "$id:/usr/local/bin/deployops-worker" /usr/local/bin/
sudo docker cp "$id:/usr/share/deployops/web" /usr/local/share/deployops/web
sudo docker rm "$id"
```

## 3. Utilisateur, configuration, données

L'UID/GID 10001 est partagé avec le conteneur Traefik, qui lit les clés
privées des certificats (0600).

```sh
sudo groupadd --system --gid 10001 deployops
sudo useradd --system --uid 10001 --gid deployops --home-dir /var/lib/deployops --shell /usr/sbin/nologin deployops
sudo install -d -o deployops -g deployops -m 0750 /var/lib/deployops \
  /var/lib/deployops/traefik /var/lib/deployops/traefik/{dynamic,certs,last-valid,staging}
sudo install -d -o deployops -g deployops -m 0700 /var/lib/deployops/traefik-acme

sudo install -d -m 0750 /etc/deployops
sudo install -m 0600 deploy/systemd/deployops.env.example /etc/deployops/deployops.env
sudo install -m 0644 deploy/compose/traefik.yaml /etc/deployops/traefik.yaml
deployops-api generate-encryption-key        # → DEPLOYOPS_ENCRYPTION_KEY
sudoedit /etc/deployops/deployops.env
```

Renseignez le mot de passe dans `DEPLOYOPS_DATABASE_URL`, la clé,
`DEPLOYOPS_PUBLIC_URL` et `DEPLOYOPS_PUBLIC_IPV4`. **Copiez la clé hors du
serveur** ([backup.md](backup.md)).

## 4. Services

```sh
sudo install -m 0644 deploy/systemd/*.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now deployops-buildkitd deployops-traefik deployops-api deployops-worker
sudo sh -c 'set -a; . /etc/deployops/deployops.env; exec setpriv --reuid deployops --regid deployops --init-groups deployops-api create-admin --email vous@example.com'
```

(`/etc/deployops/deployops.env` n'est lisible que par root : la commande le
lit en root, puis lance `create-admin` sous l'utilisateur `deployops`.)
Les autres comptes se créent ensuite dans la console, page
**Utilisateurs**.

`deployops-traefik` crée le réseau Docker `deployops-edge`
(`172.31.250.0/24`) : l'API écoute sur sa passerelle `172.31.250.1:8080`,
joignable par Traefik et depuis le serveur, jamais depuis Internet.
`deployops-api` applique les migrations avant chaque démarrage.

## Mise à jour

```sh
sudo install -m 0755 deploy/backup.sh /usr/local/bin/deployops-backup   # une fois
sudo DEPLOYOPS_MODE=native deployops-backup backup
# nouveaux binaires et interface (étape 2), nouvelles unités si elles ont changé
sudo systemctl daemon-reload
sudo systemctl restart deployops-api deployops-worker
```

## Désinstallation

`curl -fsSL https://alexandrebouttierdev.github.io/deployops/uninstall.sh | sudo bash` fait ce qui suit
(`--purge` pour tout supprimer, voir
[désinstallation](README.md#désinstallation)). À la main :

```sh
sudo DEPLOYOPS_MODE=native deployops-backup backup /root
sudo systemctl disable --now deployops-worker deployops-api deployops-traefik deployops-buildkitd
sudo rm /etc/systemd/system/deployops-*.service && sudo systemctl daemon-reload
sudo docker network rm deployops-edge; sudo docker volume rm deployops-buildkitd-cache
# puis, pour tout effacer : base « deployops », /var/lib/deployops, /etc/deployops,
# /usr/local/bin/deployops-*, /usr/local/share/deployops, utilisateur deployops.
```

Les applications déployées (`dop-*`) continuent de tourner ; arrêtez-les
avec `docker compose -p <projet> down`.

## Diagnostic

| Commande | Usage |
|---|---|
| `systemctl status deployops-api deployops-worker` | état, dernière erreur |
| `journalctl -u deployops-worker -e` | journaux JSON du Worker |
| `sudo -u deployops docker buildx ls` | ne fonctionne pas (pas de groupe docker hors du service) ; voir le journal du Worker (« BuildKit builder ») |
| `docker logs deployops-traefik` | certificats, routes |
| `curl -s http://172.31.250.1:8080/ready` | préparation de l'API (base, Redis) |
| `systemd-analyze security deployops-worker` | durcissement effectif |

## Ce qui a été testé

`make test-native` (job CI « Installation native (systemd) », sur la VM
Ubuntu 24.04 jetable du runner) déroule ce guide commande par commande,
binaires extraits de l'image : PostgreSQL et Redis de la distribution,
utilisateur, unités activées, `create-admin` ; console via Traefik
(redirection HTTP → HTTPS, HSTS, connexion, `X-Forwarded-For` du client
ignoré) ; git, build BuildKit et `docker compose up` exécutés avec le
durcissement exact de `deployops-worker.service` ; sauvegarde, perte,
restauration ; mise à jour (binaires, unités, redémarrage) sans perte de
session ni de données ; redémarrage de Docker, après lequel Traefik,
BuildKit et l'API repartent seuls. Les unités passent aussi
`systemd-analyze verify` et `systemd-analyze security` (1,3 et 1,7, « OK »).

Restent à constater sur un vrai serveur : un redémarrage complet de la
machine et l'émission d'un certificat Let's Encrypt de production
([acceptance-v1.md](../development/acceptance-v1.md#validation-sur-vm)).
