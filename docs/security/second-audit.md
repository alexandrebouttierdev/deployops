# Second audit de sécurité

- **Date :** 2026-12-06
- **Nature :** contre-audit indépendant de la [revue de sécurité](security-review.md)
  du 2026-12-02 : vérifier ses conclusions et chercher ce qu'elle n'a pas vu.
- **Périmètre :** API (Gin), Worker et pipeline (Git, BuildKit, scanners,
  Compose), webhooks, Traefik, gestion des comptes, installateur
  (`install.sh`, `setup.sh`, unités systemd), CI GitHub Actions, console React.
- **Méthode :** lecture du code et de la configuration de livraison, avec un
  attaquant de référence pour chaque rôle : visiteur anonyme, personne qui
  pousse sur un dépôt suivi, Viewer, Developer.
- **Limites :** aucun démon Docker dans l'environnement de l'audit. Les
  constats sur BuildKit (1 et 2) reposent sur le comportement documenté de
  buildx et BuildKit et restent **à confirmer** par le test indiqué.
  `govulncheck` n'a pas pu être relancé ; la CI l'exécute. `pnpm audit`
  (dépendances de production et de développement) : aucune vulnérabilité
  connue.

## Synthèse

| # | Constat | Gravité | Qui peut l'exploiter |
|---|---|---|---|
| 1 | Lecture de fichiers du Worker via un lien symbolique dans le chemin du Dockerfile | **Élevée** (à confirmer) | Developer, ou personne qui pousse si l'application utilise un sous-répertoire |
| 2 | Démon BuildKit partagé : pas de bac à sable PID, API gRPC sans authentification | **Élevée** (à confirmer) | Toute personne qui pousse sur un dépôt suivi |
| 3 | Webhooks rejouables, commit du payload jamais vérifié | Moyenne | Détenteur d'une livraison signée (GitHub) ou du jeton (GitLab) |
| 4 | Le Security Gate est modifiable par le rôle Developer | Moyenne | Developer |
| 5 | Security Gate passant par défaut quand un scanner échoue | Moyenne | Personne qui pousse (dépôt conçu pour faire échouer un scanner) |
| 6 | Les applications déployées lisent l'API de Traefik | Faible | Application déployée |
| 7 | Developer : lecture de tous les dépôts visibles par le jeton Git | Faible | Developer |
| 8 | Remarques mineures (liens, mot de passe en argument, moindre privilège) | Info | — |

Les fondations tiennent : sessions (jeton 256 bits haché, `__Host-`,
révocation, rôle relu à chaque requête), CSRF (`CrossOriginProtection` +
JSON obligatoire), Compose généré sans montage ni privilège, scanners
confinés (`--read-only`, `--cap-drop ALL`, réseau coupé quand possible),
Traefik généré et validé, chiffrement AES-GCM lié au contexte, environnement
des outils filtré (`cmdexec`), CI aux actions épinglées par SHA sans
`pull_request_target`.

---

## 1. Lecture de fichiers du Worker via un lien symbolique — Élevée (à confirmer)

**Où :** `internal/usecase/pipeline/run.go:231`,
`internal/infrastructure/docker/docker.go:98`,
`internal/domain/application/application.go:171`.

`CleanRelativePath` refuse `..` et les chemins absolus, mais pas les **liens
symboliques** du dépôt. Git les recrée tels quels au checkout. Le Worker
vérifie le Dockerfile avec `os.Stat`, qui suit les liens, puis passe
`--file <checkout>/<build_context>/<dockerfile_path>` à buildx.

Scénario : le dépôt contient `cfg -> /var/lib/deployops/traefik/certs` (ou
`/etc`, `/proc/1`) et l'application a `dockerfile_path: cfg/<id>.key`. buildx
envoie le répertoire du Dockerfile comme source locale et fsutil résout le
lien de cette racine. BuildKit lit donc un **fichier de l'hôte du Worker**
comme Dockerfile. L'analyse échoue, et buildx affiche l'erreur avec un extrait
de quelques lignes du fichier dans les logs de déploiement, lisibles dès le
rôle Viewer.

