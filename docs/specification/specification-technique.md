# DeployOps --- Spécification technique

**Version :** 1.1\
**Statut :** Base de référence pour la V1\
**Type de déploiement :** Self-hosted uniquement\
**Langue :** Français

------------------------------------------------------------------------

## 1. Objectif du document

Ce document définit l'architecture technique, les composants, les
contrats et les exigences de la première version de **DeployOps**.

DeployOps est une plateforme self-hosted de déploiement applicatif
inspirée de Coolify. Elle automatise la construction, la vérification de
sécurité et le déploiement d'applications depuis GitHub ou GitLab vers
un serveur Docker Compose. Elle fournit également la gestion des
domaines, du reverse proxy Traefik et des certificats HTTPS.

La sécurité DevSecOps est intégrée au cycle de livraison : analyse du
code et des secrets, analyse des dépendances et des images, génération
de rapports et application de règles de blocage configurables.

Ce document sert de référence pour la conception, le développement, les
tests et la livraison de la V1.

## 2. Décisions techniques validées

  Domaine                  Choix
  ------------------------ ---------------------------------------------
  Hébergement              Self-hosted uniquement
  Serveurs gérés           Un seul serveur dans la V1
  Backend                  Go
  Framework HTTP           Gin
  Frontend                 React + TypeScript
  Base de données          PostgreSQL
  Accès PostgreSQL         pgx + sqlc
  Migrations               Outil de migration SQL versionné
  File de tâches           Redis
  Exécution des tâches     Asynq
  Conteneurs               Docker Engine
  Déploiement applicatif   Docker Compose
  Reverse proxy            Traefik
  DNS                      API Cloudflare
  Certificats              Let's Encrypt
  Fournisseurs Git         GitHub et GitLab
  Installation             Docker Compose ou installation native Linux
  Architecture             Modulaire, inspirée de Clean Architecture
  API                      REST versionnée `/api/v1`

Les versions exactes des dépendances devront être fixées dans les
fichiers de dépendances et mises à jour de façon contrôlée. Les images
de production devront être épinglées par version, et autant que possible
par digest.

## 3. Périmètre fonctionnel

### 3.1 Inclus dans la V1

-   Authentification et gestion des utilisateurs.
-   Connexion de comptes GitHub et GitLab.
-   Gestion des dépôts et des branches.
-   Création et configuration d'applications.
-   Déclenchement manuel ou automatique des déploiements.
-   Construction d'images Docker.
-   Déploiement avec Docker Compose.
-   Gestion des variables d'environnement et secrets applicatifs.
-   Historique des déploiements et des étapes de pipeline.
-   Consultation des logs de build et de déploiement.
-   Gestion de plusieurs domaines par application ou service.
-   Configuration dynamique de Traefik.
-   Vérification DNS et émission/renouvellement TLS.
-   Redirection HTTP vers HTTPS.
-   Certificats Let's Encrypt HTTP-01 et DNS-01, dont wildcard via
    Cloudflare.
-   Scans DevSecOps et rapports de sécurité.
-   Security Gate configurable.
-   Notifications Gotify, Telegram, email et webhooks.
-   Installation par Docker Compose ou installation native Linux.
-   Un seul serveur cible dans la V1.

### 3.2 Hors périmètre V1

-   Kubernetes et orchestrateurs autres que Docker Compose.
-   Gestion d'une flotte de serveurs ou multi-nœuds.
-   Offre SaaS ou hébergement mutualisé multi-clients.
-   Haute disponibilité et cluster DeployOps.
-   Déploiements multi-régions.
-   Marketplace de templates avancée.
-   Supervision complète des machines et des ressources : ce rôle reste
    distinct de DeployOps.
-   Promesse de rollback automatique des migrations de bases de données.

## 4. Architecture globale

### 4.1 Vue d'ensemble

DeployOps est composé de plusieurs éléments :

1.  **Frontend React** : interface d'administration.
2.  **API Go/Gin** : authentification, configuration, gestion des
    ressources et consultation des opérations.
3.  **Worker Go** : exécution asynchrone des builds, scans, déploiements
    et opérations planifiées.
4.  **PostgreSQL** : source de vérité persistante.
5.  **Redis** : transport et coordination des tâches Asynq.
6.  **Docker Engine** : construction et exécution des conteneurs.
7.  **Traefik** : reverse proxy et terminaison TLS.
8.  **Fournisseurs externes** : GitHub, GitLab, Cloudflare, Let's
    Encrypt et systèmes de notification.

L'API et le Worker sont deux processus distincts. Ils partagent les
packages métier et les adaptateurs nécessaires, mais ont des points
d'entrée et des responsabilités séparés.

### 4.2 Flux de déploiement

``` text
GitHub / GitLab
      |
      | Webhook ou déclenchement manuel
      v
API DeployOps
      |
      | Validation + création du déploiement
      v
PostgreSQL ---- Redis / Asynq
                    |
                    v
               Worker Go
                    |
          +---------+----------+
          |         |          |
        Build      Scans    Publication
          |         |          |
          +---------+----------+
                    |
             Security Gate
                    |
                    v
           Déploiement Compose
                    |
                    v
              Docker Engine
                    |
                    v
          Configuration Traefik
                    |
                    v
              Application
```

