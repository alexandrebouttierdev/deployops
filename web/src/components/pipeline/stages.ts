/** Standard deployment pipeline stages, condensed from specification §11.1. */
export const PIPELINE_STAGES = [
  { id: "source", label: "Récupération du commit" },
  { id: "build", label: "Build de l'image" },
  { id: "scan", label: "Analyse de sécurité" },
  { id: "gate", label: "Security Gate" },
  { id: "deploy", label: "Déploiement Compose" },
  { id: "verify", label: "Vérification de santé" },
] as const;
