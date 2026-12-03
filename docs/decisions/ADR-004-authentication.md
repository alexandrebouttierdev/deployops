# ADR-004 — Authentification, sessions et autorisations

- **Statut :** Accepté
- **Date :** 2026-12-02
- **Références :** spécification §8.1, §9, §18.1, §20, §21.1

## Contexte

La spécification impose une authentification email/mot de passe, un hash
Argon2id, des sessions côté serveur dont l'identifiant est stocké haché, un
cookie `HttpOnly`/`Secure`/`SameSite`, une protection CSRF, une limitation de
débit, l'expiration et la révocation des sessions, trois rôles et une
procédure sécurisée de création de l'administrateur initial. La console React
est servie depuis la même origine que l'API (proxy Vite en développement,
reverse proxy en production).

## Décision

### Mots de passe

- **Argon2id** (`golang.org/x/crypto/argon2`) avec les paramètres recommandés
  par la RFC 9106 (§4, seconde option) : `m = 64 MiB`, `t = 3`, `p = 4`, sel
  aléatoire de 16 octets, condensat de 32 octets.
- Stockage au format PHC : `$argon2id$v=19$m=65536,t=3,p=4$<sel>$<hash>`. Les
  paramètres sont relus depuis la chaîne : ils peuvent évoluer sans invalider
  les hash existants.
- Comparaison en temps constant (`crypto/subtle`).
- Le nombre de calculs Argon2id simultanés est borné (sémaphore) pour qu'une
  rafale de connexions ne sature pas la mémoire (64 MiB par calcul).
- Politique : 12 à 128 caractères à la création. À la connexion, seule la
  longueur maximale (1 024 octets) est contrôlée, pour borner le coût.
- Un email inconnu déclenche quand même une vérification contre un hash
  factice : la durée de réponse ne révèle pas l'existence d'un compte.

### Sessions

- Jeton : 32 octets de `crypto/rand`, encodés en base64url (43 caractères).
  Seul `SHA-256(jeton)` est stocké (`sessions.token_hash`) ; une fuite de la
  base ne permet pas d'usurper une session.
- **Durée absolue** (`DEPLOYOPS_SESSION_TTL`, 7 jours par défaut) fixée à la
  création dans `expires_at`.
- **Expiration d'inactivité** (`DEPLOYOPS_SESSION_IDLE_TIMEOUT`, 12 heures par
  défaut) calculée à partir de `last_seen_at`. `last_seen_at` n'est mis à jour
  qu'au plus une fois par minute pour éviter une écriture par requête.
- **Révocation** : la déconnexion renseigne `revoked_at`. Une révocation de
  toutes les sessions d'un utilisateur est disponible pour la gestion des
  comptes (changement de mot de passe, désactivation).
- **Purge** : une tâche périodique du Worker (`session:purge`, toutes les
  heures, file `low`) supprime les sessions expirées, révoquées ou inactives
  depuis plus d'un jour.

### Cookie

- `HttpOnly`, `Path=/`, `SameSite=Lax`, sans attribut `Domain`.
- `Secure` activé par défaut (`DEPLOYOPS_SESSION_COOKIE_SECURE=true`) ; il
  n'est désactivé qu'en développement HTTP local. Lorsqu'il est actif, le nom
  porte le préfixe `__Host-` (`__Host-deployops_session`), ce qui interdit au
  navigateur d'accepter ce cookie depuis un sous-domaine ou en HTTP.
- `Max-Age` aligné sur la durée absolue de la session.

### CSRF

Défense en profondeur, sans jeton à synchroniser côté client :

1. `http.CrossOriginProtection` (Go ≥ 1.25) sur toutes les routes `/api/v1` :
   toute requête non sûre (`POST`, `PUT`, `PATCH`, `DELETE`) dont
   `Sec-Fetch-Site` ou `Origin` indique une autre origine est rejetée en
   `403 FORBIDDEN`. L'URL publique (`DEPLOYOPS_PUBLIC_URL`) et les origines
   listées dans `DEPLOYOPS_API_TRUSTED_ORIGINS` sont acceptées.