### 4.3 Principes d'architecture

-   Les dépendances doivent être orientées vers le domaine.
-   Le domaine ne dépend ni de Gin, ni de PostgreSQL, ni de Redis, ni de
    Docker.
-   Les use cases orchestrent les règles métier.
-   Les adaptateurs techniques implémentent les interfaces définies par
    les couches internes.
-   Les DTO HTTP sont distincts des entités métier et des modèles SQL.
-   Les opérations longues sont exécutées par les Workers.
-   Les opérations doivent être idempotentes ou disposer d'une stratégie
    de reprise sûre.
-   Les erreurs doivent être explicites, contextualisées et exploitables
    dans les logs.
-   Éviter les abstractions génériques sans besoin concret.

## 5. Organisation du code Go

Structure indicative :

``` text
deployops/
├── cmd/
│   ├── api/
│   │   └── main.go
│   └── worker/
│       └── main.go
├── internal/
│   ├── domain/
│   │   ├── application/
│   │   ├── deployment/
│   │   ├── domainname/
│   │   ├── pipeline/
│   │   ├── security/
│   │   ├── user/
│   │   └── shared/
│   ├── usecase/
│   │   ├── application/
│   │   ├── deployment/
│   │   ├── domainname/
│   │   ├── gitprovider/
│   │   ├── pipeline/
│   │   ├── security/
│   │   └── user/
│   ├── delivery/
│   │   └── http/
│   │       ├── handler/
│   │       ├── middleware/
│   │       ├── request/
│   │       ├── response/
│   │       └── router.go
│   ├── repository/
│   │   └── postgres/
│   │       ├── query/
│   │       ├── generated/
│   │       └── repository/
│   ├── infrastructure/
│   │   ├── docker/
│   │   ├── compose/
│   │   ├── traefik/
│   │   ├── cloudflare/
│   │   ├── github/
│   │   ├── gitlab/
│   │   ├── scanner/
│   │   ├── notification/
│   │   └── queue/
│   └── config/
├── migrations/
├── queries/
├── api/
│   └── openapi.yaml
├── web/
├── deployments/
│   ├── compose/
│   └── systemd/
├── scripts/
├── docs/
├── Dockerfile
├── compose.yaml
├── Makefile
└── go.mod
```

Cette arborescence est indicative. Elle peut évoluer si les
responsabilités restent clairement séparées.

### 5.1 Responsabilités des couches

  -----------------------------------------------------------------------
  Couche                  Responsabilité          Dépendances autorisées
  ----------------------- ----------------------- -----------------------
  Domain                  Entités, règles métier, Bibliothèque standard
                          interfaces métier       Go

  Usecase                 Cas d'usage et          Domain
                          orchestration           

  Delivery                HTTP, Gin, validation   Usecase
                          et sérialisation        

  Repository              Persistance PostgreSQL  Domain, pgx/sqlc

  Infrastructure          Docker, Git, Traefik,   Interfaces internes et
                          scanners, queue,        SDK techniques
                          notifications           

  cmd                     Configuration et        Toutes les
                          injection des           implémentations
                          dépendances             nécessaires au
                                                  démarrage
  -----------------------------------------------------------------------

Gin doit rester cantonné à `internal/delivery/http`. Aucun
`*gin.Context` ne doit traverser la couche HTTP.

Les use cases ne doivent pas manipuler directement les types SQL
générés, les connexions PostgreSQL, les clients Docker ou les objets
Gin.

### 5.2 Points d'entrée

-   `cmd/api/main.go` : chargement de configuration, création des
    connexions, assemblage des dépendances, démarrage HTTP et arrêt
    propre.
-   `cmd/worker/main.go` : initialisation des dépendances nécessaires,
    enregistrement des handlers Asynq, démarrage et arrêt propre des
    Workers.

## 6. Frontend

### 6.1 Stack

-   React.
-   TypeScript.
-   Vite.
-   React Router.
-   TanStack Query pour les données distantes.
-   React Hook Form pour les formulaires.
-   Zod pour la validation des données côté interface.
-   Bibliothèque de composants cohérente et accessible.

Le frontend ne doit pas contenir de logique métier sensible. Les règles
de sécurité et les autorisations sont toujours vérifiées côté backend.

### 6.2 Écrans principaux

-   Connexion.
-   Tableau de bord.
-   Applications.
-   Détail d'une application.
-   Création et configuration d'une application.
-   Dépôts et connexions Git.
-   Déploiements et historique.
-   Détail d'un pipeline et logs en direct.
-   Domaines et certificats.
-   Rapports de sécurité.
-   Variables d'environnement.
-   Notifications.
-   Utilisateurs et rôles.
-   Paramètres système.

### 6.3 Exigences UX

-   Interface responsive, principalement pensée pour desktop.
-   États de chargement, erreur, vide et succès explicites.
-   Logs lisibles avec horodatage et niveaux.
-   Statuts de pipeline compréhensibles.
-   Confirmation pour les actions destructrices.
-   Masquage des secrets après leur enregistrement.
-   Accessibilité clavier et contrastes suffisants.

