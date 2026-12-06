# Revue de sécurité

- **Date :** 2026-12-02 (phase 6)
- **Périmètre :** API, Worker, interface web, pipeline de build et de
  déploiement, Traefik, dépendances Go et npm, historique Git.
- **Référence :** spécification §18 ; ADR-004 à ADR-012.
- **Suite :** [second audit du 2026-12-06](second-audit.md).

## Outils exécutés

| Outil | Cible | Résultat |
|---|---|---|
| `govulncheck` v1.9.0 | module Go (code atteignable) | 33 vulnérabilités atteignables de la bibliothèque standard Go 1.26.0 et 1 de `quic-go` v0.59.0 → **corrigées** (Go 1.26.11, quic-go v0.59.1) ; 0 restante |
| `govulncheck` (non atteignable) | `golang.org/x/crypto` v0.58.0 | GO-2026-5932, corrigée seulement dans un commit non publié ; aucun chemin d'appel depuis DeployOps → suivie, mise à jour à la prochaine version publiée |
| Gitleaks v8.30.1 | tout l'historique Git | aucun secret ; 4 faux positifs (tags d'image `deployops/<slug>:<sha12>-<id8>` des tests) exclus par `.gitleaks.toml`, exception limitée à ce format |
| `pnpm audit` | dépendances frontend | aucune vulnérabilité connue |
| Analyses DeployOps (ADR-012) | images construites | couvertes par le Security Gate de chaque application |

Ces contrôles sont rejoués par la CI (job « Sécurité du dépôt »).

## Constats corrigés pendant la revue

1. **Toolchain Go vulnérable** : `go 1.26.0` dans `go.mod` (utilisé aussi par
   la CI) exposait 33 vulnérabilités atteignables de la bibliothèque
   standard (`net/http`, `crypto/x509`, `crypto/tls`…). Passage à
   Go 1.26.11 et à quic-go v0.59.1.
2. **Le dépôt analysé pouvait désactiver sa propre détection de secrets** :
   Gitleaks lit le `.gitleaks.toml` et le `.gitleaksignore` du répertoire
   analysé et honore les commentaires `gitleaks:allow`. Un dépôt pouvait
   donc faire passer un secret sous le Security Gate. DeployOps impose
   désormais la configuration par défaut de Gitleaks, ignore
   `gitleaks:allow` et retire le `.gitleaksignore` de sa copie de travail
   avant l'analyse ; le test réel (`make test-docker`) vérifie les trois
   tentatives. Semgrep honore encore `nosemgrep` et `.semgrepignore` (voir
   risques résiduels).
