# ADR-015 — Gestion des utilisateurs

- **Statut :** Accepté
- **Date :** 2026-12-03
- **Références :** spécification §3.1, §9.2, §18.1, §25 ;
  [ADR-004](ADR-004-authentication.md), [ADR-005](ADR-005-encryption-at-rest.md)

## Contexte

La spécification exige l'authentification **et la gestion des
utilisateurs** (§3.1) : l'Administrator gère les comptes, le Developer gère
applications et déploiements, le Viewer consulte (§9.2). Le critère
d'acceptation « Les rôles Administrator, Developer et Viewer sont
appliqués » (§25) suppose de pouvoir créer ces comptes. Jusqu'ici, seule la
commande `create-admin` créait un compte, l'administrateur initial.

DeployOps n'impose pas de serveur SMTP : un compte ne peut donc pas
dépendre de l'envoi d'un e-mail. Un administrateur ne doit pas non plus
connaître le mot de passe d'un collègue.

## Décision

### Invitation par lien à usage unique

- L'administrateur crée un compte avec une adresse e-mail et un rôle. Le
  compte n'a **pas de mot de passe** (`password_hash` NULL) : il est « en
  attente d'activation » et ne peut pas se connecter.
- La création renvoie, **une seule fois**, un lien d'activation
  `DEPLOYOPS_PUBLIC_URL/set-password#<jeton>`. L'administrateur le
  transmet par le canal de son choix. Le jeton (32 octets aléatoires,
  comme une session) est placé dans le **fragment** : les navigateurs ne
  l'envoient jamais au serveur ni dans l'en-tête `Referer`. La page le
  retire de la barre d'adresse dès son ouverture (`history.replaceState`).
- Seul le SHA-256 du jeton est stocké (`user_password_tokens`), avec son
  objet (`activation` ou `reset`), son auteur, sa date d'expiration
  (**72 heures**) et sa date d'utilisation. Un lien ne sert qu'une fois :
  la consommation est un `UPDATE … WHERE used_at IS NULL` dans la
  transaction qui enregistre le mot de passe.
- Utiliser le lien fixe le mot de passe (même politique que
  `create-admin` : 12 à 128 caractères), active le compte et **révoque
  toutes ses sessions**.
- Un administrateur peut émettre un nouveau lien : d'activation si le
  compte n'est pas activé, de **réinitialisation** sinon. Un nouveau lien
  remplace les liens non utilisés du compte. Pour une réinitialisation,
  l'ancien mot de passe reste valable jusqu'à l'utilisation du lien : un
  lien égaré ne bloque personne. Un compte désactivé ne reçoit pas de
  lien.
- Les deux routes publiques (`POST /auth/password-link/inspect` et
  `POST /auth/password-link`) répondent la même `404` pour un lien
  inconnu, expiré ou déjà utilisé, et sont limitées par adresse IP (même
  débit que la connexion).

### Rôles, désactivation, suppression

- `PATCH /users/{id}` change le rôle et/ou désactive (`disabled_at`) ou
  réactive un compte. **Désactiver révoque toutes les sessions** ; un
  compte désactivé ne peut ni se connecter ni utiliser une session
  existante (`Authenticate` le refuse).
- `DELETE /users/{id}` supprime le compte (sessions et liens en
  cascade) ; les entrées d'audit restent, l'acteur étant mis à NULL
  (contrainte existante).
- Un administrateur ne peut ni changer son propre rôle, ni se désactiver,
  ni se supprimer (`409`) : un autre administrateur doit le faire.
- **Il reste toujours un administrateur actif** (activé et non désactivé).
  Rétrograder, désactiver ou supprimer le dernier renvoie `409`. La
  vérification et la modification se font dans une transaction, sous le
  verrou consultatif de création d'administrateur et avec
  `SELECT … FOR UPDATE` : deux rétrogradations concurrentes ne peuvent pas
  laisser zéro administrateur (testé).

### Mot de passe de l'utilisateur connecté

`PUT /auth/password` exige le mot de passe actuel, applique la politique,
puis révoque toutes les sessions de l'utilisateur **sauf la session
courante**. Les tentatives sont limitées par utilisateur. Un mot de passe
actuel incorrect renvoie `400` sur le champ `current_password`, pas `401`,
pour ne pas déconnecter l'interface.

### Connexion

`Login` traite un compte sans mot de passe comme un compte inconnu
(vérification factice, même durée) et un compte désactivé comme un mot de
passe faux, après vérification : la réponse `401` reste identique dans tous
les cas (ADR-004).

### Autorisation et audit

Toutes les routes `/users` exigent `users:manage` (Administrator
seulement). Le journal d'audit enregistre `user.create`, `user.update`
(rôle, désactivation), `user.delete`, `user.password_link`,
`auth.password_set` et `auth.password_change`, avec l'e-mail et le rôle
concernés ; jamais un jeton, un lien ou un mot de passe.

### Interface

- **Utilisateurs** (administrateurs) : liste des comptes et de leur état,
  invitation, affichage unique du lien avec bouton de copie, changement de
  rôle, lien de réinitialisation, désactivation, suppression confirmée.
  L'état « lien expiré » est calculé par le serveur (`link_expired`).
- **Mon compte** (tous) : identité, rôle, changement de mot de passe.
- **/set-password** (publique) : choix du mot de passe à partir du lien.

## Alternatives écartées

- **Mot de passe initial choisi par l'administrateur** : il connaîtrait le
  secret d'un autre et devrait le transmettre ; aucun moyen de forcer son
  changement sans écran supplémentaire.
- **Envoi du lien par e-mail** : nécessite un SMTP configuré, facultatif
  dans DeployOps. Possible plus tard en réutilisant le canal e-mail des
  notifications ; le lien affiché resterait la solution de repli.
- **Jeton dans la chaîne de requête** : journalisé par les proxys et les
  journaux d'accès, transmis dans `Referer`.
- **Réinitialisation en libre-service (« mot de passe oublié »)** : exige
  l'e-mail et ouvre une surface d'énumération ; l'administrateur émet le
  lien.
- **Suppression logique** : la désactivation couvre le besoin de suspendre
  un accès ; la suppression libère l'adresse e-mail.

## Conséquences

- La migration `00011` rend `password_hash` facultatif, ajoute
  `disabled_at` et la table `user_password_tokens`. Sa descente supprime
  les comptes jamais activés.
- L'administrateur doit transmettre le lien par un canal sûr : qui détient
  le lien pendant 72 heures peut choisir le mot de passe du compte.
- Il n'existe toujours pas de second facteur (risque résiduel de la revue
  de sécurité).
- Tests : domaine et cas d'usage (doubles), PostgreSQL (cycle de vie,
  contraintes, dernier administrateur sous concurrence), API (routes,
  audit, absence de jeton dans le journal), interface (Vitest) et
  navigateur (Playwright : invitation d'un Viewer, activation, droits
  limités, désactivation qui ferme ses sessions).