## 7. Modèle de données PostgreSQL

Le schéma exact sera défini dans les migrations SQL. Les entités
principales sont les suivantes.

  ------------------------------------------------------------------------
  Entité                   Rôle                    Champs principaux
                                                   indicatifs
  ------------------------ ----------------------- -----------------------
  `users`                  Comptes utilisateurs    id, email,
                                                   password_hash, role,
                                                   created_at

  `sessions`               Sessions authentifiées  id, user_id,
                                                   token_hash, expires_at

  `git_connections`        Connexions Git          id, provider,
                                                   external_account_id,
                                                   credentials_ref

  `applications`           Applications            id, name,
                           déployables             repository_id, branch,
                                                   status

  `application_env_vars`   Variables et secrets    id, application_id,
                                                   key, encrypted_value,
                                                   is_secret

  `deployments`            Exécutions de           id, application_id,
                           déploiement             status, commit_sha,
                                                   image_digest

  `pipeline_steps`         Étapes d'un pipeline    id, deployment_id,
                                                   name, status,
                                                   started_at, ended_at

  `build_artifacts`        Artefacts produits      id, deployment_id,
                                                   image_reference, digest

  `security_scans`         Résultats de scans      id, deployment_id,
                                                   scanner, status,
                                                   report_reference

  `domains`                Domaines configurés     id, application_id,
                                                   hostname, service_name,
                                                   target_port

  `certificates`           Métadonnées TLS         id, domain_id, issuer,
                                                   status, expires_at

  `notifications`          Configuration des       id, provider,
                           notifications           encrypted_config,
                                                   enabled

  `audit_logs`             Journal d'audit         id, user_id, action,
                                                   resource_type,
                                                   resource_id, created_at
  ------------------------------------------------------------------------

### 7.1 Règles de persistance

-   Utiliser des UUID ou identifiants équivalents non prédictibles pour
    les ressources exposées.
-   Ajouter des contraintes uniques et des clés étrangères.
-   Indexer les colonnes utilisées pour les recherches et filtres
    fréquents.
-   Stocker les dates en UTC.
-   Ne jamais stocker de mot de passe en clair.
-   Chiffrer les secrets applicatifs et les tokens externes au repos.
-   Ne jamais renvoyer les valeurs secrètes dans les réponses API.
-   Les rapports volumineux peuvent être stockés sous forme de fichiers
    avec référence en base, selon le choix d'implémentation.
-   PostgreSQL reste la source de vérité des déploiements et de leur
    état.

### 7.2 Accès aux données

-   Utiliser `pgx` pour l'accès PostgreSQL.
-   Utiliser `sqlc` pour générer les couches d'accès à partir de
    requêtes SQL versionnées.
-   Conserver les requêtes SQL dans `queries/`.
-   Conserver les migrations dans `migrations/`.
-   Ne pas faire remonter les structures générées par sqlc dans les use
    cases.

## 8. API HTTP

### 8.1 Principes

-   Préfixe : `/api/v1`.
-   API REST JSON.
-   Authentification par session sécurisée en cookie.
-   Validation systématique des entrées.
-   Réponses d'erreur normalisées.
-   Pagination pour les listes.
-   Contrat OpenAPI versionné dans `api/openapi.yaml`.
-   Vérification des permissions pour chaque ressource.

### 8.2 Endpoints indicatifs

  -----------------------------------------------------------------------------------------
  Méthode                 Route                                     Description
  ----------------------- ----------------------------------------- -----------------------
  POST                    `/api/v1/auth/login`                      Connexion

  POST                    `/api/v1/auth/logout`                     Déconnexion

  GET                     `/api/v1/auth/me`                         Utilisateur courant

  GET                     `/api/v1/applications`                    Liste des applications

  POST                    `/api/v1/applications`                    Création d'une
                                                                    application

  GET                     `/api/v1/applications/{id}`               Détail d'une
                                                                    application

  PATCH                   `/api/v1/applications/{id}`               Modification

  DELETE                  `/api/v1/applications/{id}`               Suppression

  POST                    `/api/v1/applications/{id}/deployments`   Déclenchement d'un
                                                                    déploiement

  GET                     `/api/v1/applications/{id}/deployments`   Historique des
                                                                    déploiements

  GET                     `/api/v1/deployments/{id}`                Détail d'un déploiement

  GET                     `/api/v1/deployments/{id}/logs`           Logs d'un déploiement

  GET                     `/api/v1/applications/{id}/domains`       Domaines d'une
                                                                    application

  POST                    `/api/v1/applications/{id}/domains`       Ajout d'un domaine

  DELETE                  `/api/v1/domains/{id}`                    Suppression d'un
                                                                    domaine

  POST                    `/api/v1/domains/{id}/verify`             Vérification DNS

  GET                     `/api/v1/deployments/{id}/security`       Résultats de sécurité

  GET                     `/api/v1/settings/notifications`          Configuration
                                                                    notifications

  PUT                     `/api/v1/settings/notifications/{id}`     Mise à jour
                                                                    notification
  -----------------------------------------------------------------------------------------

