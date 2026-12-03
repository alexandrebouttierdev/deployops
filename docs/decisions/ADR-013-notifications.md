# ADR-013 — Notifications

- **Statut :** Accepté
- **Date :** 2026-12-03
- **Références :** spécification §16, §18.2 ; [ADR-003](ADR-003-background-jobs.md),
  [ADR-005](ADR-005-encryption-at-rest.md), [ADR-009](ADR-009-deployment-pipeline.md),
  [ADR-011](ADR-011-domains-dns-certificates.md), [ADR-012](ADR-012-security-scans.md)

## Contexte

DeployOps doit prévenir des déploiements réussis, échoués ou bloqués, des
certificats proches de l'expiration ou en échec de renouvellement et des
opérations planifiées en échec, par Gotify, Telegram, e-mail et webhooks
HTTP (§16). L'envoi est asynchrone et un échec de notification ne change
jamais le résultat d'un déploiement.

## Décision

### Canaux

Un **canal** (`notification_channels`) a un type, un nom, des événements
abonnés et un état d'activation. Sa configuration est séparée en deux :

| Type | Réglages (lisibles) | Secret (chiffré, jamais renvoyé) |
|---|---|---|
| `gotify` | URL du serveur | jeton d'application (en-tête `X-Gotify-Key`) |
| `telegram` | identifiant de conversation | jeton du bot |
| `email` | destinataires | — (serveur SMTP global, `DEPLOYOPS_SMTP_*`) |
| `webhook` | URL HTTPS | secret de signature HMAC |

Le secret est chiffré avec le contexte `notification_channel:<id>:secret`
(ADR-005). Le dernier résultat d'envoi (date, erreur non sensible) est
conservé sur le canal.

### Événements

`deployment.succeeded`, `deployment.failed`, `deployment.blocked`,
`certificate.expiring` (14 jours ou moins avant expiration, au plus une
fois par jour et par domaine), `certificate.failed` (émission ou
renouvellement en échec), `task.failed` (tâche planifiée en échec après
ses nouvelles tentatives).

Un événement porte un titre, un texte et un lien vers DeployOps
(`DEPLOYOPS_PUBLIC_URL`) ; il ne contient aucun secret (les raisons
reprennent les résumés déjà non sensibles du pipeline, ADR-009/012).

### Envoi asynchrone et fiable

1. L'émetteur (pipeline, certificats, Worker) appelle `Publish`, qui
   **persiste une livraison par canal abonné** (`notification_deliveries`,
   clé de déduplication unique par canal) puis met en file
   `notification:send` (identifiant de la livraison seulement, ADR-003).
2. Le Worker envoie, avec 8 nouvelles tentatives espacées ; l'état de la
   livraison et du canal est mis à jour.
3. Les erreurs de `Publish` sont journalisées et ignorées par l'appelant :
   un déploiement réussi reste réussi (§16).
4. La réconciliation remet en file les livraisons restées en attente ; les
   livraisons de plus de 30 jours sont supprimées.

### Adaptateurs

- **Gotify** : `POST <url>/message`, jeton dans l'en-tête.
- **Telegram** : `POST https://api.telegram.org/bot<jeton>/sendMessage` ;
  le jeton faisant partie de l'URL, les erreurs réseau sont réécrites sans
  l'URL.
- **E-mail** : SMTP avec STARTTLS (ou TLS implicite), authentification
  PLAIN seulement sur une connexion chiffrée.
- **Webhook** : `POST` JSON, en-têtes `X-DeployOps-Event`,
  `X-DeployOps-Delivery`, `X-DeployOps-Timestamp` et
  `X-DeployOps-Signature: sha256=<HMAC(secret, timestamp + "." + corps)>`.
  URL HTTPS obligatoire, sauf `DEPLOYOPS_NOTIFICATIONS_ALLOW_INSECURE_HTTP`
  (tests).

Seuls les administrateurs gèrent les canaux (`settings:manage`) ; un envoi
de test est disponible.

## Conséquences

- Une panne d'un service de notification ne retarde ni ne fait échouer
  aucun déploiement ; les livraisons en échec restent visibles.
- Les webhooks entrants chez un tiers peuvent vérifier l'origine et la
  fraîcheur (horodatage signé) des notifications.
