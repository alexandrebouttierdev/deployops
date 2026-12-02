# Architecture de déploiement

> Références : spécification §12, §13, §14, §18, §19.
> Ce document distingue l'environnement de développement (disponible) des
> modes d'installation de production (à construire en phase 6).

## Environnement de développement (actuel)

```text
Machine de développement
├── docker compose (compose.yaml)
│   ├── postgres:18.7-alpine   → 127.0.0.1:5432  (volume nommé)
│   └── redis:8.12.0-alpine    → 127.0.0.1:6379  (volume nommé)
├── go run ./cmd/api           → 127.0.0.1:8080
├── go run ./cmd/worker        → santé sur 127.0.0.1:8081
└── pnpm dev (web/)            → 127.0.0.1:5173, proxy /api et /health → :8080
```

Les ports des services de développement sont liés à `127.0.0.1` uniquement.

## Modes d'installation cibles (V1)

### Docker Compose (§19.1)

Services : `api`, `worker`, `web` (ou fichiers statiques servis par l'API),
`postgres`, `redis`, `traefik` selon le mode d'intégration choisi.
Fichiers prévus dans `deployments/compose/`.

### Native Linux (§19.2)

Binaires `/usr/bin/deployops-api` et `/usr/bin/deployops-worker`, unités
systemd dans `deployments/systemd/`, configuration dans `/etc/deployops/`,
données dans `/var/lib/deployops/`.

Les deux modes offrent les mêmes fonctions (§19.3).

## Frontières de privilèges

| Composant | Accès Docker | Justification |
|---|---|---|
| API | Aucun | Ne lance aucune opération longue ni conteneur |
| Worker (contrôleur de déploiement) | Socket Docker de l'hôte | Gestion des projets Compose — privilège élevé, documenté |
| Environnement de build | **Jamais** le socket hôte | Code non fiable (§12.1) : BuildKit rootless non privilégié dédié ([ADR-008](../decisions/ADR-008-build-isolation.md)) |
| Applications déployées | Aucun | Réseaux dédiés, pas de ports hôte sans nécessité |

## Points à décider avant la phase concernée

- Mode d'intégration de Traefik dans chaque mode d'installation (§26.10).
- Stratégie de migration de la base lors des mises à jour (§26.9) : les
  migrations goose pourront être embarquées dans le binaire de l'API
  (voir [ADR-002](../decisions/ADR-002-database-access.md)).
- Reprise après arrêt brutal du Worker ou de la machine (§26.8) : décidée
  dans [ADR-009](../decisions/ADR-009-deployment-pipeline.md)
  (réconciliation toutes les 2 minutes).