Les routes définitives, schémas de requête et réponses doivent être
décrits dans OpenAPI avant stabilisation de l'interface.

### 8.3 Format d'erreur

Format indicatif :

``` json
{
  "error": {
    "code": "VALIDATION_ERROR",
    "message": "La requête est invalide.",
    "details": []
  }
}
```

Ne jamais inclure dans les erreurs des secrets, tokens, variables
sensibles ou traces internes destinées uniquement aux logs.

## 9. Authentification et autorisations

### 9.1 Authentification

-   Authentification email/mot de passe.
-   Hash des mots de passe avec Argon2id.
-   Sessions côté serveur, identifiant de session stocké sous forme de
    hash.
-   Cookie `HttpOnly`, `Secure` en HTTPS et `SameSite` adapté.
-   Protection CSRF pour les requêtes modifiant l'état.
-   Limitation de débit sur les endpoints sensibles.
-   Expiration et révocation des sessions.
-   Procédure de création initiale de l'administrateur documentée et
    sécurisée.

### 9.2 Rôles

  -----------------------------------------------------------------------
  Rôle                                Permissions
  ----------------------------------- -----------------------------------
  Administrator                       Administration complète,
                                      utilisateurs, paramètres et
                                      déploiements

  Developer                           Gestion des applications et
                                      déclenchement des déploiements
                                      selon les droits attribués

  Viewer                              Consultation sans modification
  -----------------------------------------------------------------------

Les contrôles d'autorisation doivent être effectués côté backend, au
niveau des use cases ou d'un service d'autorisation dédié.

## 10. Intégration GitHub et GitLab

### 10.1 Abstraction commune

Créer une interface métier `GitProvider` afin de ne pas coupler les use
cases à un fournisseur précis.

Responsabilités attendues :

-   Authentifier et vérifier une connexion.
-   Lister les dépôts accessibles.
-   Récupérer les branches.
-   Récupérer les informations d'un commit.
-   Configurer ou documenter les webhooks.
-   Valider les événements webhook.
-   Récupérer les sources nécessaires au build.

Les adaptateurs GitHub et GitLab implémentent cette interface.

### 10.2 Webhooks

-   Vérifier la signature ou le secret partagé.
-   Rejeter les événements non authentifiés.
-   Dédupliquer les événements à l'aide de leur identifiant ou d'une clé
    stable.
-   Répondre rapidement au fournisseur Git.
-   Placer le travail dans la queue plutôt que lancer un build dans le
    handler HTTP.
-   Limiter les événements pris en charge à ceux nécessaires à la V1 :
    push et événements de branche pertinents.

### 10.3 Identifiants

Les tokens OAuth, PAT ou secrets de webhook doivent être chiffrés au
repos et ne jamais être affichés après leur enregistrement.

## 11. Pipeline CI/CD

### 11.1 Étapes standard

Un pipeline de déploiement suit au minimum les étapes suivantes :

1.  Réception du déclencheur.
2.  Validation du projet et de la configuration.
3.  Récupération du commit source.
4.  Préparation de l'environnement de build.
5.  Build de l'image.
6.  Scan des secrets et du code.
7.  Scan des dépendances et de l'image.
8.  Évaluation du Security Gate.
9.  Publication ou référencement de l'image.
10. Préparation de la configuration Compose.
11. Déploiement.
12. Vérification de santé.
13. Enregistrement du résultat et notification.

Les étapes peuvent être adaptées à la configuration de l'application,
mais leur état doit rester traçable.

### 11.2 États

États possibles d'un déploiement :

-   `queued`
-   `preparing`
-   `building`
-   `scanning`
-   `blocked`
-   `deploying`
-   `verifying`
-   `succeeded`
-   `failed`
-   `cancelled`

Chaque étape possède son propre état, ses dates de début et de fin, et
une synthèse d'erreur non sensible.

### 11.3 Gestion des tâches

-   Les tâches sont persistées dans PostgreSQL avant leur exécution.
-   Redis/Asynq sert à distribuer et exécuter les tâches, pas à
    remplacer la source de vérité.
-   Les handlers doivent être idempotents.
-   Les retries doivent être bornés et réservés aux erreurs temporaires.
-   Les tâches doivent avoir des délais d'exécution.
-   Les tâches abandonnées doivent pouvoir être détectées et
    réconciliées.
-   Les transitions d'état doivent être validées et persistées.
-   Une annulation doit être propagée lorsque cela est possible et ne
    doit pas laisser de ressources incohérentes.

## 12. Build et gestion des images

-   Utiliser Docker BuildKit.
-   Prendre en charge les Dockerfile présents dans le dépôt.
-   Prévoir une configuration de build par application : contexte,
    Dockerfile, arguments non secrets et cible éventuelle.
-   Ne jamais injecter les secrets dans les arguments de build ou les
    logs.
-   Taguer les images avec une référence liée au commit.
-   Enregistrer le digest OCI de l'image produite.
-   Déployer une image identifiée par digest lorsque disponible plutôt
    qu'un tag mutable.
-   Définir une politique de conservation et de nettoyage des images
    anciennes.
-   Documenter les limites des builds et les ressources nécessaires.

### 12.1 Isolation des builds

