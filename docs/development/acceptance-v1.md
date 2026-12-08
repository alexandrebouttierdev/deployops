# Critères d'acceptation V1 — état des preuves

> Référence : spécification §25. Mis à jour le 2026-12-03.
> Les jobs cités sont ceux de `.github/workflows/ci.yml` ; tous tournent à
> chaque push.

Légende :

- **✔** vérifié automatiquement, en CI, contre de vrais composants ;
- **◐** vérifié automatiquement, mais contre un double d'un service externe
  (GitHub, Cloudflare) ou une autorité de test (Pebble) ;
- **✗** pas encore vérifié.

Les critères ◐ et ✗ sont couverts par la [validation sur VM](#validation-sur-vm)
à faire avant la release.

## Gestion et Git

| Critère | Preuve | État |
|---|---|---|
| Un administrateur peut se connecter | `usecase/auth` ; `httpapi/auth_test.go` ; Playwright `auth.e2e.ts` ; `make test-install` (connexion via Traefik) | ✔ |
| Les rôles Administrator, Developer et Viewer sont appliqués | politique `domain/authz` vérifiée dans chaque cas d'usage et testée ; Playwright `users.e2e.ts` (compte Viewer invité : écrans et API refusés) ; [ADR-015](../decisions/ADR-015-user-management.md) | ✔ |
| Un utilisateur autorisé peut connecter GitHub ou GitLab | `usecase/gitconn`, `infrastructure/gitprovider` (réponses types des deux API, servies par un double HTTP) ; Playwright `parcours.e2e.ts` contre un faux GitHub HTTPS | ◐ |
| DeployOps peut sélectionner un dépôt et une branche | Playwright `parcours.e2e.ts` (dépôt et branche choisis dans les listes du fournisseur) | ◐ |
| Un webhook valide déclenche un pipeline sans build dans le handler | `usecase/webhooks` (`TestAcceptedPushIsRecordedThenQueued` : enregistrement puis mise en file), `httpapi/webhooks_test.go`, `postgres/webhooks_integration_test.go` ; [ADR-003](../decisions/ADR-003-background-jobs.md) | ✔ |

## Build et déploiement

| Critère | Preuve | État |
|---|---|---|
| Un dépôt contenant un Dockerfile peut être construit | `internal/e2e` (`TestPipelineEndToEnd`, job « Pipeline ») avec BuildKit rootless | ✔ |
| L'image est référencée et son digest enregistré | même test : `sha256:` persisté, image présente, Compose référencé par digest | ✔ |
| Un projet Compose peut être déployé | même test : conteneur démarré, contrôle de santé, variable secrète reçue | ✔ |
| Logs et étapes du pipeline consultables | `usecase/pipeline` (`TestLogLimits`…), `httpapi/deployments_test.go`, interface (Vitest) | ✔ |
| Un échec est persisté et compréhensible | `TestPipelineEndToEnd` étape 4 (Dockerfile cassé, version en service intacte) ; `TestBuildFailure`, `TestCrashingContainer`, `TestHealthCheckFailureKeepsContainerLogs` | ✔ |
| Une version précédente peut être redéployée | `TestPipelineEndToEnd` étape 3 (par digest, sans build) ; `TestRedeploy` | ✔ |

## Domaines et HTTPS

| Critère | Preuve | État |
|---|---|---|
| Domaine associé à un service et à un port interne | `usecase/domains`, `postgres/domains_integration_test.go`, `httpapi/domains_test.go` | ✔ |
| Plusieurs domaines par application | `TestPrimarySwitchAndDelete`, `TestTraefikServesGeneratedConfiguration` (domaine principal et secondaire redirigé) | ✔ |
| L'état DNS peut être vérifié | `TestCheckDNSAndEnqueueFailures` (résolveur doublé) | ◐ |
| Traefik reçoit une configuration dynamique valide | `infrastructure/traefik` (validation, écriture atomique, retour arrière) ; `TestTraefikServesGeneratedConfiguration` avec un vrai Traefik (job « Pipeline ») | ✔ |
| HTTP redirigé vers HTTPS | `TestTraefikServesGeneratedConfiguration` ; `make test-install` (console) | ✔ |
| Certificat Let's Encrypt obtenu et renouvelé | `TestObtainWithPebble` (HTTP-01 contre Pebble, l'autorité de test de Let's Encrypt, job « Certificats ACME ») ; renouvellement : `TestRenewDueAndChallengeAnswers` (doubles) | ◐ |
| Certificat wildcard via DNS-01 Cloudflare | `TestObtainWithPebble` (DNS-01 wildcard, TXT servi par `pebble-challtestsrv`) ; `infrastructure/cloudflare` (API doublée) | ◐ |

## DevSecOps

| Critère | Preuve | État |
|---|---|---|
| Scanners exécutés, résultats persistés | `scanner/runner_integration_test.go` (vrais outils, job « Pipeline ») ; `postgres/security_integration_test.go` | ✔ |
| Une SBOM peut être générée | `TestSecurityGatePassesAndKeepsSBOM` ; Syft réel dans le runner | ✔ |
| Le Security Gate laisse passer ou bloque | `TestPipelineEndToEnd` étape 5 (secret commité : bloqué, image non déployée) ; `TestSecurityGateWarningAndInformMode` | ✔ |
| Raison exploitable sans secret divulgué | `TestPipelineEndToEnd` étape 5 (`config/prod.env:1`, valeur absente) ; `TestSecurityGateBlocksWithoutLeakingSecrets` | ✔ |

## Fiabilité et sécurité

| Critère | Preuve | État |
|---|---|---|
| Tâches idempotentes, reprises sans incohérence | `TestRunIsIdempotent`, `TestFromDeliveryIsIdempotent`, `TestOrphanedActiveDeploymentIsMarkedInterrupted`, `TestWorkerShutdownFailsDeployment`, `TestReconcile` | ✔ |
| PostgreSQL source de vérité | Redis ne porte que des identifiants ; état relu en base, réconciliation au démarrage ([ADR-003](../decisions/ADR-003-background-jobs.md), [ADR-009](../decisions/ADR-009-deployment-pipeline.md)) | ✔ |
| Secrets chiffrés au repos, masqués dans l'interface et les logs | `postgres/secrets_integration_test.go` (texte chiffré en base) ; `usecase/envvars` ; `TestPipelineEndToEnd` (ni Compose ni logs) ; `make test-install` (clé absente des sauvegardes) | ✔ |
| Builds non fiables sans socket Docker | `TestBuildDeployAndCleanUp` : un build sonde le socket et ne le voit pas | ✔ |
| API Docker et dashboard Traefik non exposés | dashboard désactivé, API Traefik sur un entrypoint privé, socket réservé au Worker ([revue de sécurité](../security/security-review.md) §18.3, §18.4) | ✔ |
| Tests backend, frontend et d'intégration passent | jobs « Backend », « Frontend », « Parcours navigateur », « Pipeline », « Certificats ACME » | ✔ |

## Installation

| Critère | Preuve | État |
|---|---|---|
| Installation Docker Compose documentée et testée | [docker-compose.md](../installation/docker-compose.md) ; `make test-install` (job « Livraison ») : installation, console HTTPS, connexion | ✔ (VM vierge avec vrai domaine : ✗) |
| Installation native systemd documentée et testée | [native.md](../installation/native.md) ; `make test-native` (job « Installation native (systemd) ») : guide déroulé sous systemd sur une VM Ubuntu jetable, console via Traefik, git/build/Compose sous le durcissement du Worker | ✔ (redémarrage complet d'un serveur : ✗) |
| Exposition sans port ouvert (Cloudflare Tunnel, [ADR-016](../decisions/ADR-016-cloudflare-tunnel.md)) | domaines sans certificat, routes HTTP sans redirection, console HTTP (tests unitaires) ; `make test-install` : bascule en mode tunnel, `cloudflared` simulé à son adresse (console, connexion, adresse du visiteur, `X-Forwarded-For` étranger ignoré) | ◐ (vrai tunnel : ✗) |
| Mise à jour et restauration dans les deux modes | Compose : `make test-install` (sauvegarde, perte, restauration, mauvaise clé refusée, mise à jour) ; natif : `make test-native` (sauvegarde, perte, restauration, mise à jour) | ✔ |

## Validation sur VM

Ce qui reste demande une VM vierge (Debian 13 ou Ubuntu 24.04, 2 vCPU,
4 Go), un nom de domaine dont le DNS est chez Cloudflare, un compte GitHub
(ou GitLab) et un dépôt de test avec un Dockerfile. À faire deux fois :
une VM en Docker Compose, une VM en natif.

1. Installer selon le guide, sans écart ; noter toute étape ambiguë.
2. `create-admin`, connexion à `https://<console>` : certificat Let's
   Encrypt **de production** pour la console.
3. Inviter un Developer et un Viewer ; vérifier leurs droits.
4. Connecter GitHub avec un vrai token ; créer l'application depuis le
   dépôt de test.
5. Ajouter un domaine `app.<domaine>` (HTTP-01) et un wildcard
   `*.preview.<domaine>` (DNS-01 Cloudflare) ; vérifier l'état DNS et les
   deux certificats.
6. Pousser un commit : le webhook déclenche le déploiement ; l'application
   répond en HTTPS, HTTP redirige.
7. Pousser un secret : déploiement bloqué avec une raison lisible.
8. Redéployer la version précédente.
9. Sauvegarder, mettre à jour (procédure du guide), restaurer.
10. Natif seulement : redémarrer la VM ; tous les services repartent.

**Homelab (Cloudflare Tunnel)**, sur la machine cible, en suivant
[homelab-cloudflare-tunnel.md](../installation/homelab-cloudflare-tunnel.md) :
zone active chez Cloudflare, `cloudflared` connecté, console en HTTPS par
Cloudflare, une application publiée par le tunnel (route dédiée puis
wildcard), webhook GitHub reçu par le tunnel, adresse du visiteur dans le
journal d'audit, redémarrage de la machine (tunnel reconnecté seul). Les
étapes Let's Encrypt (2, 5) ne s'appliquent pas à ce mode.

Les certificats de production ne peuvent pas être renouvelés à la demande ;
le renouvellement réel se constate à J-30 de l'expiration (tâche
périodique), ou se force sur une VM de test en augmentant `DEPLOYOPS_ACME_RENEW_BEFORE`
(par exemple `2200h`, plus que les 90 jours de validité) puis en redémarrant le Worker.

## Bilan

Tous les critères sont implémentés. Les deux modes d'installation sont déroulés
sous systemd ou Docker Compose sur une VM jetable, en CI. Les
critères ◐ dépendent de services externes (GitHub, Cloudflare, Let's Encrypt
de production) et sont testés contre des doubles fidèles ou l'autorité de
test de Let's Encrypt : la [validation sur VM](#validation-sur-vm), avec un
vrai domaine, les confirme avant la première release stable.

## Publication de la release

Une fois la validation sur VM terminée, vérifiez que la CI est verte sur le
commit candidat dans `main`. Publiez la release avec un tag `v…` pointant
sur ce même commit. Le workflow Pages publie le site et les scripts de ce
tag après avoir vérifié l'archive GitHub. Si l'environnement GitHub Pages
restreint les déploiements, autorisez les tags de release dans ses réglages.
Sur une VM jetable, exécutez ensuite la commande d'installation publique
et vérifiez le commit annoncé par l'installateur et l'accès à la console.