Fichiers exposés, selon ce que l'UID du Worker peut lire :

- clés privées TLS des domaines (`traefik/certs/*.key`, en 0600 mais lisibles
  par l'UID 10001) : une clé EC P-256 tient en 5 lignes, soit à peu près la
  taille de l'extrait ;
- `/proc/1/environ` du conteneur Worker (mode Compose), qui contient
  `DEPLOYOPS_ENCRYPTION_KEY` et `DEPLOYOPS_DATABASE_URL` sur une seule
  « ligne ». Ces valeurs ne sont pas masquées dans les logs.

Une personne qui pousse sans compte DeployOps peut aussi l'exploiter si
l'application utilise déjà un sous-répertoire (`services/api`) : il lui suffit
de remplacer ce répertoire par un lien. Elle n'a cependant pas accès aux logs.

Le même défaut vaut pour `build_context` : un contexte qui est un lien vers un
répertoire de l'hôte en ferait le contexte de build. Je n'ai pas trouvé de
moyen de fournir un Dockerfile à cet emplacement, mais rien ne l'interdit.

**Test de confirmation :** dépôt de test avec `etc -> /etc`, application avec
`dockerfile_path: etc/passwd`, puis lire les logs de l'étape build.

**Correction :** après le checkout, refuser tout lien symbolique sur le chemin
(`build_context` et `dockerfile_path`, composant par composant avec
`os.Lstat`), ou exiger que `filepath.EvalSymlinks` reste sous le répertoire de
travail. Ajouter le cas aux tests du pipeline. Le correctif est peu coûteux et
utile même si l'extrait d'erreur se révèle plus court que prévu.

## 2. Démon BuildKit partagé entre applications — Élevée (à confirmer)

**Où :** `deploy/compose/compose.yaml:64-65`,
`deploy/systemd/deployops-buildkitd.service:17`, `scripts/dev/builder.sh`,
ADR-008.

Deux réglages s'additionnent :

1. `--oci-worker-no-process-sandbox` : les étapes `RUN` partagent l'espace de
   PID du démon. Selon la documentation de BuildKit rootless, elles peuvent
   alors tuer, et avec `seccomp=unconfined` tracer (`ptrace`), n'importe quel
   processus du conteneur BuildKit, y compris `buildkitd`. Un processus
   détaché peut aussi survivre à l'étape, puisqu'aucun espace de noms PID n'est
   détruit en fin d'étape.
2. `--addr tcp://0.0.0.0:1234` **sans TLS** : en rootless, les étapes `RUN`
   partagent par défaut le réseau du démon. L'API de contrôle de BuildKit est
   donc probablement joignable depuis un build, sur `127.0.0.1:1234`.

Conséquence : un build malveillant (commit compromis, dépendance piégée) peut
rester dans le démon et **lire ou modifier les builds suivants des autres
applications** : code source privé, images produites (porte dérobée dans une
image de production), cache. La sérialisation des builds
(`BUILD_CONCURRENCY=1`), retenue par l'ADR-008, n'empêche pas cette
persistance. L'hôte reste protégé (rootless, sans socket Docker), d'où la
gravité élevée et non critique.

Or `--security-opt systempaths=unconfined` est déjà accordé. D'après la même
documentation, c'est précisément ce qui permet de faire tourner BuildKit
rootless **avec** le bac à sable de processus.

**Test de confirmation :** un Dockerfile avec `RUN ps aux; (nc -z 127.0.0.1
1234 && echo API joignable) || true`.

**Correction :**

- retirer `--oci-worker-no-process-sandbox` des trois lanceurs (Compose,
  systemd, `builder.sh`) et vérifier que les builds passent ;
- protéger l'API du démon : mTLS (`--tlscacert`, `--tlscert`, `--tlskey`
  côté démon, `buildx create` avec les certificats client), ou un socket Unix
  partagé par volume avec le Worker ;
- mettre à jour l'ADR-008 (la section « Conséquences » sous-estime le
  risque).