2. Les requêtes non sûres portant un corps doivent être en
   `application/json` : un formulaire HTML intersite ne peut pas produire ce
   type sans pré-vol CORS, que l'API n'autorise pas.
3. `SameSite=Lax` : le cookie n'est pas envoyé sur les sous-requêtes
   intersites non sûres.

Les webhooks Git (phase 2) seront exemptés de ce contrôle et authentifiés par
signature.

### Limitation de débit

- `POST /api/v1/auth/login` : seau à jetons en mémoire par adresse IP cliente
  (10 tentatives, recharge d'une tentative toutes les 6 s) **et** par email
  normalisé (5 tentatives, une toutes les 12 s). Au-delà : `429
  RATE_LIMITED` avec `Retry-After`.
- L'adresse IP est celle de `gin.Context.ClientIP()` : seuls les proxies listés
  dans `DEPLOYOPS_API_TRUSTED_PROXIES` peuvent la fournir.
- En mémoire : la V1 fonctionne sur un seul serveur avec une seule instance
  d'API. Les entrées inactives sont purgées périodiquement.

### Autorisations

- Rôles `administrator`, `developer`, `viewer` (domaine `user`).
- Le domaine `authz` associe chaque **action** (`applications:read`,
  `applications:write`, `deployments:trigger`, `settings:manage`,
  `users:manage`…) aux rôles autorisés. Les use cases appellent
  `authz.Require(principal, action)` ; le middleware HTTP n'assure que
  l'authentification.
- Une session valide dont l'utilisateur a été supprimé est rejetée
  (`ON DELETE CASCADE` supprime d'ailleurs ses sessions).

### Administrateur initial

- Sous-commande `deployops-api create-admin --email <email>`. Le mot de passe
  est lu sur l'entrée standard : saisi sans écho dans un terminal (deux fois),
  ou une ligne lue depuis un tube (`--password-stdin` implicite). Il ne passe
  jamais par les arguments ni l'environnement (visibles via `ps` ou
  `/proc`).
- La commande échoue si un administrateur existe déjà. Les autres comptes
  sont créés depuis la console ([ADR-015](ADR-015-user-management.md)). La vérification et
  l'insertion se font dans une transaction protégée par un verrou consultatif
  PostgreSQL : deux exécutions concurrentes ne créent pas deux comptes.

### Réponses

- `POST /auth/login` : `200` avec l'utilisateur et `Set-Cookie` ;
  `401 UNAUTHORIZED` avec un message unique quel que soit le motif (email
  inconnu ou mot de passe faux).
- `POST /auth/logout` : `204`, révoque la session si elle existe et efface le
  cookie ; idempotent.
- `GET /auth/me` : `200` avec l'utilisateur, ou `401`.
- Aucune réponse ne contient de hash ni de jeton (hormis le cookie).

## Alternatives écartées

- **JWT sans état** : révocation impossible sans liste noire, jeton lisible par
  JavaScript s'il est stocké hors cookie.
- **Jeton CSRF synchronisé** : plus de code client et serveur pour une
  protection équivalente à `Sec-Fetch-Site`/`Origin` + `SameSite` sur des
  navigateurs supportés depuis 2023.
- **Limitation de débit dans Redis** : utile en multi-instances, hors
  périmètre V1 (§27 « Simplicité »).
- **Bcrypt** : écarté par la spécification (Argon2id imposé).

## Conséquences

- Une connexion coûte environ 64 MiB et quelques dizaines de millisecondes de
  CPU : le sémaphore et la limitation de débit protègent l'instance.
- Un redémarrage de l'API réinitialise les compteurs de limitation de débit.
- Le frontend n'a aucun jeton à gérer : il envoie ses requêtes avec
  `credentials: "include"` et en JSON.
- Les clients non navigateurs (scripts) n'envoient ni `Origin` ni
  `Sec-Fetch-Site` et ne sont donc pas bloqués par le contrôle CSRF ; ils
  restent soumis à l'authentification.
