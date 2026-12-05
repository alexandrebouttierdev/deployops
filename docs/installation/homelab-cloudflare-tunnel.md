# Homelab : DeployOps derrière Cloudflare Tunnel

Ce guide installe DeployOps sur une machine à domicile, par exemple un mini-PC
x86_64 (Dell OptiPlex ou équivalent) branché derrière une box Internet.

- **Aucun port n'est ouvert sur la box.** `cloudflared` établit une
  connexion sortante vers Cloudflare, qui relaie les visiteurs.
- **Cloudflare assure HTTPS** pour la console et les applications.
- **Le domaine peut rester chez son registrar** (OVH, par exemple). Seul son
  DNS passe chez Cloudflare.

Choix et limites : [ADR-016](../decisions/ADR-016-cloudflare-tunnel.md). En
résumé, Cloudflare voit le trafic en clair, puisqu'il termine HTTPS.

> [!TIP]
> Si DeployOps n'a pas à être joignable depuis Internet, le mode **réseau
> local** suffit : ni domaine public, ni compte Cloudflare, ni jeton
> ([lan.md](lan.md)). Avec `install.sh`, Cloudflare Tunnel se choisit
> explicitement : `--exposure cloudflare-tunnel` (ou le choix 3 du menu), le
> jeton dans `DEPLOYOPS_TUNNEL_TOKEN` ; une installation existante y passe par
> `sudo deployops-reconfigure --exposure cloudflare-tunnel`.

Le guide suit l'[installation Docker Compose](docker-compose.md) ; seules les
étapes propres au tunnel sont détaillées ici. Pour l'installation native, voir
la [dernière section](#installation-native).

## 1. La machine

- Ubuntu Server 24.04 LTS ou Debian 13, x86_64.
- 8 Go de RAM conseillés (le démon de build est limité à 4 Go par défaut),
  un SSD d'au moins 64 Go (images, cache de build, sauvegardes).
- Une adresse fixe sur le réseau local (bail DHCP réservé dans la box) pour
  l'administration en SSH.
- Désactivez la mise en veille. Dans le BIOS, réglez « AC Recovery » sur
  « Power On » : la machine redémarre seule après une coupure de courant.
- Suivez les [prérequis communs](README.md#prérequis-communs) : Docker
  Engine, plugin Compose, espaces de noms utilisateur non privilégiés. Les
  ports 80 et 443 n'ont **pas** besoin d'être joignables depuis Internet.

## 2. Le DNS du domaine chez Cloudflare

Cloudflare Tunnel ne publie que des noms dont la zone DNS est gérée par
Cloudflare. L'offre gratuite suffit.

1. Créez un compte Cloudflare, puis **Add a site** (ou « Ajouter un
   domaine ») avec votre domaine, par exemple `mondomaine.fr`, et l'offre
   **Free**.
2. Cloudflare importe les enregistrements existants. **Vérifiez-les**,
   surtout ceux de la messagerie (MX, SPF, DKIM) si vous utilisez la
   messagerie d'OVH : un enregistrement oublié coupe les e-mails.
3. Cloudflare indique deux serveurs de noms
   (`xxx.ns.cloudflare.com` et `yyy.ns.cloudflare.com`).
4. Chez OVH, dans l'espace client (Web Cloud → Noms de domaine →
   `mondomaine.fr`) :
   - si **DNSSEC** est actif, désactivez-le **avant** de changer les
     serveurs DNS ; sinon le domaine cesse de résoudre ;
   - onglet **Serveurs DNS** → **Modifier les serveurs DNS** : remplacez
     ceux d'OVH par les deux serveurs de Cloudflare.
5. Attendez que Cloudflare affiche la zone comme **Active** : de quelques
   minutes à 24 heures. DNSSEC peut ensuite être réactivé depuis
   Cloudflare (DNS → Settings), en reportant l'enregistrement DS chez OVH.
6. Dans Cloudflare, SSL/TLS → Edge Certificates : activez **Always Use
   HTTPS**. Derrière le tunnel, DeployOps ne redirige pas lui-même vers
   HTTPS ; Cloudflare s'en charge.

Le certificat gratuit de Cloudflare (Universal SSL) couvre `mondomaine.fr` et
`*.mondomaine.fr`, **pas** les noms de deuxième niveau comme
`app.preview.mondomaine.fr`. Pour les applications, choisissez donc des noms
du type `app.mondomaine.fr`.

## 3. Le tunnel

Dans Cloudflare : **Zero Trust → Networks → Tunnels → Create a tunnel**.

1. Type **Cloudflared**, nom `homelab` (par exemple).
2. Cloudflare propose une commande d'installation qui contient le **jeton**
   du tunnel (la longue valeur après `--token`). Copiez ce jeton. N'installez
   **pas** le connecteur proposé : DeployOps le fournit.
3. Ajoutez les routes publiques du tunnel. Selon la version du tableau de
   bord, l'écran s'appelle « Public Hostnames » ou « Published application
   routes ». Pour chaque nom, indiquez le service **HTTP** et l'URL
   `deployops-traefik:80` :

   | Nom public | Service |
   |---|---|
   | `deploy.mondomaine.fr` (la console) | `http://deployops-traefik:80` |
   | `app.mondomaine.fr` (chaque application) | `http://deployops-traefik:80` |

   Cloudflare crée lui-même l'enregistrement DNS de chaque nom (un CNAME
   vers `<id>.cfargotunnel.com`, proxifié).

   Pour ne pas ajouter une route à chaque application, publiez plutôt un
   **wildcard** `*.mondomaine.fr` vers le même service. Ajoutez alors à la
   main, dans DNS → Records, un enregistrement `CNAME` nommé `*`, de cible
   `<id du tunnel>.cfargotunnel.com`, **proxifié** (nuage orange). L'id du
   tunnel s'affiche dans la liste des tunnels.