## 3. Webhooks rejouables, commit non vérifié — Moyenne

**Où :** `internal/domain/webhook/webhook.go:104,124,163`,
`internal/usecase/pipeline/triggers.go:137`.

- **GitHub :** la signature HMAC couvre le corps seulement. L'en-tête
  `X-GitHub-Delivery`, qui sert à la déduplication, n'est pas signé. Rejouer
  une livraison capturée avec un nouvel identifiant crée une nouvelle
  livraison acceptée et redéploie l'ancien commit : un **retour forcé à une
  version vulnérable**, sans compte DeployOps. Les corps et signatures sont
  visibles dans « Recent deliveries » par les administrateurs du dépôt
  GitHub, qui ne sont pas forcément des utilisateurs de DeployOps.
- **GitLab :** le jeton est statique et envoyé en clair à chaque livraison.
  Son détenteur peut forger un push avec n'importe quel `after`, et
  `git fetch origin <sha>` récupère tout commit joignable, y compris une
  branche non relue. Cela contourne la protection de branche.

Dans les deux cas, le SHA du payload est déployé tel quel. Le déclenchement
manuel, lui, résout la tête de branche via l'API du fournisseur.

**Correction :** dans `FromDelivery`, ou au début de `Run` pour un
déclenchement webhook, relire la tête de la branche avec
`client.GetCommit(repo, branch)` et ignorer la livraison si le SHA diffère
(statut « obsolète »). En complément, dédupliquer aussi sur le SHA-256 du
corps signé.

## 4. Security Gate modifiable par le rôle Developer — Moyenne

**Où :** `internal/usecase/scans/scans.go:90-91`.

`UpdatePolicy` n'exige que `applications:write`, accordé au rôle Developer.
Un Developer peut passer le Gate en mode `inform`, retirer des scanners ou
désactiver `block_on_secrets`, puis déployer. La modification est tracée dans
le journal d'audit, mais le Gate ne contrôle donc pas les Developers : il ne
protège que des erreurs involontaires. La documentation le présente pourtant
comme un contrôle de sécurité.

**Correction :** réserver la modification de la politique à
`settings:manage` (Administrator), ou n'autoriser le Developer qu'à la
**durcir**. Le préciser dans l'ADR-012 et l'ADR-015.

## 5. Gate passant par défaut quand un scanner échoue — Moyenne

**Où :** `internal/domain/security/security.go:223-229` et `:328`.

La politique par défaut n'a aucun scanner requis (`RequiredScanners` vide).
Un scanner en échec n'est alors qu'un **avertissement**, et le déploiement
continue. Les causes possibles : base de vulnérabilités injoignable (risque
résiduel n° 4 de la première revue), délai de 5 minutes dépassé, `tmpfs` de
2 GiB saturé par un dépôt construit pour ça. En particulier, si Gitleaks
échoue, `block_on_secrets` ne bloque plus rien.

**Correction :** rendre au moins Gitleaks requis par défaut, ainsi que Trivy
et Grype quand un miroir est configuré, ou faire échouer le Gate quand le
scanner d'une règle active n'a pas abouti. Afficher clairement « Gate non
évalué » dans l'interface.

## 6. Les applications déployées lisent l'API de Traefik — Faible

**Où :** `deploy/compose/traefik.yaml:24`, `deploy/traefik/traefik.yaml:16`,
`internal/wiring/routing.go:182`.

Le point d'entrée privé `traefik` écoute sur `:8082`, sur toutes les
interfaces du conteneur. Or Traefik est rattaché au réseau de **chaque**
application. Toute application peut donc lire `http://deployops-traefik:8082/api/…`,
c'est-à-dire la topologie complète : noms d'hôte, routeurs et services de
toutes les applications. Aucun secret n'y figure, puisque les certificats sont
référencés par chemin.

**Correction :** lier ce point d'entrée à l'adresse fixe de Traefik sur le
réseau `edge` (`address: "172.31.250.10:8082"`). La publication
`127.0.0.1:8082` du mode natif et l'accès du Worker par `edge` continuent de
fonctionner.

