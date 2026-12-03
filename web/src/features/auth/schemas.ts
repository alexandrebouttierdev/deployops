import { z } from "zod";

export const loginSchema = z.object({
  email: z.string().trim().min(1, "Saisissez votre adresse e-mail.").pipe(z.email("Cette adresse e-mail n'est pas valide.")),
  password: z.string().min(1, "Saisissez votre mot de passe."),
});

export type LoginInput = z.infer<typeof loginSchema>;

export const roleSchema = z.enum(["administrator", "developer", "viewer"]);
export type Role = z.infer<typeof roleSchema>;

/** Response of POST /auth/login and GET /auth/me (api/openapi.yaml). */
export const currentUserSchema = z.object({
  user: z.object({
    id: z.uuid(),
    email: z.string(),
    role: roleSchema,
    created_at: z.iso.datetime({ offset: true }),
  }),
  // Unknown permissions from a newer server are kept as plain strings.
  permissions: z.array(z.string()),
  session: z.object({ expires_at: z.iso.datetime({ offset: true }) }),
});

export type CurrentUser = z.infer<typeof currentUserSchema>;

export type Permission =
  | "applications:read"
  | "applications:write"
  | "deployments:read"
  | "deployments:trigger"
  | "domains:write"
  | "git_connections:read"
  | "git_connections:manage"
  | "settings:read"
  | "settings:manage"
  | "users:manage"
  | "audit:read";

/** Hides what the user cannot do; the backend still checks every request. */
export function can(user: CurrentUser | null | undefined, permission: Permission): boolean {
  return user?.permissions.includes(permission) ?? false;
}

export const ROLE_LABELS: Record<Role, string> = {
  administrator: "Administrateur",
  developer: "Développeur",
  viewer: "Lecteur",
};

/** What each role may do (internal/domain/authz). */
export const ROLE_HINTS: Record<Role, string> = {
  administrator: "Tout, y compris les utilisateurs, les paramètres et les connexions Git.",
  developer: "Applications, variables, domaines et déploiements.",
  viewer: "Consultation seule.",
};
