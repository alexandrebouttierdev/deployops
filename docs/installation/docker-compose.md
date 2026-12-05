# Installation Docker Compose

> [!TIP]
> `curl -fsSL https://alexandrebouttierdev.github.io/deployops/install.sh | sudo bash` fait tout ce qui suit
> ([installation en une commande](README.md#installation-en-une-commande)).
> Ce guide détaille l'installation manuelle.

Tout DeployOps tourne dans le projet Compose `deployops`
([deploy/compose/compose.yaml](../../deploy/compose/compose.yaml)). Les
prérequis sont dans [README.md](README.md). Ce guide décrit l'exposition
directe (ports 80 et 443, Let's Encrypt). Réseau local uniquement, sans
certificat ni Cloudflare : [lan.md](lan.md). À domicile avec accès Internet,
sans port ouvert : [homelab-cloudflare-tunnel.md](homelab-cloudflare-tunnel.md).

## 1. Image

Depuis une copie du dépôt (à la version voulue) :

```sh
git clone https://github.com/<organisation>/deployops.git && cd deployops
git checkout <version>
make image                 # → deployops:local
```

Pour une image construite ailleurs, indiquez-la dans `DEPLOYOPS_IMAGE`.

## 2. Répertoire d'installation

```sh
sudo install -d -m 0750 /opt/deployops
sudo cp deploy/compose/{compose.yaml,traefik.yaml,env.example,setup.sh} deploy/backup.sh /opt/deployops/
cd /opt/deployops
sudo ./setup.sh
```

`setup.sh` crée `.env` (0600), génère les mots de passe PostgreSQL et Redis
et la clé de chiffrement, renseigne `DOCKER_GID` et crée
`/var/lib/deployops` (propriétaire UID 10001). Il ne remplace jamais une
valeur existante et peut être relancé.

Complétez `.env` :

| Variable | Valeur |
|---|---|
| `DEPLOYOPS_PUBLIC_URL` | URL de la console, `https://deploy.example.com` |
| `DEPLOYOPS_PUBLIC_IPV4` / `_IPV6` | adresses publiques du serveur (vérification DNS des domaines) |
| `DEPLOYOPS_ACME_EMAIL` | contact Let's Encrypt (facultatif) |
| `DEPLOYOPS_SMTP_*` | serveur d'envoi des notifications e-mail (facultatif) |

Toute autre variable `DEPLOYOPS_*` de [.env.example](../../.env.example) peut
y être ajoutée. **Copiez maintenant `DEPLOYOPS_ENCRYPTION_KEY` hors du
serveur** ([backup.md](backup.md)).

## 3. Démarrage et administrateur

```sh
sudo docker compose up -d --wait
sudo docker compose run --rm --no-deps api deployops-api create-admin --email vous@example.com
```

Le mot de passe est demandé deux fois (12 caractères au moins). Ouvrez
ensuite `https://deploy.example.com`. Les comptes de vos collègues
(Developer, Viewer) se créent ensuite dans la console, page
**Utilisateurs** : chacun reçoit un lien d'activation à usage unique.

`up` exécute d'abord le service `migrate` ; l'API et le Worker ne démarrent
qu'après son succès.

## Mise à jour

```sh
cd ~/deployops && git fetch && git checkout <nouvelle-version> && make image
cd /opt/deployops
sudo ./backup.sh backup                       # toujours avant une mise à jour
sudo cp ~/deployops/deploy/compose/{compose.yaml,traefik.yaml,setup.sh} ~/deployops/deploy/backup.sh .
sudo ./setup.sh                               # nouvelles variables, répertoires
sudo docker compose up -d --wait              # migrations puis redémarrage
```

Les déploiements en cours sont interrompus proprement et marqués comme tels
(ADR-009) ; relancez-les depuis la console. Pour revenir en arrière :
reconstruisez l'image précédente et restaurez la sauvegarde faite avant la
mise à jour (les migrations ne sont pas annulées automatiquement).

## Désinstallation

`curl -fsSL https://alexandrebouttierdev.github.io/deployops/uninstall.sh | sudo bash` fait ce qui suit
(`--purge` pour tout supprimer, voir
[désinstallation](README.md#désinstallation)). À la main :

```sh
cd /opt/deployops
sudo ./backup.sh backup /root                 # dernière sauvegarde
sudo docker compose down                      # arrête tout, garde les données
```

Les applications déployées sont des projets Compose `dop-*` séparés, qui
continuent de tourner sans Traefik. Pour tout supprimer :

```sh
for p in $(sudo docker compose ls -aq --filter name=dop-); do sudo docker compose -p "$p" down; done
sudo docker compose down --volumes            # base, Redis, cache de build
sudo rm -r /var/lib/deployops /opt/deployops
```

## Diagnostic

| Symptôme | Vérification |
|---|---|
| un service ne démarre pas | `sudo docker compose ps -a`, puis `sudo docker compose logs <service>` |
| `migrate` en échec | `logs migrate` : base injoignable, ou mot de passe changé après la création du volume |
| Worker « unhealthy » | `logs worker` ; `sudo docker compose exec worker docker buildx ls` doit montrer `deployops` en `running` |
| `buildkitd` redémarre en boucle | espaces de noms utilisateur interdits : voir les prérequis |
| `chmod … operation not permitted` (Worker) | répertoire de données créé par Docker en root : `sudo ./setup.sh` |
| la console renvoie le certificat « TRAEFIK DEFAULT CERT » | DNS de la console, port 443 joignable depuis Internet, `logs traefik` (`console.acme`) |
| 404 sur la console | `DEPLOYOPS_TRAEFIK_CONSOLE_ROUTE=true` et `DEPLOYOPS_PUBLIC_URL` en `https://` ; fichier `/var/lib/deployops/traefik/dynamic/deployops.yaml` |
| état des migrations | `sudo docker compose run --rm migrate deployops-api migrate status` |
| clé et secrets cohérents | `sudo docker compose run --rm migrate deployops-api verify-secrets` |

L'API reste joignable en local sur `http://127.0.0.1:8080` (tunnel SSH :
`ssh -L 8080:127.0.0.1:8080 serveur`), sans passer par Traefik.

## Ce qui a été testé

`make test-install` (exécuté en CI) installe ce Compose de bout en bout avec
l'image construite : `setup.sh`, démarrage, console via Traefik (HTTPS,
redirection, en-têtes), création de l'administrateur, connexion, refus d'un
`X-Forwarded-For` client, sauvegarde, perte simulée, restauration, refus d'une
restauration avec une mauvaise clé, mise à jour, puis passage en mode
Cloudflare Tunnel avec un `cloudflared` simulé
([homelab-cloudflare-tunnel.md](homelab-cloudflare-tunnel.md#ce-qui-a-été-testé)).
Il n'a pas encore été exécuté sur une VM
vierge avec un vrai nom de domaine et un vrai certificat Let's Encrypt.