Le jeton donne le droit de faire tourner ce tunnel. Traitez-le comme un mot
de passe : il ne va que dans `.env`, en 600.

## 4. Installation

Suivez l'[installation Docker Compose](docker-compose.md) (étapes 1 à 3),
avec ces valeurs dans `/opt/deployops/.env` :

```sh
DEPLOYOPS_PUBLIC_URL=https://deploy.mondomaine.fr
DEPLOYOPS_TRAEFIK_CONSOLE_ROUTE=true
DEPLOYOPS_EXPOSURE=cloudflare-tunnel
# Vides : les noms résolvent vers Cloudflare, pas vers la box.
DEPLOYOPS_PUBLIC_IPV4=
DEPLOYOPS_PUBLIC_IPV6=
CLOUDFLARE_TUNNEL_TOKEN=<jeton du tunnel>
COMPOSE_PROFILES=tunnel
# Facultatif : Traefik n'est joignable que par le tunnel et la machine
# elle-même, pas par le réseau local.
HTTP_PORT=127.0.0.1:80
HTTPS_PORT=127.0.0.1:443
```

`DEPLOYOPS_ACME_EMAIL` peut rester vide : aucun certificat n'est demandé à
Let's Encrypt dans ce mode.

```sh
sudo docker compose up -d --wait
sudo docker compose logs cloudflared   # « Registered tunnel connection » (×4)
```

Ouvrez `https://deploy.mondomaine.fr` : le certificat présenté est celui de
Cloudflare. Connectez-vous avec l'administrateur créé par `create-admin`.

## 5. Applications et domaines

Dans la console, page de l'application → **Domaines** → **Ajouter un
domaine** :

- le formulaire ne propose ni certificat ni gestion DNS : Cloudflare les
  assure. La liste affiche « HTTPS par Cloudflare » ;
- le nom doit être publié dans le tunnel (route dédiée ou wildcard, étape 3),
  sinon Cloudflare répond par une erreur 404 ou 530 ;
- **Vérifier le DNS** confirme seulement que le nom résout.

Les webhooks GitHub et GitLab arrivent par le tunnel, à l'adresse affichée
dans la console (`https://deploy.mondomaine.fr/api/v1/webhooks/…`). Si un
webhook échoue avec un code 403, consultez Security → Events dans Cloudflare.
Le « Bot Fight Mode » peut bloquer les envois automatisés.

## Diagnostic

| Symptôme | Vérifier |
|---|---|
| `cloudflared` redémarre en boucle | `docker compose logs cloudflared` : jeton vide ou erroné dans `.env` ; `COMPOSE_PROFILES=tunnel` |
| erreur Cloudflare 1033 | le tunnel n'est pas connecté : `cloudflared` arrêté ou machine hors ligne |
| erreur 502 ou 404 de Cloudflare sur un nom | la route publique du tunnel, service `http://deployops-traefik:80` ; domaine ajouté dans DeployOps et application déployée |
| boucle de redirections | une route publique pointe vers `https://…` : utilisez `http://deployops-traefik:80` |
| la console répond 404 | `DEPLOYOPS_TRAEFIK_CONSOLE_ROUTE=true`, `DEPLOYOPS_PUBLIC_URL` égale au nom publié |
| l'API refuse de démarrer (`DEPLOYOPS_EXPOSURE`) | `DEPLOYOPS_PUBLIC_URL` en `https://`, `DEPLOYOPS_PUBLIC_IPV4` et `IPV6` vides |

Depuis le réseau local, la console reste joignable en SSH :
`ssh -L 8080:127.0.0.1:8080 optiplex`, puis `http://127.0.0.1:8080`.

## Installation native

Suivez [native.md](native.md) avec `DEPLOYOPS_EXPOSURE=cloudflare-tunnel`
dans `/etc/deployops/deployops.env` (et `DEPLOYOPS_PUBLIC_IPV4` vide), puis :

```sh
sudo install -m 0600 /dev/null /etc/deployops/cloudflared.env
echo 'TUNNEL_TOKEN=<jeton du tunnel>' | sudo tee /etc/deployops/cloudflared.env >/dev/null
sudo systemctl enable --now deployops-cloudflared
```

La route publique du tunnel reste `http://deployops-traefik:80` : le
conteneur `cloudflared` rejoint le réseau Docker `deployops-edge` de Traefik.

## Ce qui a été testé

`make test-install` (en CI) bascule une installation Compose en mode tunnel.
Un client placé à l'adresse de `cloudflared` vérifie :

- la console servie en HTTP sans redirection ;
- la connexion ;
- l'adresse du visiteur transmise jusqu'à l'API ;
- le refus d'un `X-Forwarded-For` venu d'ailleurs.

Le vrai `cloudflared` relié à un vrai tunnel, ainsi que l'unité native
`deployops-cloudflared.service`, restent à valider sur la machine cible.
