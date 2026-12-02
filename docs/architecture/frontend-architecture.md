# Architecture frontend

> Référence : spécification §6.

## Stack

| Besoin | Choix |
|---|---|
| Build et dev server | Vite |
| Langage | TypeScript (`strict`) |
| Routage | React Router |
| Données distantes | TanStack Query |
| Formulaires | React Hook Form + Zod (`@hookform/resolvers`) |
| Composants | shadcn/ui (Radix UI + Tailwind CSS), code versionné dans le dépôt |
| Tests | Vitest + Testing Library |
| Lint | ESLint (configuration flat, règles TypeScript et React Hooks) |
| Gestionnaire de paquets | pnpm 12 (version fixée par `packageManager`) |

## Dépendances

- Versions exactes dans `package.json` et `pnpm-lock.yaml` versionné.
- La politique `minimumReleaseAge` de pnpm (version publiée depuis au moins un
  jour) est respectée : aucune exception n'est ajoutée dans le dépôt. Une
  version trop récente est remplacée par la précédente.
- TypeScript 6.0 : typescript-eslint ne prend pas encore en charge TypeScript 7.

## Identité visuelle

| Élément | Choix |
|---|---|
| Typographie | IBM Plex Sans (interface), IBM Plex Mono (données techniques uniquement), auto-hébergées via `@fontsource` |
| Couleurs | Encre `#15232A` (navigation), papier `#F4F6F5`, surfaces blanches, accent pétrole `#0B6E69`, ambre et rouge réservés aux états |
| Élément signature | La piste du pipeline (`PipelineTrack`) : étapes numérotées d'un déploiement, animée une seule fois sur la page de connexion |
| Accessibilité | Focus visible, lien d'évitement, états jamais signalés par la seule couleur, animation désactivée si `prefers-reduced-motion` |

## Organisation

```text
web/src/
  app/            Point d'entrée : providers (QueryClient, Router), routes
  components/
    ui/           Composants shadcn/ui (primitives accessibles, personnalisées)
    layout/       Layout principal, navigation latérale, en-tête
  features/       Code par domaine fonctionnel (auth, applications, settings…)
    <feature>/    api.ts (appels), schemas.ts (Zod), composants propres
  pages/          Composants de route, minces : composent les features
  lib/
    api/          Client HTTP centralisé, ApiError
    env.ts        Variables d'environnement validées par Zod
  test/           Configuration et utilitaires de test
```

Règle : une page ne fait pas d'appel `fetch` directement ; elle passe par
`features/<x>/api.ts`, qui s'appuie sur le client centralisé.

## Appels API

- Un client unique (`lib/api/client.ts`) basé sur `fetch` :
  - préfixe `VITE_API_BASE_URL` (par défaut `/api/v1`, proxifié par Vite en dev) ;
  - `credentials: "include"` pour le cookie de session ;
  - en-têtes JSON ; corps typés.
- Toute réponse non 2xx est convertie en `ApiError` à partir du format normalisé
  `{"error":{"code","message","details"}}`. Une réponse illisible ou une erreur
  réseau produit une `ApiError` avec un code dédié (`NETWORK_ERROR`,
  `INVALID_RESPONSE`).
- TanStack Query ne relance pas les erreurs 4xx.

## Session (ADR-004)

- `features/auth/session.ts` : la requête `["auth","me"]` (`GET /auth/me`)
  porte l'utilisateur courant ; `null` signifie « pas de session ».
- `RequireAuth` enveloppe toutes les routes sauf `/login` : état de chargement,
  écran de nouvelle tentative si l'API est injoignable, sinon redirection vers
  `/login?next=<page>`. Après une déconnexion volontaire, `next` est omis.
- Toute requête ou mutation renvoyant `401 UNAUTHORIZED` (session expirée ou
  révoquée) vide le cache via `setSignedOut` (`QueryCache`/`MutationCache`) ;
  le garde redirige alors. La mutation de connexion est exclue (`meta.signIn`).
- `next` est filtré par `safeNextPath` (chemin relatif uniquement) pour
  empêcher toute redirection ouverte.
- `can(user, permission)` adapte l'interface aux permissions renvoyées par
  l'API ; il ne remplace jamais le contrôle du backend.

## Variables d'environnement

Seules les variables `VITE_*` sont exposées au navigateur. Elles sont validées
au démarrage par un schéma Zod (`lib/env.ts`). Aucun secret ne doit y figurer :
tout ce qui est embarqué dans le bundle est public.

## Sécurité côté interface

- Aucune logique d'autorisation n'est considérée comme fiable côté client ; le
  backend vérifie toujours.
- Les secrets ne sont jamais réaffichés après enregistrement (§6.3).
- Pas de stockage de jeton dans `localStorage` : la session repose sur un cookie
  `HttpOnly`.

## UX (§6.3)

États de chargement, erreur, vide et succès explicites ; navigation clavier ;
contrastes suffisants ; confirmation des actions destructrices ; interface
pensée pour le desktop mais responsive.
