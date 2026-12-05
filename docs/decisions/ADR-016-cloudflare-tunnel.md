# ADR-016 — Exposition par Cloudflare Tunnel (homelab)

- **Statut :** Accepté ; choix du mode dans `install.sh` revu par
  [ADR-017](ADR-017-lan-exposure.md) (trois modes explicites, réseau local
  par défaut, tunnel jamais implicite)
- **Date :** 2026-12-03
- **Références :** spécification §14, §20 ; [ADR-010](ADR-010-traefik-integration.md),
  [ADR-011](ADR-011-domains-dns-certificates.md), [ADR-014](ADR-014-distribution.md)

## Contexte

DeployOps supposait un serveur joignable depuis Internet sur les ports 80
et 443. Traefik y obtient les certificats Let's Encrypt de la console (TLS-ALPN-01)
et des applications (HTTP-01 ou DNS-01).

Une installation **à domicile** (homelab : un mini-PC derrière une box
Internet) ne remplit souvent pas cette condition :

- l'adresse IPv4 est partagée (CGNAT) ou change ;
- ouvrir des ports sur la box expose le réseau domestique ;
- certains opérateurs bloquent le port 80.

Cloudflare Tunnel résout ces trois points. `cloudflared`, lancé sur le
serveur, ouvre une connexion **sortante** vers Cloudflare. Cloudflare reçoit
les visiteurs en HTTPS avec son propre certificat, puis relaie leurs
requêtes dans le tunnel. Aucun port entrant n'est ouvert.

Pour cela, la zone DNS doit être gérée par Cloudflare (offre gratuite) ; le
domaine peut rester enregistré ailleurs (OVH, par exemple).

## Décision

### Un mode d'exposition explicite

