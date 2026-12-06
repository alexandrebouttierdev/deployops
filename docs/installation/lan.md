# Réseau local : DeployOps sans Internet, sans certificat, sans Cloudflare

Le mode d'exposition **`lan`** sert DeployOps et ses applications **sur le
réseau local uniquement**, en HTTP :

- console à une adresse IP privée (`http://192.168.1.28`) ou à un nom local
  (`http://deployops.lan`) ;
- aucun domaine public, aucun certificat Let's Encrypt, aucun compte
  Cloudflare, aucun jeton ;
- Traefik ne publie que le port HTTP, sur l'adresse du serveur dans le réseau
  local ; le port 443 n'est pas ouvert.

C'est le mode **par défaut** de `install.sh`. Choix et limites :
[ADR-017](../decisions/ADR-017-lan-exposure.md). Pour un accès depuis
Internet : mode `direct` ([README](README.md)) ou
[Cloudflare Tunnel](homelab-cloudflare-tunnel.md).

## Installation (Debian 13, 192.168.1.28)

```sh
curl -fsSL https://alexandrebouttierdev.github.io/deployops/install.sh | sudo bash
```

Au menu **Exposition**, gardez `1) Réseau local (LAN)` (touche Entrée).
Le script propose ensuite l'adresse détectée du serveur (`192.168.1.28`) et la
console `http://192.168.1.28` : Entrée pour accepter, ou tapez un nom local
(`http://deployops.lan`) ou un autre port (`http://192.168.1.28:8080`, si le
port 80 est déjà pris). Il ne demande ni jeton, ni e-mail Let's Encrypt.

Sans question :

```sh
curl -fsSL https://alexandrebouttierdev.github.io/deployops/install.sh | sudo DEPLOYOPS_ADMIN_PASSWORD='…' bash -s -- \
  --exposure lan --ipv4 192.168.1.28 --url http://192.168.1.28 \
  --admin-email vous@example.com --install-docker --yes
```

`--url` est facultative (défaut : `http://<adresse>`). L'adresse doit être
privée (10/8, 172.16/12, 192.168/16, 100.64/10) : le script refuse une
adresse publique, qui exposerait la console en clair sur Internet.

Puis, depuis un poste du réseau local : `http://192.168.1.28`.

## Ce que le script configure

| | Docker Compose (`/opt/deployops/.env`) | Natif (`/etc/deployops/`) |
|---|---|---|
| Mode | `DEPLOYOPS_EXPOSURE=lan` | `DEPLOYOPS_EXPOSURE=lan` dans `deployops.env` |
| Console | `DEPLOYOPS_PUBLIC_URL=http://192.168.1.28` | idem |
| Adresse attendue des domaines | `DEPLOYOPS_PUBLIC_IPV4=192.168.1.28` | idem |
| Ports de Traefik | `COMPOSE_FILE=…/compose.yaml:…/compose.lan.yaml`, `LAN_BIND_ADDR=192.168.1.28`, `HTTP_PORT=80` | `traefik.env` : `TRAEFIK_PUBLISH=--publish 192.168.1.28:80:80` |
| Cloudflare | `CLOUDFLARE_TUNNEL_TOKEN` vide, pas de profil `tunnel` | pas de `cloudflared.env` |

L'API et le Worker en déduisent le reste : cookie de session sans `Secure`
(HTTP), console servie par Traefik en HTTP, domaines sans certificat,
émission des certificats arrêtée.

L'adresse du serveur doit rester fixe : réservez-la dans le DHCP de la box.

## Domaines des applications

Les domaines se déclarent comme d'habitude (onglet **Domaines** de
l'application), en HTTP : pas de choix de certificat ni de gestion DNS. Le nom
(`app.lan`, `app.maison.arpa`, `*.apps.lan`) doit résoudre vers
`192.168.1.28` **dans le DNS du réseau local** : box, Pi-hole, AdGuard Home,
dnsmasq, ou le fichier `hosts` de chaque poste. Le bouton **Vérifier le DNS**
compare la résolution vue par le serveur à cette adresse.

## Mises à jour et changement de mode

Relancer la commande d'installation met DeployOps à jour **sans rien
redemander** : le mode `lan` est relu dans la configuration et conservé.

Pour changer de mode plus tard (ouvrir l'accès depuis Internet, par exemple) :

```sh
sudo deployops-reconfigure                                     # menu, mode actuel proposé
sudo deployops-reconfigure --exposure direct --url https://deploy.example.com --ipv4 203.0.113.10
sudo DEPLOYOPS_TUNNEL_TOKEN='…' deployops-reconfigure --exposure cloudflare-tunnel --url https://deploy.example.com
sudo deployops-reconfigure --exposure lan --ipv4 192.168.1.30  # nouvelle adresse locale
```

(`deployops-reconfigure` est `install.sh --reconfigure`, installé avec
DeployOps.) La configuration est réécrite, les réglages de l'ancien mode
retirés (jeton du tunnel compris), puis Traefik, l'API, le Worker et, selon le
mode, `cloudflared` redémarrent. Les données, les secrets et la clé de
chiffrement ne changent pas.

## Sécurité

- En mode `lan`, la console et les applications circulent **en clair** sur le
  réseau local : réservez-le à un réseau de confiance, et ne redirigez aucun
  port de la box vers le serveur.
- Traefik n'écoute que sur l'adresse locale : ni le port 443, ni les autres
  interfaces (VPN, Docker, IPv6) ne publient la console.
- Le reste ne change pas : API sur la seule interface locale (Compose :
  `127.0.0.1:8080`), Worker et socket Docker
  ([revue de sécurité](../security/security-review.md)).

## Ce qui a été testé

- `make test-install-exposure` : choix du mode (réseau local par défaut,
  tunnel jamais implicite), configuration écrite en Compose et en natif,
  passages d'un mode à l'autre, rendu réel de `docker compose config`
  (`192.168.1.28:80` seul publié, pas de `cloudflared`).
- `make test-installer` (CI, VM jetable) : reconfiguration d'une installation
  réelle en `lan` sur l'adresse privée de la machine, console et connexion en
  HTTP, aucun port 443, puis retour en `direct`.