Un build provenant d'un dépôt doit être considéré comme du code non
fiable.

-   Isoler les environnements de build autant que possible.
-   Privilégier BuildKit rootless lorsque compatible avec
    l'environnement.
-   Ne pas monter le socket Docker de l'hôte dans un conteneur de build.
-   Ne pas exécuter les builds avec des privilèges hôte inutiles.
-   Limiter CPU, mémoire, durée et espace disque.
-   Séparer les secrets de build des secrets d'exécution.
-   Nettoyer les répertoires temporaires après exécution.

Le contrôleur de déploiement peut nécessiter un accès privilégié à
Docker pour gérer les services. Cet accès doit être distinct de
l'environnement d'exécution des builds et strictement limité.

## 13. Déploiement Docker Compose

### 13.1 Fonctionnement

Chaque application est déployée à partir d'une configuration Compose
générée ou validée par DeployOps.

DeployOps doit :

-   Générer un projet Compose isolé par application/environnement.
-   Définir des noms de projets et réseaux déterministes.
-   Gérer les volumes persistants déclarés.
-   Injecter les variables d'environnement au moment du déploiement.
-   Appliquer les labels Traefik nécessaires.
-   Démarrer ou mettre à jour les services.
-   Contrôler leur état.
-   Conserver les informations de version et de digest.
-   Permettre le redéploiement d'une version précédente.

### 13.2 Environnements

La V1 peut représenter les environnements logiques suivants sur le même
serveur :

-   Development
-   Staging
-   Production

Chaque environnement doit avoir une configuration, des variables, des
domaines et des ressources identifiables séparément.

### 13.3 Health checks

-   Prendre en charge les `healthcheck` Docker Compose.
-   Permettre une vérification HTTP configurable lorsque cela est
    pertinent.
-   Définir un délai d'attente de stabilisation.
-   Ne déclarer le déploiement réussi qu'après validation des contrôles
    configurés.
-   En cas d'échec, conserver les logs et l'état exact du déploiement.

### 13.4 Rollback

Le rollback applicatif consiste à redéployer une image précédente
identifiée par son digest et une configuration connue.

Il ne garantit pas l'inversion des migrations de bases de données. Les
migrations destructrices doivent être traitées explicitement par
l'application et sa stratégie de données.

## 14. Traefik, domaines et HTTPS

### 14.1 Rôle de Traefik

Traefik est le reverse proxy central de DeployOps. DeployOps génère et
met à jour sa configuration dynamique.

Le dashboard et l'API d'administration Traefik ne doivent pas être
exposés publiquement sans protection.

### 14.2 Configuration dynamique

-   Utiliser le File Provider de Traefik.
-   Générer une configuration par application ou par ensemble cohérent
    de routes.
-   Écrire les fichiers de manière atomique : fichier temporaire,
    validation, puis remplacement.
-   Valider la configuration avant activation lorsque possible.
-   Ne pas modifier directement les fichiers à la main sans mécanisme de
    réconciliation.
-   Garder une copie de la dernière configuration valide.
-   Ne jamais générer de configuration à partir de valeurs non validées.

### 14.3 Gestion des domaines

Fonctions attendues :

-   Ajouter un domaine personnalisé.
-   Associer le domaine à une application et à un service Compose.
-   Définir le port interne cible.
-   Gérer plusieurs domaines pour une même application.
-   Configurer les redirections HTTP vers HTTPS.
-   Définir un domaine principal.
-   Vérifier la résolution DNS.
-   Détecter les configurations invalides ou conflictuelles.
-   Supprimer proprement une route et ses métadonnées.

Les domaines ne doivent pas être limités à un seul nom par application.

### 14.4 DNS Cloudflare

L'intégration Cloudflare doit permettre, selon les permissions du token
:

-   Identifier la zone DNS.
-   Vérifier les enregistrements existants.
-   Créer ou mettre à jour les enregistrements nécessaires.
-   Supprimer les enregistrements gérés par DeployOps.
-   Préparer la validation DNS-01 pour les certificats wildcard.

Les tokens Cloudflare doivent disposer du minimum de permissions
nécessaire, être chiffrés au repos et ne jamais apparaître dans les
logs.

### 14.5 Let's Encrypt

Prendre en charge :

-   Challenge HTTP-01.
-   Challenge DNS-01 avec Cloudflare.
-   Certificats wildcard via DNS-01.
-   Renouvellement automatique.
-   Suivi de l'expiration et de l'état du certificat.

Les certificats et clés privées doivent être protégés par des
permissions de fichiers strictes et des sauvegardes sécurisées.

### 14.6 Modèle de routage

Une route doit au minimum associer :

-   Un hostname.
-   Un service cible.
-   Un port interne.
-   Un entrypoint.
-   Une politique TLS.
-   Des règles de redirection éventuelles.

Les ports internes ne doivent pas être exposés sur l'hôte sans nécessité
explicite.

## 15. DevSecOps et analyse de sécurité

### 15.1 Outils prévus

  Outil      Usage
  ---------- ---------------------------------------------------
  Semgrep    Analyse statique du code
  Gitleaks   Détection de secrets exposés
  Trivy      Analyse des images, dépendances et configurations
  Grype      Analyse des vulnérabilités d'images et composants
  Syft       Génération de SBOM
  Hadolint   Analyse des Dockerfile

