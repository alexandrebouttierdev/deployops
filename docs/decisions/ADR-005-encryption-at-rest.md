# ADR-005 — Chiffrement des secrets au repos

- **Statut :** Accepté
- **Date :** 2026-12-02
- **Références :** spécification §7.1, §10.3, §18.2, §20, §23, §26.3

## Contexte

DeployOps conserve des secrets qu'il doit pouvoir relire : tokens d'accès Git,
secrets de webhooks, variables d'environnement marquées secrètes, puis tokens
Cloudflare et configurations de notifications. La spécification impose leur
chiffrement au repos, une clé fournie par configuration sécurisée, une rotation
documentée et une sauvegarde de la clé avec la base.

## Décision

### Algorithme

- **AES-256-GCM** (bibliothèque standard `crypto/aes`, `crypto/cipher`),
  nonce aléatoire de 96 bits par chiffrement. Aucune dépendance externe.
- Avec un nonce aléatoire, une même clé ne doit pas chiffrer plus de 2³²
  valeurs : très au-delà du volume d'une instance (quelques milliers de
  secrets, rechiffrés à chaque modification).

### Clé principale

- 32 octets aléatoires, encodés en base64 standard, fournis par
  `DEPLOYOPS_ENCRYPTION_KEY` ou, de préférence, `DEPLOYOPS_ENCRYPTION_KEY_FILE`
  (fichier `0400`, propriété de l'utilisateur du service).
- Obligatoire pour l'API et le Worker : sans clé valide, le processus ne
  démarre pas.
- Générée par `deployops-api generate-encryption-key` (lecture de
  `crypto/rand`, écriture sur la sortie standard uniquement).
- **Identifiant de clé** : les 8 premiers octets de `SHA-256("deployops-key-id" ‖ clé)`.
  Il n'apprend rien d'utile sur la clé et permet de savoir laquelle a chiffré
  une valeur.

### Format d'un texte chiffré (`bytea`)

```text
version (1 octet = 0x01) ‖ key id (8) ‖ nonce (12) ‖ chiffré + tag GCM (n + 16)
```

Le format est versionné pour pouvoir évoluer sans ambiguïté.

### Données associées (AAD)

Chaque valeur est chiffrée avec un **contexte** authentifié mais non chiffré,
qui la lie à son emplacement, par exemple :

- `git_connection:<id>:access_token`
- `application_env_var:<application_id>:<environment>:<key>`
- `webhook:<application_id>:secret`

Copier un texte chiffré dans une autre ligne ou une autre colonne le rend
indéchiffrable : un accès en écriture à la base ne suffit pas à faire révéler
un secret à un autre endroit (par exemple dans une variable non secrète).

### Rotation

- `DEPLOYOPS_ENCRYPTION_PREVIOUS_KEYS` (ou `_FILE`) liste, séparées par des
  virgules, les anciennes clés **acceptées en déchiffrement seulement**.
- Toute écriture utilise la clé courante.
- Procédure :
  1. générer une nouvelle clé ;
  2. la placer dans `DEPLOYOPS_ENCRYPTION_KEY` et déplacer l'ancienne dans
     `DEPLOYOPS_ENCRYPTION_PREVIOUS_KEYS` ; redémarrer API et Worker ;
  3. exécuter `deployops-api reencrypt` qui rechiffre, ligne par ligne et
     dans des transactions courtes, toutes les valeurs chiffrées avec une
     autre clé que la courante (commande idempotente, relançable) ;
  4. une fois la commande terminée sans erreur, retirer l'ancienne clé et
     redémarrer.
- La commande `reencrypt` est livrée avec les premières tables chiffrées ;
  chaque nouvelle table chiffrée s'y enregistre.

### Frontière du code

- `infrastructure/encryption` fournit un `Keyring` (`Encrypt`, `Decrypt`,
  `NeedsReencryption`). Les use cases le voient à travers une interface
  `Cipher` déclarée de leur côté.
- Les valeurs déchiffrées ne quittent le Worker que vers leur destination
  (Docker, API Git) ; l'API ne renvoie **jamais** un secret déchiffré :
  ses réponses indiquent seulement qu'une valeur existe (`is_set`) et sa
  date de mise à jour.
- Les secrets en mémoire utilisent des types qui se masquent dans les logs
  (`String()`, `LogValue()`), comme `config.Secret`.

### Sauvegarde

Une sauvegarde de la base sans la clé rend les secrets irrécupérables ; une
sauvegarde contenant les deux donne accès à tous les secrets. La clé est donc
sauvegardée **séparément** de la base, avec un niveau de protection au moins
égal (§23). La procédure sera détaillée avec l'installation (phase 6).

## Alternatives écartées

- **Chiffrement par enveloppe (clé de données par ligne chiffrée par la clé
  principale)** : utile avec un KMS externe ou des volumes importants ; ici il
  ajoute une couche sans réduire le travail de rotation, puisque la clé
  principale est locale.
- **`pgcrypto`** : la clé transiterait dans les requêtes SQL et pourrait
  apparaître dans les journaux PostgreSQL.
- **XChaCha20-Poly1305** : nonces de 192 bits plus confortables, mais
  dépendance supplémentaire pour un gain nul à ce volume.

## Conséquences

- La perte de la clé courante et des anciennes clés rend tous les secrets
  irrécupérables : il faut alors les ressaisir.
- Les tests utilisent des clés générées à la volée, jamais de clé fixe réelle.
- Le chiffré d'une même valeur change à chaque écriture : on ne peut pas
  rechercher un secret par égalité (ce n'est pas un besoin).
