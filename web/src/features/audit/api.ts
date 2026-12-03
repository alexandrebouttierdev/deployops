import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { z } from "zod";
import { apiUrl, parseResponse, request } from "@/lib/api/client";

const entrySchema = z.object({
  id: z.number(),
  occurred_at: z.string(),
  actor_id: z.string().nullable(),
  actor_email: z.string(),
  action: z.string(),
  resource_type: z.string(),
  resource_id: z.string(),
  outcome: z.enum(["success", "denied", "failure"]),
  status_code: z.number(),
  client_ip: z.string(),
  request_id: z.string(),
  details: z.record(z.string(), z.string()),
});
export type AuditEntry = z.infer<typeof entrySchema>;

export const OUTCOME_LABELS: Record<AuditEntry["outcome"], string> = {
  success: "Réussie",
  denied: "Refusée",
  failure: "Échouée",
};

/** Human labels of the audited actions (fallback: the raw action). */
export const ACTION_LABELS: Record<string, string> = {
  "auth.login": "Connexion",
  "auth.logout": "Déconnexion",
  "auth.password_change": "Mot de passe changé",
  "auth.password_set": "Mot de passe choisi avec un lien",
  "user.create": "Utilisateur invité",
  "user.update": "Accès d'un utilisateur modifié",
  "user.delete": "Utilisateur supprimé",
  "user.password_link": "Lien de mot de passe créé",
  "git_connection.create": "Connexion Git ajoutée",
  "git_connection.update": "Connexion Git renommée",
  "git_connection.delete": "Connexion Git supprimée",
  "git_connection.token_replace": "Jeton Git remplacé",
  "git_connection.verify": "Connexion Git vérifiée",
  "application.create": "Application créée",
  "application.update": "Application modifiée",
  "application.delete": "Application supprimée",
  "webhook.secret_rotate": "Secret de webhook régénéré",
  "environment.put": "Environnement configuré",
  "environment.delete": "Environnement retiré",
  "variable.set": "Variable enregistrée",
  "variable.delete": "Variable supprimée",
  "security_policy.update": "Politique de sécurité modifiée",
  "deployment.trigger": "Déploiement lancé",
  "deployment.cancel": "Déploiement annulé",
  "deployment.redeploy": "Redéploiement",
  "domain.create": "Domaine ajouté",
  "domain.update": "Domaine modifié",
  "domain.delete": "Domaine supprimé",
  "domain.set_primary": "Domaine principal changé",
  "domain.certificate_request": "Certificat demandé",
  "dns_provider.create": "Fournisseur DNS ajouté",
  "dns_provider.update": "Fournisseur DNS modifié",
  "dns_provider.delete": "Fournisseur DNS supprimé",
  "dns_provider.verify": "Fournisseur DNS vérifié",
  "notification_channel.create": "Canal de notification ajouté",
  "notification_channel.update": "Canal de notification modifié",
  "notification_channel.delete": "Canal de notification supprimé",
  "notification_channel.test": "Notification de test",
};

export const ACTION_FILTERS: { value: string; label: string }[] = [
  { value: "", label: "Toutes les actions" },
  { value: "auth", label: "Connexions" },
  { value: "user", label: "Utilisateurs" },
  { value: "application", label: "Applications" },
  { value: "environment", label: "Environnements" },
  { value: "variable", label: "Variables" },
  { value: "deployment", label: "Déploiements" },
  { value: "domain", label: "Domaines" },
  { value: "dns_provider", label: "Fournisseurs DNS" },
  { value: "git_connection", label: "Connexions Git" },
  { value: "security_policy", label: "Politiques de sécurité" },
  { value: "notification_channel", label: "Notifications" },
];

export const AUDIT_PAGE = 50;

export function useAuditLog(action: string, page: number) {
  return useQuery({
    queryKey: ["audit-logs", action, page],
    placeholderData: keepPreviousData,
    queryFn: async ({ signal }) => {
      const q = new URLSearchParams({ page: String(page), per_page: String(AUDIT_PAGE) });
      if (action) q.set("action", action);
      return parseResponse(
        z.object({ items: z.array(entrySchema), page: z.number(), per_page: z.number(), total: z.number() }),
        await request(apiUrl(`/audit-logs?${q.toString()}`), { signal }),
      );
    },
  });
}
