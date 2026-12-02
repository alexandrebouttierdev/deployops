# ADR-008 — Isolation et limites des builds

- **Statut :** Accepté
- **Date :** 2026-12-02
- **Références :** spécification §12, §12.1, §18.3, §25 (Fiabilité et sécurité), §26.6 ;
  [ADR-006](ADR-006-git-connections.md), [ADR-007](ADR-007-applications-environments.md)

## Contexte

Un build exécute le Dockerfile d'un dépôt : c'est du **code non fiable**. Il ne
doit jamais accéder au socket Docker de l'hôte, ni disposer de privilèges hôte,
et doit être limité en CPU, mémoire, durée et disque. La spécification
privilégie BuildKit rootless. Le Worker, lui, doit piloter Docker pour
déployer les projets Compose : ce privilège doit rester séparé de
l'environnement de build.

Essais réalisés sur Docker Engine 29.9 / buildx 0.39 / BuildKit 0.35 :

| Option | Résultat |
|---|---|
| BuildKit intégré au Docker Engine (`docker build`) | Les étapes `RUN` n'ont pas le socket, mais le démon de build **est** le démon Docker de l'hôte (root) ; pas de limite de ressources par build. |
| `docker buildx create --driver docker-container` avec l'image rootless | Conteneur BuildKit lancé en **`--privileged`** malgré l'utilisateur 1000. Écarté. |
| `buildkitd` rootless lancé par DeployOps, joint par buildx (`--driver remote`) | **Non privilégié**, aucune capacité ajoutée, utilisateur 1000, limites mémoire/CPU/PID, aucun montage de l'hôte. L'image est chargée dans Docker (`--load`) et son digest OCI est fourni par `--metadata-file`. Retenu. |

## Décision

### Démon de build dédié

- Conteneur `deployops-buildkitd`, image **épinglée**
  `moby/buildkit:v0.35.0-rootless`, lancé avec :
  - utilisateur non root de l'image (`1000:1000`), **sans** `--privileged`,
    sans `--cap-add` ;
  - `--security-opt seccomp=unconfined --security-opt apparmor=unconfined
    --security-opt systempaths=unconfined`, exigés par BuildKit rootless pour
    créer ses espaces de noms utilisateur ;
  - `--oci-worker-no-process-sandbox` : les étapes `RUN` partagent l'espace
    de PID du démon de build, lui-même non privilégié et isolé de l'hôte ;
  - limites : `--memory` (défaut 4 GiB), `--cpus` (défaut 2),
    `--pids-limit 4096` ; cache borné par le ramasse-miettes BuildKit
    (`keepStorage`, défaut 10 GB) dans un volume dédié ;
  - **aucun** montage du socket Docker ni de répertoire de l'hôte (hors
    certificat d'autorité optionnel en lecture seule, voir ci-dessous) ;
  - écoute TCP sur un réseau Docker interne (`deployops-build`) publié
    uniquement sur `127.0.0.1` pour le Worker installé sur l'hôte.
- Enregistré dans buildx sous le nom `deployops` (`--driver remote`).
  `make builder` crée le tout en développement ; l'installation (phase 6)
  fera de même.
- Pas d'entitlements : DeployOps ne passe jamais `--allow
  network.host,security.insecure`, ni `--ssh`, ni `--secret`. Les secrets
  d'exécution ne sont **jamais** transmis au build (§12.1).

### Sources

- Le Worker clone le dépôt lui-même, au commit exact : `git init`,
  `git fetch --depth 1 origin <sha>`, `git checkout` dans un répertoire
  temporaire `0700` sous `DEPLOYOPS_DATA_DIR/builds`, supprimé à la fin.
- Le token est fourni à git par l'environnement du processus
  (`GIT_CONFIG_COUNT`, en-tête `Authorization`), jamais par les arguments
  (visibles dans `ps`) ni dans l'URL ; les hooks ne sont pas récupérés par un
  clone et ne s'exécutent donc pas.
- Le contexte de build est envoyé à BuildKit par buildx ; le Dockerfile n'est
  jamais exécuté sur l'hôte.

### Image produite

- Nom `deployops/<slug>`, tag `<sha court>-<identifiant court du déploiement>`.
- L'**identifiant d'image** immuable (`docker image inspect`, égal au
  digest OCI du manifeste avec le stockage d'images containerd) est
  enregistré avec le déploiement, et Compose référence l'image par cet
  identifiant (`image: sha256:…`, `--pull never`). Une référence
  `deployops/<slug>@sha256:…` ne fonctionne qu'avec le stockage containerd ;
  l'identifiant fonctionne avec les deux stockages et ne peut pas être
  redirigé vers une autre image comme un tag.

### Limites

| Limite | Défaut | Variable |
|---|---|---|
| Durée d'un build | 20 min | `DEPLOYOPS_BUILD_TIMEOUT` |
| Mémoire / CPU du démon de build | 4 GiB / 2 | paramètres de `make builder` (installation : phase 6) |
| Cache BuildKit | 10 GB | `keepStorage` du démon |
| Taille du dépôt cloné | celle du commit seul (`--depth 1`) | — |

Un dépassement de durée annule le build et fait échouer le déploiement avec
un message explicite.

### Prérequis de l'hôte

BuildKit rootless crée des espaces de noms utilisateur. Ubuntu 23.10 et
suivantes l'interdisent par défaut aux processus non confinés par AppArmor
(`kernel.apparmor_restrict_unprivileged_userns=1`) : le démon de build ne
démarre alors pas. Deux options :

- autoriser les espaces de noms utilisateur
  (`sysctl kernel.apparmor_restrict_unprivileged_userns=0`, rendu persistant
  dans `/etc/sysctl.d/`) ; c'est ce que fait la CI ;
- ou installer un profil AppArmor dédié au démon de build qui autorise
  `userns` (plus restrictif, à fournir avec l'installation en phase 6).

`make builder` affiche les logs du démon et signale ce cas en cas d'échec.

### Proxy TLS d'entreprise

Si l'accès aux registres passe par un proxy qui réécrit TLS, le bundle
d'autorités peut être monté en lecture seule dans le démon de build
(`BUILDKIT_CA_FILE` de `make builder`).

## Conséquences

- Le Worker a besoin du CLI `docker` avec les plugins `buildx` et `compose`,
  et de `git`. Il garde l'accès au socket Docker pour déployer : ce privilège
  reste celui du contrôleur, jamais celui du build (§12.1).
- Le contexte de build transite par le réseau local vers le démon de build :
  il ne quitte pas le serveur.
- Un build peut encore consommer le réseau sortant (téléchargement de
  dépendances) ; filtrer le réseau des builds est une évolution possible.
- Avec `--oci-worker-no-process-sandbox`, les étapes `RUN` de builds
  simultanés partagent l'espace de PID du démon et pourraient s'observer.
  Le Worker **sérialise donc les builds** (un seul à la fois,
  `DEPLOYOPS_BUILD_CONCURRENCY=1` par défaut) ; les déploiements qui
  n'ont pas besoin de build (redéploiement) ne sont pas concernés.