3. **En-têtes de sécurité et CORS** absents : ajoutés (§18.1).
4. **Rotation de clé incomplète** : `reencrypt` ignorait les jetons DNS, les
   clés privées des certificats et des comptes ACME et les secrets de
   notification ; ils seraient devenus illisibles au retrait de l'ancienne
   clé. Toutes les colonnes chiffrées sont désormais couvertes (test
   d'intégration), et `verify-secrets` contrôle la clé avant chaque
   sauvegarde et après chaque restauration (ADR-014).

## §18.1 Protection de l'API

| Exigence | Mise en œuvre | Statut |
|---|---|---|
| HTTPS obligatoire en production | Traefik termine TLS ; cookie `__Host-` + `Secure` (ADR-004) ; HSTS émis quand `DEPLOYOPS_PUBLIC_URL` est en HTTPS | ✔ |
| Validation stricte des entrées | JSON strict (champs inconnus refusés, 1 MiB), validation de domaine pour chaque ressource, contraintes SQL de dernier recours | ✔ |
| Protection CSRF | `http.CrossOriginProtection` + corps JSON obligatoire + `SameSite=Lax` | ✔ |
| Limitation de débit | connexion (IP et e-mail), liens de mot de passe (IP), changement de mot de passe (utilisateur), webhooks (IP) | ✔ |
| CORS restrictif | aucun en-tête CORS sauf pour les origines de confiance ; prévols des autres origines refusés (403) | ✔ (phase 6) |
| En-têtes de sécurité | `Content-Security-Policy` (API : rien d'exécutable ; interface : `self`), `X-Frame-Options: DENY`, `nosniff`, `Referrer-Policy`, `Cross-Origin-*-Policy`, `Permissions-Policy`, `Cache-Control: no-store` sur l'API | ✔ (phase 6) |
| Contrôle d'accès côté serveur | politique `domain/authz`, vérifiée dans chaque cas d'usage ; rôles testés de bout en bout avec un compte Viewer (ADR-015) | ✔ |
| Gestion des comptes | invitation par lien à usage unique (jeton dans le fragment, seul son SHA-256 stocké, 72 h), désactivation et changement de mot de passe qui ferment les sessions, dernier administrateur protégé sous verrou (ADR-015) | ✔ (phase 6) |
| Gestion propre des erreurs | messages normalisés, cause seulement dans les logs, identifiant de corrélation | ✔ |
| Injections SQL | requêtes paramétrées (sqlc) | ✔ |
| Signatures webhook | HMAC-SHA256 / jeton GitLab, comparaison en temps constant, déduplication | ✔ |

## §18.2 Secrets

| Exigence | Mise en œuvre | Statut |
|---|---|---|
| Chiffrement au repos (Git, Cloudflare, notifications, variables) | AES-256-GCM, contexte lié à la ressource (ADR-005) | ✔ |
| Clé fournie par configuration sécurisée | `DEPLOYOPS_ENCRYPTION_KEY_FILE`, rotation `deployops-api reencrypt` | ✔ |
| Aucun secret dans le dépôt, les logs, les réponses | masquage des logs de déploiement, valeurs secrètes jamais renvoyées, Gitleaks en CI, rapports de scan sans valeur de secret | ✔ |
| Permissions minimales sur les fichiers | clés privées TLS `0600`, SBOM `0640`, répertoires `0750` | ✔ |

## §18.3 Docker

| Exigence | Mise en œuvre | Statut |
|---|---|---|
| Socket Docker jamais exposé | seul le Worker y accède localement ; ni Traefik, ni builds, ni scanners | ✔ |
| Builds non fiables sans socket | BuildKit rootless dédié, non privilégié (ADR-008) | ✔ |
| Séparation build / déploiement | builder séparé du Worker | ✔ |
| Limiter capacités et privilèges des applications | `no-new-privileges`, journaux bornés, aucun port publié | ⚠ partiel |
| Pas d'application en root | dépend de l'image de l'utilisateur ; Hadolint (DL3002) le signale | ⚠ résiduel |
| Images de base épinglées | toutes les images de DeployOps épinglées (version, et digest pour les images de livraison) | ✔ |

## §18.4 Traefik

| Exigence | Mise en œuvre | Statut |
|---|---|---|
| API et dashboard désactivés ou protégés | dashboard désactivé, API sur un entrypoint privé jamais publié | ✔ |
| Configuration générée uniquement par DeployOps | validation stricte, écriture atomique, réconciliation (ADR-010) | ✔ |
| Aucun secret dans les labels ou fichiers | pas de provider Docker ; certificats référencés par chemin | ✔ |
| Permissions ACME | clés `0600`, compte ACME chiffré en base | ✔ |
| Réseaux dédiés, exposition minimale | Traefik rattaché au réseau de chaque environnement, pas de réseau partagé entre applications | ✔ |
| En-têtes de transfert de confiance | `X-Forwarded-*` conservés seulement depuis l'adresse fixe de `cloudflared` (mode Cloudflare Tunnel), remplacés pour tout autre client ; adresses dynamiques du réseau `edge` hors des adresses fixes (`ip_range`) ; testé par `make test-install` (ADR-016) | ✔ |

## Risques résiduels et recommandations

1. **Applications en root** : DeployOps ne force pas d'utilisateur ni de
   retrait de capacités (cela casserait des images courantes comme nginx).
   Recommandation : `USER` non root dans les Dockerfile ; une option
   `cap_drop: ALL` par application est une évolution possible.
2. **Accès du Worker au socket Docker** : équivalent à root sur l'hôte. Il
   faut traiter l'hôte du Worker comme sensible (documenté dans les guides
   d'installation).
3. **Authentification à un facteur** : pas de 2FA en V1 ; rate limiting et
   Argon2id limitent l'attaque par mot de passe. Les liens d'activation et
   de réinitialisation sont transmis par l'administrateur : qui en détient
   un pendant sa validité (72 h, un seul usage) choisit le mot de passe du
   compte.
4. **Bases de vulnérabilités en ligne** : sans accès réseau, Trivy et Grype
   échouent (signalé par le Security Gate) ; prévoir un miroir.
5. **Exclusions Semgrep du dépôt** : `nosemgrep` et `.semgrepignore` restent
   honorés (annotations de l'auteur du code) ; le Security Gate porte sur
   les dépendances, l'image et les secrets, que le dépôt ne peut plus
   masquer.
6. **Destinations des notifications** : les URL Gotify et webhook sont
   choisies par les administrateurs ; DeployOps peut donc émettre des
   requêtes vers le réseau de l'hôte (pas de filtrage des adresses
   privées, utile pour un Gotify interne). Les redirections ne sont pas
   suivies, HTTPS est exigé hors tests et les erreurs n'exposent ni URL ni
   jeton (ADR-013).
7. **Image de livraison** : les plugins buildx et Compose de l'image
   `docker:cli` embarquent deux dépendances vulnérables non atteignables
   dans l'usage de DeployOps (extraction tar, analyse HTML) ; elles sont
   listées et justifiées dans `.trivyignore` avec une date de réexamen.
   Les conteneurs DeployOps tournent sous l'UID 10001, en lecture seule,
   sans capacité ; l'API n'a ni socket Docker ni accès en écriture aux
   données. Les archives de sauvegarde ne contiennent pas la clé de
   chiffrement (ADR-014).
