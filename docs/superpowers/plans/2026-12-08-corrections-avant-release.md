# Plan de correction avant la première release stable de DeployOps

**Objectif.** Corriger les problèmes relevés dans la revue de `33316f2`, vérifier les scénarios de panne et publier exactement le commit validé.

**Approche proposée.** Livrer des changements indépendants et testables sur `dev`. Traiter en premier la conservation des données et la reprise après panne. Protéger les installations existantes, notamment les volumes, la clé de chiffrement, les réglages réseau et les tâches déjà persistées.

## Reprendre sur un autre poste

Point d'arrêt du 8 décembre 2026. Le commit de référence du code est `33316f2`. Ce commit de reprise contient le plan. Les modifications de code ci-dessous étaient en cours dans le répertoire de travail du premier PC. Récupérer ce travail séparément si possible. Sinon, reprendre les tâches de ce plan depuis `dev`. Les cases restent ouvertes tant que les corrections et leur validation ne sont pas intégrées.

| Volet | État du travail local | À reprendre |
|---|---|---|
| Restauration et installation | La reprise après une première installation interrompue a été modifiée dans `install.sh`. Des scénarios ont été ajoutés aux scripts de test. | Terminer le remplacement réversible de la base dans `deploy/backup.sh`, puis exécuter les tests de restauration et de reprise sur Linux. |
| Worker | Des changements et des tests ont été préparés pour la reprise des tâches archivées, le pool de verrous dédié et l’annulation durable. | Terminer le nettoyage durable des applications et environnements supprimés. Vérifier la génération sqlc, compiler et exécuter les tests PostgreSQL et Redis. |
| LAN et console | Le contrôle des ports, le retour arrière de la reconfiguration, la pagination des branches, l’isolation des logs et le presse-papiers ont été modifiés localement. Les reproductions frontend ont échoué sur le comportement initial comme attendu. | Relire les changements, exécuter Vitest, le lint et le build, puis valider les parcours de reconfiguration Compose et systemd. |
| Publication | La sélection de version et la vérification d’archive ont été modifiées localement. Une mise à jour des workflows CI et Pages a été préparée. | Vérifier les workflows et la commande publique sur une VM Linux. La création de `main`, le tag et la publication restent à faire après validation. |

Les tests Bash de sélection de version ont passé sur le code local. Le téléchargement de l’archive de `33316f2` a été vérifié contre les fichiers Git. La CI historique de `33316f2` était verte. Elle ne couvre pas les modifications locales. La suite Go complète et les tests d’installation exigent Linux et des services utilisables. Windows a bloqué les opérations Unix de la suite et le moteur Linux de Docker Desktop était indisponible.

Pour repartir, synchroniser `dev`, vérifier les éventuelles modifications récupérées de l’autre poste, puis commencer par les lots 1 et 2. Avant de changer de branche ou de publier une release, exécuter `make check`, `make test-integration`, `make test-e2e`, `make test-install-exposure` et les tests d’installation sur les VM jetables prévues.

## 1. Sécuriser la restauration et l’installation

- [ ] **Rendre réversible le remplacement de la base Compose.** Dans `deploy/backup.sh`, restaurer le dump dans une base de préparation. Vérifier cette base avant la bascule. Conserver l’ancienne base sous un nom de secours jusqu’à la validation du redémarrage. En cas d’échec, remettre l’ancienne base en service et afficher l’état réel de la récupération. Documenter le comportement dans `docs/installation/backup.md`.
- [ ] **Tester les échecs de restauration.** Étendre `scripts/test/compose-install.sh` pour faire échouer le chargement du dump, le remplacement et le redémarrage. Dans chaque cas, vérifier que les données d’origine restent accessibles ou récupérables via la procédure affichée. Couvrir aussi la restauration réussie et le refus d’une mauvaise clé.
- [ ] **Reprendre une première installation interrompue.** Dans `install.sh`, distinguer une configuration créée d’une installation initialisée. Réutiliser les secrets, les volumes et l’état des migrations à la relance. Conserver la sauvegarde préalable pour les installations existantes, y compris celles créées avant ce changement.
- [ ] **Tester la relance.** Étendre `scripts/test/installer.sh` avec une panne entre l’écriture de la configuration et la fin des migrations. Corriger la cause simulée, puis vérifier que la relance finit l’installation sans régénérer les secrets.

## 2. Fiabiliser le worker et le cycle de vie des applications

