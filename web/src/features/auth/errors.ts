import { ApiError, NETWORK_ERROR } from "@/lib/api/client";

/** Turns a failed login into a message that says what to do next. */
export function loginErrorMessage(error: unknown): string {
  if (!(error instanceof ApiError)) return "La connexion a échoué. Réessayez.";
  switch (error.code) {
    case NETWORK_ERROR:
      return "Le serveur DeployOps ne répond pas. Vérifiez que l'API est démarrée, puis réessayez.";
    case "UNAUTHORIZED":
      return "Adresse e-mail ou mot de passe incorrect.";
    case "RATE_LIMITED":
      return "Trop de tentatives de connexion. Patientez quelques instants avant de réessayer.";
    case "NOT_FOUND":
      return "La connexion n'est pas encore disponible sur ce serveur.";
    default:
      return error.message;
  }
}