Les outils sont exécutés dans des environnements contrôlés et leurs
versions doivent être maîtrisées.

### 15.2 Étapes de sécurité

-   Analyse du code source.
-   Détection de secrets.
-   Analyse des dépendances.
-   Analyse de l'image construite.
-   Génération d'une SBOM.
-   Analyse des Dockerfile.
-   Agrégation des résultats.
-   Évaluation du Security Gate.

### 15.3 Security Gate

Le Security Gate doit être configurable par application.

Critères configurables :

-   Niveaux de sévérité bloquants.
-   Nombre maximal de vulnérabilités par niveau.
-   Blocage en cas de secret détecté.
-   Blocage en cas d'échec d'un scanner obligatoire.
-   Mode informatif ou bloquant.

Le résultat doit être explicite : `passed`, `failed` ou `warning`.

La politique appliquée et les résultats des scanners doivent être
conservés pour chaque déploiement.

### 15.4 Rapports

Chaque rapport doit contenir, selon le scanner :

-   Outil et version.
-   Date d'exécution.
-   Statut.
-   Nombre de résultats par sévérité.
-   Identifiants des vulnérabilités lorsque disponibles.
-   Référence du composant concerné.
-   Recommandation ou référence de correction lorsque disponible.

Les rapports ne doivent pas exposer de secrets détectés en clair.

## 16. Notifications

Canaux prévus :

-   Gotify.
-   Telegram.
-   Email.
-   Webhooks HTTP.

Événements configurables :

-   Déploiement réussi.
-   Déploiement échoué.
-   Déploiement bloqué par le Security Gate.
-   Certificat proche de l'expiration ou renouvellement échoué.
-   Échec d'une opération planifiée.

Les notifications sont envoyées de manière asynchrone. Un échec de
notification ne doit pas transformer un déploiement réussi en échec.

## 17. Logs, audit et observabilité applicative

-   Logs structurés JSON côté backend et Worker.
-   Ajout d'un identifiant de corrélation aux requêtes et opérations.
-   Logs de build et de déploiement associés à leur identifiant.
-   Masquage des secrets avant toute écriture dans les logs.
-   Journal d'audit des actions sensibles.
-   Rotation et limites de rétention configurables.
-   Endpoints de santé pour l'API et le Worker.
-   Métriques techniques minimales : durée des tâches, nombre de tâches
    en attente, échecs et latences API.

DeployOps n'a pas vocation à remplacer un outil de supervision système
ou Docker.

## 18. Sécurité générale

### 18.1 Protection de l'API

-   HTTPS obligatoire en production.
-   Validation stricte des entrées.
-   Protection CSRF.
-   Limitation de débit sur l'authentification et les webhooks.
-   CORS restrictif.
-   En-têtes de sécurité adaptés.
-   Contrôle d'accès côté serveur.
-   Gestion propre des erreurs.
-   Protection contre les injections SQL par requêtes paramétrées.
-   Vérification des signatures webhook.

### 18.2 Gestion des secrets

-   Chiffrement au repos des tokens Git, Cloudflare et notifications.
-   Chiffrement des variables d'environnement marquées comme secrètes.
-   Clé de chiffrement fournie par configuration sécurisée.
-   Aucun secret dans le dépôt, les logs ou les réponses API.
-   Rotation documentée des secrets et clés.
-   Permissions minimales sur les fichiers contenant des secrets.

### 18.3 Docker

-   Ne jamais exposer le socket Docker sur TCP sans protection forte.
-   Ne jamais exposer publiquement l'API Docker.
-   Ne pas donner le socket Docker à des builds non fiables.
-   Séparer les privilèges de build et de déploiement.
-   Limiter les capacités et privilèges des conteneurs applicatifs.
-   Ne pas exécuter les applications en root lorsque cela peut être
    évité.
-   Utiliser des images de base maintenues et épinglées.

### 18.4 Traefik

-   API et dashboard désactivés ou protégés.
-   Configuration dynamique générée uniquement par DeployOps.
-   Aucun secret dans les labels ou fichiers de routage.
-   Permissions strictes sur les fichiers ACME.
-   Réseaux Docker dédiés et exposition minimale des ports.

## 19. Installation et exploitation

Deux modes d'installation doivent être supportés.

### 19.1 Installation Docker Compose

Déployer les composants nécessaires via un fichier Compose :

-   API DeployOps.
-   Worker DeployOps.
-   Frontend ou serveur de fichiers statiques.
-   PostgreSQL.
-   Redis.
-   Traefik, selon le mode d'intégration choisi.

Docker Engine reste requis sur l'hôte pour gérer les applications.
L'accès du contrôleur au moteur doit être traité comme un privilège
élevé.

Prévoir :

-   Fichier `.env` ou mécanisme de secrets adapté.
-   Volumes persistants.
-   Health checks.
-   Redémarrage contrôlé.
-   Procédure de mise à jour.
-   Procédure de sauvegarde et restauration PostgreSQL.