- [ ] **Reprendre les tâches archivées.** Dans `internal/infrastructure/queue/client.go` et `internal/usecase/pipeline/maintenance.go`, distinguer une tâche active ou en attente d’une tâche archivée. Remettre en file les déploiements encore `queued` dont la tâche est archivée. Compter uniquement les remises en file effectives. Vérifier avec Redis et Asynq qu’une erreur PostgreSQL avant la prise en charge est récupérée et que deux réconciliations concurrentes ne lancent qu’un déploiement.
- [ ] **Éviter la saturation du pool PostgreSQL.** Dans `internal/repository/postgres/deployments.go`, `cmd/worker/main.go` et `internal/config/config.go`, borner séparément les connexions utilisées pour les verrous et préserver la capacité du pool de requêtes. Dimensionner le nombre de prises de verrou d’après la concurrence du worker. Tester un petit pool et plusieurs déploiements concurrents, sur une même cible puis sur des cibles distinctes.
- [ ] **Rendre l’annulation durable.** Dans `internal/usecase/pipeline/triggers.go`, `internal/usecase/pipeline/run.go` et `queries/deployments.sql`, empêcher la transition `queued → preparing` si une annulation a été enregistrée. Faire relire l’état persisté par le worker pour une tâche active, même si le signal Redis échoue. Tester l’annulation entre la dernière lecture et la transition, puis pendant un déploiement avec Redis indisponible.
- [ ] **Arrêter les conteneurs lors d’une suppression.** Dans `internal/usecase/apps`, le worker et la couche PostgreSQL, enregistrer une demande de suppression durable et déclencher le nettoyage par une tâche rejouable. Sérialiser ce nettoyage avec les déploiements de la cible. Retirer les routes et arrêter les projets Compose concernés avant de libérer leur identifiant. Tester les suppressions d’application et d’environnement, un échec Docker suivi d’une reprise, et la recréation de la même application. Préserver les données persistantes des applications.

## 3. Fiabiliser la reconfiguration et la console

- [ ] **Prévenir les conflits de ports.** Dans `install.sh`, vérifier l’adresse et le port demandés en tenant compte des ports déjà détenus par DeployOps et du port de l’API. Proposer un port disponible si `127.0.0.1:8080` est déjà pris. Tester la configuration LAN sur `127.0.0.1` et sur une IP privée.
- [ ] **Restaurer la configuration si la reconfiguration échoue.** Sauvegarder les réglages Compose ou systemd avant de les modifier. Vérifier la console via Traefik avant d’annoncer le succès. Si le redémarrage ou la vérification échoue, restaurer les réglages et relancer les anciens services. Tester un port occupé, une route absente et un passage LAN → direct. Étendre `scripts/test/install-exposure.sh` et `scripts/test/installer.sh`.
- [ ] **Isoler les logs par déploiement.** Dans `web/src/features/deployments/api.ts`, associer les lignes et le curseur à l’identifiant du déploiement. Annuler la lecture précédente et écarter ses réponses tardives. Tester la navigation vers un redéploiement et vérifier que la première requête repart de `after=0`.
- [ ] **Charger toutes les branches nécessaires.** Dans `web/src/features/git/api.ts`, utiliser `next_page` pour charger d’autres branches. Relier ce chargement au sélecteur lors de la création d’une application et de l’édition d’un environnement. Tester un dépôt dont la branche par défaut figure sur la deuxième page.
- [ ] **Prévoir la copie en HTTP LAN.** Dans `LinkNotice.tsx` et `WebhookPanel.tsx`, détecter si le presse-papiers est disponible et proposer la sélection manuelle de la valeur en cas d’absence ou d’échec. Tester une page LAN sans `navigator.clipboard` et la copie normale en HTTPS.

## 4. Valider le chemin réel de publication

- [ ] **Épingler la version installée.** Dans `install.sh`, distinguer une réponse valide sans release d’une erreur réseau, d’API ou de lecture. En cas d’erreur, afficher la cause et permettre une nouvelle tentative ou une version explicite. Tester les cas `latest` valide, absence de release, erreur temporaire et `--version` explicite.
- [ ] **Aligner GitHub Pages et la release.** Choisir et documenter la source stable des scripts servis publiquement. Vérifier en CI que la commande publique récupère et installe le commit attendu, avec le téléchargement réel activé et sans `--source`.
- [ ] **Passer les vérifications sur Linux.** Exécuter `make check`, les tests d’intégration et du pipeline, ainsi que les tests d’installation Compose et natifs. Exécuter les scripts qui modifient la machine sur des VM jetables. Dérouler la [validation V1](../../development/acceptance-v1.md#validation-sur-vm) avec un vrai fournisseur Git, un certificat de production et un vrai tunnel. Tester aussi le cas de départ sans domaine via `http://127.0.0.1`.
- [ ] **Publier le commit validé.** Intégrer le README sur l’accès LAN et les corrections dans le commit candidat. Créer `main` à partir de ce commit si la branche est toujours absente. Vérifier sa CI, apposer le tag de version retenu et publier la release sur ce même commit. Contrôler ensuite le téléchargement et le démarrage depuis la commande d’installation publique.
