# ADR-012 — Analyses de sécurité, rapports, SBOM et Security Gate

- **Statut :** Accepté
- **Date :** 2026-12-02
- **Références :** spécification §12, §15, §18.3, §26.2, §26.7 ;
  [ADR-008](ADR-008-build-isolation.md), [ADR-009](ADR-009-deployment-pipeline.md)

## Contexte

L'étape `scan` du pipeline (ADR-009) doit exécuter les scanners prévus
(§15.1), conserver leurs résultats et la politique appliquée, produire une
SBOM et pouvoir bloquer un déploiement sans divulguer de secret (§15.3,
§15.4). La spécification demande de fixer le stockage des rapports
volumineux (§26.2).

## Décision

### Scanners et exécution contrôlée

Chaque scanner tourne dans **son propre conteneur, image épinglée**, lancé
par le Worker avec le CLI Docker :

| Scanner | Image | Cible | Réseau |
|---|---|---|---|
| Semgrep | `semgrep/semgrep:1.185.0` | sources | oui (règles du registre) |
| Gitleaks | `zricethezav/gitleaks:v8.30.1` | sources | **non** |
| Hadolint | `hadolint/hadolint:v2.15.1` | Dockerfile | **non** |
| Trivy | `aquasec/trivy:0.76.2` | dépendances des sources, puis image | oui (base de vulnérabilités) |
| Grype | `anchore/grype:v0.121.3` | image | oui (base de vulnérabilités) |
| Syft | `anchore/syft:v1.57.1` | image (SBOM) | **non** |

- Aucun scanner n'a accès au socket Docker : l'image construite est
  exportée (`docker save`) dans le répertoire de travail et montée **en
  lecture seule**, comme les sources.
- Conteneurs `--cap-drop ALL`, `no-new-privileges`, système de fichiers en
  lecture seule (seuls le répertoire de sortie et le cache sont
  inscriptibles), mémoire, CPU et PID limités, utilisateur non root ;
  `--network none` pour les scanners qui n'en ont pas besoin. Un conteneur
  dont le délai expire est supprimé (`docker rm -f`).
- Les bases de vulnérabilités de Trivy et Grype sont dans
  `DEPLOYOPS_DATA_DIR/scan-cache/<scanner>` : téléchargées au premier usage
  puis réutilisées.
- Derrière un proxy TLS d'entreprise, `DEPLOYOPS_SCAN_CA_FILE` monte un
  bundle d'autorités en lecture seule dans les scanners (`SSL_CERT_FILE`).
- Les analyses ont lieu dans la section sérialisée du build (ADR-008) : une
  seule à la fois, ce qui évite aussi les mises à jour concurrentes des
  bases. Délai total `DEPLOYOPS_SCAN_TIMEOUT` (10 min par défaut).
- Semgrep utilise `DEPLOYOPS_SEMGREP_CONFIG` (défaut `p/default`, registre
  Semgrep) ; un fichier de règles local peut le remplacer (installations
  sans accès à Internet, tests).

Un scanner qui échoue (image absente, base inaccessible, délai) produit un
résultat `failed` avec une raison ; il ne fait pas échouer l'étape à lui
seul (voir Security Gate).

### Résultats normalisés et rapports (§15.4, §26.2)

Chaque sortie JSON est convertie en **constats normalisés** :

| Champ | Contenu |
|---|---|
| `category` | `vulnerability`, `secret`, `code`, `misconfiguration` |
| `severity` | `critical`, `high`, `medium`, `low`, `info` |
| `rule_id` | identifiant (CVE, GHSA, règle Semgrep, code Hadolint, règle Gitleaks) |
| `title` | description courte |
| `component`, `version`, `fixed_version` | paquet concerné et correctif |
| `location` | fichier et ligne (sources) |
| `reference` | lien de référence ou de correction |

Correspondances : Semgrep `ERROR`/`WARNING`/`INFO` → `high`/`medium`/`low` ;
Hadolint `error`/`warning`/`info`/`style` → `medium`/`low`/`info`/`info` ;
Gitleaks → `critical`, catégorie `secret`.

Stockage :

- **Résumé par scanner** (`security_scans`) : outil, version (tag de
  l'image), dates, statut, compte par sévérité, raison d'échec.
- **Constats** (`security_findings`) : au plus 1 000 par scanner et par
  déploiement (les plus graves d'abord) ; le résumé garde les comptes exacts.
- **SBOM** : CycloneDX JSON produit par Syft, fichier
  `DEPLOYOPS_DATA_DIR/reports/<déploiement>/sbom.cdx.json` (`0640`),
  référencé en base et téléchargeable par l'API.
- **Les sorties brutes des scanners ne sont pas conservées** : elles peuvent
  contenir des extraits de code ou des secrets. Gitleaks tourne avec
  `--redact` et DeployOps ne lit ni `Secret` ni `Match` ; un constat de
  secret ne garde que la règle, le fichier et la ligne.
- Les vulnérabilités trouvées à la fois par Trivy et Grype sont
  **dédupliquées** (identifiant, composant, version) pour l'évaluation.

Rétention (§26.7) : constats et SBOM suivent la rétention des logs
(`DEPLOYOPS_LOG_RETENTION`, 90 jours) ; résumés et résultat du Security
Gate sont conservés avec le déploiement.

### Security Gate (§15.3)

**Politique par application** (`security_policies`), valeurs par défaut
quand aucune n'est enregistrée :

| Réglage | Défaut |
|---|---|
| `mode` : `enforce` (bloquant) ou `inform` (informatif) | `enforce` |
| `scanners` : scanners exécutés | les six |
| `required_scanners` : leur échec est une violation | aucun |
| `max_findings` : nombre maximal par sévérité (absent : illimité) | `critical: 0` |
| `block_on_secrets` | vrai |

Évaluation, sur les constats dédupliqués :

- violation si le nombre de constats d'une sévérité (secrets exclus)
  dépasse son maximum ;
- violation si un secret est détecté et `block_on_secrets` ;
- violation si un scanner requis a échoué ; avertissement si un scanner non
  requis a échoué.

Résultat : `failed` (violations en mode `enforce`), `warning` (violations
en mode `inform`, ou seulement des avertissements), `passed` sinon.
`failed` fait passer le déploiement à **`blocked`** avec une raison lisible
(« 2 vulnérabilités critiques (maximum 0) ; secret détecté : règle
aws-access-token dans config/prod.env:3 ») — jamais la valeur d'un secret.

La politique appliquée est copiée sur le déploiement avec le résultat. Un
redéploiement réutilise une image déjà analysée et n'est pas réévalué.

## Conséquences

- Le Worker doit pouvoir tirer les six images et joindre les bases de
  vulnérabilités (ou disposer d'un miroir) ; sinon les scanners concernés
  échouent et le Security Gate l'indique.
- L'analyse allonge chaque déploiement (le premier, surtout, télécharge les
  bases). La somme des délais build + analyse + déploiement reste sous la
  limite de 45 min de la tâche.
- Un faux positif bloquant se traite par la politique (mode `inform`,
  seuils), pas par une exception par constat (évolution possible).