### 19.2 Installation native Linux

Installer les composants DeployOps sous forme de binaires et de services
systemd :

-   Binaire API.
-   Binaire Worker.
-   Frontend compilé servi par l'API ou un serveur statique adapté.
-   PostgreSQL local ou distant.
-   Redis local ou distant.
-   Docker Engine.
-   Traefik.

Emplacements Linux indicatifs :

  Chemin                        Usage
  ----------------------------- -------------------------------------------
  `/usr/bin/deployops-api`      Binaire API
  `/usr/bin/deployops-worker`   Binaire Worker
  `/etc/deployops/`             Configuration
  `/var/lib/deployops/`         Données persistantes et fichiers gérés
  `/var/log/deployops/`         Logs si non gérés uniquement par journald
  `/etc/systemd/system/`        Services systemd

Les services systemd doivent utiliser un utilisateur système dédié
lorsque cela est compatible avec les permissions nécessaires. Les
permissions privilégiées liées à Docker doivent être documentées et
réduites au minimum possible.

### 19.3 Cohérence entre les modes

Les deux modes doivent fournir les mêmes fonctions applicatives. Seuls
les mécanismes de lancement, de configuration et de gestion des services
diffèrent.

La documentation doit couvrir installation, mise à jour, sauvegarde,
restauration, désinstallation et diagnostic.

## 20. Configuration

La configuration doit être centralisée et validée au démarrage.

Sources possibles :

-   Variables d'environnement.
-   Fichier de configuration système.
-   Secrets montés depuis des fichiers lorsque pertinent.

Prévoir au minimum :

-   Adresse d'écoute API.
-   URL publique DeployOps.
-   Connexion PostgreSQL.
-   Connexion Redis.
-   Clé de chiffrement.
-   Configuration Docker.
-   Configuration Traefik.
-   Paramètres Let's Encrypt.
-   Paramètres Cloudflare.
-   Paramètres de logs.
-   Limites des Workers.

Ne jamais afficher les valeurs sensibles lors de l'impression de la
configuration.

## 21. Tests et qualité

### 21.1 Backend

-   Tests unitaires du domaine et des use cases.
-   Tests des transitions d'état.
-   Tests d'idempotence des tâches.
-   Tests des règles d'autorisation.
-   Tests d'intégration PostgreSQL.
-   Tests d'intégration Redis/Asynq.
-   Tests des adaptateurs Docker et Traefik avec doubles ou
    environnements dédiés.
-   Tests HTTP des handlers Gin.
-   Tests de validation des webhooks.

Les use cases doivent pouvoir être testés sans démarrer PostgreSQL,
Redis ou Docker.

### 21.2 Frontend

-   Tests unitaires des composants critiques.
-   Tests des formulaires et validations Zod.
-   Tests des états d'erreur et de chargement.
-   Tests des parcours principaux.
-   Vérification TypeScript stricte.
-   Tests end-to-end des parcours critiques.

### 21.3 Qualité automatisée

La CI doit au minimum exécuter :

-   `gofmt` et vérification du formatage.
-   `go vet`.
-   Tests Go.
-   Vérification et tests frontend.
-   Lint frontend.
-   Build backend et frontend.
-   Vérification des migrations.
-   Analyse de dépendances et scan de sécurité.
-   Build des images de livraison.

Aucun secret réel ne doit être utilisé dans les pipelines de test.

## 22. CI du projet DeployOps

Le dépôt DeployOps doit disposer d'une pipeline CI distincte des
pipelines des applications gérées.

Étapes indicatives :

1.  Checkout.
2.  Installation des versions Go et Node fixées.
3.  Vérification du formatage et lint.
4.  Tests backend.
5.  Tests frontend.
6.  Build des binaires.
7.  Build frontend.
8.  Vérification des migrations et du contrat OpenAPI.
9.  Scans de sécurité du dépôt.
10. Construction des images de livraison.

Les releases doivent être versionnées et accompagnées d'artefacts
reproductibles autant que possible.

## 23. Sauvegardes et restauration

La V1 doit documenter une stratégie de sauvegarde pour :

-   Base PostgreSQL.
-   Configuration DeployOps.
-   Métadonnées nécessaires aux déploiements.
-   Clés et secrets chiffrés, avec protection adaptée.
-   Données persistantes des applications uniquement si elles sont
    explicitement incluses dans le périmètre de sauvegarde.

La restauration doit être testée. Une sauvegarde de la base sans la clé
de chiffrement associée peut rendre les secrets irrécupérables : ces
éléments doivent être sauvegardés et protégés ensemble.

DeployOps ne doit pas prétendre sauvegarder automatiquement toutes les
données des applications sans configuration explicite.

## 24. Roadmap de réalisation

### Phase 1 --- Fondations

-   Initialisation du dépôt.
-   Configuration Go, Gin et React.
-   PostgreSQL et migrations.
-   Redis et Asynq.
-   Architecture API/Worker.
-   Authentification initiale.
-   Contrat OpenAPI.

### Phase 2 --- Applications et Git

-   Connexions GitHub et GitLab.
-   Gestion des dépôts.
-   Création des applications.
-   Webhooks.
-   Variables d'environnement.