## 7. Developer : lecture de tous les dépôts du jeton Git — Faible

Un Developer (`git_connections:read`) peut créer une application sur
n'importe quel dépôt visible par le jeton d'une connexion, puis le construire.
Il obtient ainsi l'accès en lecture à des dépôts privés auxquels il n'a pas
accès chez le fournisseur. C'est cohérent avec le modèle de rôles, mais ce
n'est pas écrit. **Recommandation :** le documenter dans l'ADR-015, et
rappeler dans l'interface de création de connexion qu'il faut un jeton limité
aux dépôts à déployer.

## 8. Remarques mineures — Info

- **Liens externes non filtrés :** `web/src/features/security/DeploymentSecurity.tsx:168`
  (`f.reference`) et `ApplicationDetailPage.tsx` (`web_url`). La CSP
  (`script-src 'self'`) neutralise `javascript:`, mais un filtre `https:` côté
  API ou interface coûte peu.
- **Exclusions Hadolint :** les commentaires `# hadolint ignore=…` du
  Dockerfile analysé sont honorés, comme `nosemgrep`. À ajouter au risque
  résiduel n° 5 de la première revue.
- **Mot de passe PostgreSQL en argument :** `install.sh:568,570`. Le mot de
  passe figure dans les arguments de `psql`, donc brièvement dans `ps`. Le
  passer sur l'entrée standard (`psql -f -`).
- **Moindre privilège (Compose) :**
  - l'API monte tout `DEPLOYOPS_DATA_DIR` en lecture, clés privées TLS et
    `traefik-acme` compris, avec le même UID 10001 ; monter seulement
    `reports/` suffirait ;
  - `env_file: .env` transmet `CLOUDFLARE_TUNNEL_TOKEN` et
    `POSTGRES_PASSWORD` à l'API et au Worker, qui n'en ont pas besoin.
- **`.gitleaks.toml` du dépôt :** `regexTarget = "line"` exclut toute la ligne
  qui contient un tag d'image, donc aussi un vrai secret qui s'y trouverait.
  `regexTarget = "match"` suffit.

## Conclusions de la première revue : vérification

| Point de la revue du 2026-12-02 | Verdict |
|---|---|
| Gitleaks ne peut plus être désactivé par le dépôt | ✔ confirmé (configuration imposée, `--ignore-gitleaks-allow`, `.gitleaksignore` retiré) |
| En-têtes de sécurité, CORS, CSRF | ✔ confirmé |
| Contrôle d'accès dans chaque cas d'usage | ✔ confirmé ; la politique elle-même est discutée en 4 et 7 |
| Comptes, liens de mot de passe, sessions | ✔ confirmé (désactivation et rôle effectifs à la requête suivante) |
| Signatures webhook | ⚠ correctes, mais rejouables (3) |
| Builds non fiables sans socket, séparation build / déploiement | ⚠ l'hôte est protégé, mais pas les applications entre elles (2) ; chemins du dépôt non confinés (1) |
| Traefik : API privée, configuration générée | ⚠ API lisible par les applications (6) |
| En-têtes `X-Forwarded-*` de confiance | ✔ confirmé (Traefik et cloudflared seuls proxys, adresses fixes) |
| Rotation de clé complète | non revérifié en détail ; couvert par un test d'intégration |
| `govulncheck` | non relancé dans cet audit (exécuté par la CI) |
| `pnpm audit` | ✔ aucune vulnérabilité connue (2026-12-06) |

## Ordre de traitement proposé

1. Constat 1 : confinement des chemins après checkout (petit correctif, avec
   test).
2. Constat 2 : retrait de `--oci-worker-no-process-sandbox` et protection de
   l'API BuildKit, puis test réel (`make test-docker`).
3. Constat 3 : vérification de la tête de branche dans `FromDelivery`.
4. Constats 4 et 5 : décision produit sur qui gouverne le Security Gate, puis
   valeurs par défaut fermées.
5. Constats 6 à 8 au fil de l'eau.