`DEPLOYOPS_EXPOSURE` vaut `direct` (défaut, comportement existant) ou
`cloudflare-tunnel`. Le mode tunnel exige une `DEPLOYOPS_PUBLIC_URL` en
`https://` (l'adresse vue par les visiteurs) et refuse `DEPLOYOPS_PUBLIC_IPV4`
/ `IPV6`. Ces adresses n'ont pas de sens ici : les noms résolvent vers
Cloudflare.

### HTTPS terminé par Cloudflare, HTTP jusqu'à Traefik

`cloudflared` relaie vers `http://deployops-traefik:80` sur le réseau Docker
`edge`. Traefik ne fait plus de HTTPS dans ce mode :

- **Console** : `traefik.Core.ConsoleHTTPOnly` remplace le routeur HTTPS et
  la redirection par un routeur HTTP unique, sans résolveur de certificat.
- **Applications** : le service de routage (`routing.ExternalHTTPSSite`)
  projette chaque route sans TLS, sans redirection vers HTTPS et sans
  certificat. Une redirection HTTPS de Traefik bouclerait : la requête
  arriverait toujours en HTTP. La redirection vers le domaine principal
  cible `https://`, l'adresse vue par les visiteurs.
- **Domaines** : le cas d'usage crée les domaines en `tls: none` par défaut.
  Il refuse un certificat, la redirection HTTPS et la gestion DNS
  Cloudflare. Les messages expliquent que Cloudflare assure ces rôles.
  Un wildcard n'a plus besoin du défi DNS-01.
- Un domaine créé avant le passage au tunnel garde son mode en base ; il est
  servi en HTTP tant que le mode tunnel est actif, et peut être repassé en
  `tls: none` en le modifiant.

La redirection HTTP → HTTPS côté visiteur est confiée à Cloudflare : option
« Always Use HTTPS » de la zone (documentée dans le guide).

### Adresse du visiteur

L'API limite les tentatives de connexion par adresse IP et journalise
l'adresse du client. Elle doit donc recevoir l'adresse réelle du visiteur.

- `cloudflared` a une adresse fixe sur le réseau `edge` (`172.31.250.20`).
  Traefik conserve les en-têtes `X-Forwarded-*` de cette seule adresse
  (`forwardedHeaders.trustedIPs`). Ceux de tout autre client sont remplacés,
  comme avant.
- L'API fait confiance à Traefik et à `cloudflared`. Elle lit
  `X-Forwarded-For` de droite à gauche et retient la première adresse qui
  n'est pas un proxy de confiance : celle que Cloudflare a ajoutée. Une
  valeur forgée par le visiteur reste à gauche et est ignorée.
- Le réseau `edge` réserve ses adresses dynamiques à
  `172.31.250.128/25` (`ip_range`). Aucun conteneur ne peut donc prendre
  l'adresse fixe de Traefik ou de `cloudflared`. Ce risque existait déjà pour
  Traefik.

### Tunnel géré dans Cloudflare

Le tunnel est **géré depuis le tableau de bord Cloudflare** : il est
identifié par un jeton, et ses routes (nom public → service) se configurent
dans Cloudflare.

DeployOps fournit le connecteur :

- Docker Compose : service `cloudflared` du profil `tunnel`,
  `COMPOSE_PROFILES=tunnel` et `CLOUDFLARE_TUNNEL_TOKEN` dans `.env`.
- Installation native : unité `deployops-cloudflared.service`, jeton dans
  `/etc/deployops/cloudflared.env`.

Le conteneur n'a aucune capacité, a un système de fichiers en lecture seule
et `no-new-privileges`. Son image est épinglée (`cloudflare/cloudflared:2026.11.1`).

DeployOps **ne crée pas les routes du tunnel**. L'administrateur publie
chaque nom (console, domaines d'applications), ou un wildcard, vers
`http://deployops-traefik:80`. Le formulaire de domaine le rappelle.

### Interface

`GET /api/v1/platform` renvoie le mode d'exposition. En mode tunnel, le
formulaire de domaine masque le certificat, le fournisseur DNS, la
redirection HTTPS et la gestion DNS. La liste affiche « HTTPS par Cloudflare »
et des liens en `https://`.

## Alternatives écartées

- **Créer les routes du tunnel par l'API Cloudflare** : un jeton API aux
  droits plus larges (compte, tunnels), et une seconde source de vérité pour
  les routes. Le wildcard couvre le besoin courant. Possible plus tard, avec
  le fournisseur DNS Cloudflare existant.
- **`cloudflared` directement vers l'API** pour la console : il faudrait
  quand même passer par Traefik pour les applications. Un seul point
  d'entrée garde un seul chemin à tester.
- **HTTPS de bout en bout (certificat d'origine Cloudflare sur Traefik)** :
  le tunnel chiffre déjà le trajet entre Cloudflare et le serveur. Un
  certificat d'origine ajoute une gestion de certificats sans gain de
  confidentialité vis-à-vis de Cloudflare.
- **Garder Let's Encrypt derrière le tunnel** : Cloudflare présente son
  propre certificat aux visiteurs ; ceux obtenus par Traefik ne seraient
  jamais vus.
- **Autres tunnels (Tailscale Funnel, ngrok, VPS relais)** : hors de portée.
  Le mode `direct` couvre un VPS relais qui transmet les ports 80 et 443.

## Conséquences

- **Cloudflare voit le trafic en clair** : il termine TLS. C'est le prix de
  l'absence de port ouvert, à connaître avant de choisir ce mode.
- Le DNS de la zone doit être chez Cloudflare (serveurs de noms modifiés chez
  le registrar). Le certificat Universal SSL gratuit couvre le domaine et
  **un seul niveau** de sous-domaine (`*.exemple.fr`, pas
  `*.preview.exemple.fr`).
- Les ports 80 et 443 de Traefik peuvent rester publiés sur le réseau local,
  ou être limités à `127.0.0.1`. Les en-têtes de transfert y sont ignorés.
- La vérification DNS d'un domaine indique seulement que le nom résout. Les
  adresses de Cloudflare ne sont pas comparées à une valeur attendue.
- Tests :
  - règles des domaines et projection des routes : tests unitaires ;
  - configuration et rendu de Traefik : fichier de référence validé ;
  - `GET /platform` ;
  - formulaire de domaine : Vitest ;
  - `make test-install` : passage en mode tunnel avec un `cloudflared`
    simulé à son adresse fixe. Il vérifie la console en HTTP sans
    redirection, la connexion, l'adresse du visiteur reçue par l'API et le
    refus d'un `X-Forwarded-For` venu d'ailleurs.
  - Le vrai `cloudflared` et un vrai tunnel se valident sur le serveur cible.