### Phase 3 --- Build et déploiement

-   BuildKit.
-   Gestion des images.
-   Génération Compose.
-   Déploiement Docker.
-   Health checks.
-   Historique et logs.
-   Redéploiement d'une version précédente.

### Phase 4 --- Traefik et domaines

-   Intégration File Provider.
-   Gestion des domaines.
-   Vérification DNS.
-   Intégration Cloudflare.
-   Let's Encrypt HTTP-01 et DNS-01.
-   Certificats wildcard.
-   Renouvellement et redirections HTTPS.

### Phase 5 --- DevSecOps

-   Intégration des scanners.
-   Génération SBOM.
-   Agrégation des rapports.
-   Security Gate configurable.
-   Blocage des déploiements selon les politiques.

### Phase 6 --- Finition et distribution

-   Notifications.
-   Journal d'audit.
-   Durcissement de sécurité.
-   Tests end-to-end.
-   Installation Docker Compose.
-   Installation native Linux.
-   Documentation d'exploitation et de dépannage.
-   Première release stable.

## 25. Critères d'acceptation V1

La V1 est considérée comme fonctionnelle lorsque les points suivants
sont vérifiés :

### Gestion et Git

-   Un administrateur peut se connecter.
-   Les rôles Administrator, Developer et Viewer sont appliqués.
-   Un utilisateur autorisé peut connecter GitHub ou GitLab.
-   DeployOps peut sélectionner un dépôt et une branche.
-   Un webhook valide peut déclencher un pipeline sans exécuter le build
    dans le handler HTTP.

### Build et déploiement

-   Un dépôt contenant un Dockerfile peut être construit.
-   Une image produite est référencée et son digest est enregistré.
-   Un projet Compose peut être déployé sur le serveur.
-   Les logs et les étapes du pipeline sont consultables.
-   Un échec est persisté et compréhensible.
-   Une version précédente peut être redéployée.

### Domaines et HTTPS

-   Un domaine peut être associé à un service et à un port interne.
-   Plusieurs domaines peuvent être associés à une application.
-   L'état DNS peut être vérifié.
-   Traefik reçoit une configuration dynamique valide.
-   HTTP peut être redirigé vers HTTPS.
-   Un certificat Let's Encrypt peut être obtenu et renouvelé.
-   Un certificat wildcard peut être obtenu via DNS-01 Cloudflare.

### DevSecOps

-   Les scanners configurés sont exécutés et leurs résultats sont
    persistés.
-   Une SBOM peut être générée.
-   Le Security Gate peut laisser passer ou bloquer un déploiement selon
    la politique.
-   Un déploiement bloqué expose une raison exploitable sans divulguer
    de secrets.

### Fiabilité et sécurité

-   Les tâches sont idempotentes et peuvent être reprises sans créer de
    déploiements incohérents.
-   PostgreSQL demeure la source de vérité.
-   Les secrets sont chiffrés au repos et masqués dans l'interface et
    les logs.
-   Les builds non fiables ne disposent pas du socket Docker hôte.
-   L'API Docker et le dashboard Traefik ne sont pas exposés
    publiquement sans protection.
-   Les tests backend, frontend et d'intégration passent.

### Installation

-   Une installation Docker Compose est documentée et testée.
-   Une installation native Linux avec systemd est documentée et testée.
-   Les deux modes permettent de mettre à jour et de restaurer
    DeployOps.

## 26. Points techniques à verrouiller avant implémentation

Les éléments suivants doivent être définis dans les contrats détaillés
avant leur implémentation :

1.  Format exact de configuration d'une application et de son projet
    Compose.
2.  Stratégie de stockage des rapports de scans et des logs volumineux.
3.  Modèle de chiffrement et procédure de rotation de la clé principale.
4.  Modèle précis des connexions Git et du renouvellement des tokens.
5.  Stratégie de génération et de validation des fichiers Traefik.
6.  Limites de ressources et stratégie d'isolation des builds.
7.  Politique de rétention des images, logs et rapports.
8.  Procédure de récupération après arrêt brutal d'un Worker ou
    redémarrage de la machine.
9.  Stratégie de migration de la base DeployOps lors des mises à jour.
10. Mode exact d'intégration de Traefik dans les deux méthodes
    d'installation.

Ces décisions doivent être documentées dans les contrats API, le modèle
de données et les ADR (Architecture Decision Records).

------------------------------------------------------------------------

## 27. Principes directeurs

-   **Sécurité par défaut :** aucun secret ou service d'administration
    ne doit être exposé inutilement.
-   **Traçabilité :** chaque déploiement doit être explicable et
    consultable.
-   **Idempotence :** une reprise de tâche ne doit pas créer un état
    incohérent.
-   **Simplicité :** ne pas introduire de complexité multi-serveurs ou
    Kubernetes dans la V1.
-   **Séparation des responsabilités :** API, Worker, domaine et
    adaptateurs techniques restent distincts.
-   **Réversibilité :** les images et configurations précédentes doivent
    permettre un redéploiement applicatif.
-   **Cohérence :** Docker Compose et installation native doivent offrir
    les mêmes fonctions.
