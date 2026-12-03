import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { z } from "zod";
import { roleSchema, type Role } from "@/features/auth/schemas";
import { apiUrl, parseResponse, request } from "@/lib/api/client";

/** An account as listed for administrators (ADR-015). */
export const accountSchema = z.object({
  id: z.uuid(),
  email: z.string(),
  role: roleSchema,
  activated: z.boolean(),
  disabled: z.boolean(),
  disabled_at: z.string().nullable(),
  link_expires_at: z.string().nullable(),
  link_expired: z.boolean(),
  created_at: z.string(),
  updated_at: z.string(),
});
export type Account = z.infer<typeof accountSchema>;

export const linkPurposeSchema = z.enum(["activation", "reset"]);
export type LinkPurpose = z.infer<typeof linkPurposeSchema>;

/** A password link: its URL is shown once, never stored by the server. */
export const passwordLinkSchema = z.object({
  user: accountSchema,
  purpose: linkPurposeSchema,
  url: z.string(),
  expires_at: z.string(),
});
export type PasswordLink = z.infer<typeof passwordLinkSchema>;

const linkInfoSchema = z.object({ email: z.string(), purpose: linkPurposeSchema, expires_at: z.string() });
export type LinkInfo = z.infer<typeof linkInfoSchema>;

/** Shared password policy (internal/domain/user): 12 to 128 characters. */
export const newPasswordSchema = z
  .string()
  .min(12, "12 caractères au moins.")
  .max(128, "128 caractères au plus.")
  .refine((v) => v.trim() !== "", "Le mot de passe ne peut pas être composé uniquement d'espaces.");

export const userKeys = {
  all: ["users"] as const,
  list: () => [...userKeys.all, "list"] as const,
};

export function useAccounts() {
  return useQuery({
    queryKey: userKeys.list(),
    queryFn: async ({ signal }) =>
      parseResponse(z.object({ items: z.array(accountSchema) }), await request(apiUrl("/users"), { signal })).items,
  });
}

function useInvalidate() {
  const queryClient = useQueryClient();
  return () => queryClient.invalidateQueries({ queryKey: userKeys.all });
}

export function useInviteUser() {
  const invalidate = useInvalidate();
  return useMutation({
    mutationFn: async (input: { email: string; role: Role }) =>
      parseResponse(passwordLinkSchema, await request(apiUrl("/users"), { method: "POST", body: input })),
    onSuccess: invalidate,
  });
}

export function useIssueLink(id: string) {
  const invalidate = useInvalidate();
  return useMutation({
    mutationFn: async () =>
      parseResponse(passwordLinkSchema, await request(apiUrl(`/users/${id}/password-link`), { method: "POST" })),
    onSuccess: invalidate,
  });
}

export function useUpdateAccess(id: string) {
  const invalidate = useInvalidate();
  return useMutation({
    mutationFn: async (input: { role?: Role; disabled?: boolean }) =>
      parseResponse(accountSchema, await request(apiUrl(`/users/${id}`), { method: "PATCH", body: input })),
    onSuccess: invalidate,
  });
}

export function useDeleteUser(id: string) {
  const invalidate = useInvalidate();
  return useMutation({
    mutationFn: async () => {
      await request(apiUrl(`/users/${id}`), { method: "DELETE" });
    },
    onSuccess: invalidate,
  });
}

/** Checks the link opened by an invited user (public route). */
export async function inspectLink(token: string, signal?: AbortSignal): Promise<LinkInfo> {
  const data = await request(apiUrl("/auth/password-link/inspect"), { method: "POST", body: { token }, ...(signal ? { signal } : {}) });
  return parseResponse(linkInfoSchema, data);
}

/** Sets the password chosen with a link (public route). */
export async function setPasswordWithLink(token: string, password: string): Promise<void> {
  await request(apiUrl("/auth/password-link"), { method: "POST", body: { token, password } });
}

/** Changes the password of the signed-in user; other sessions end. */
export async function changePassword(input: { current_password: string; new_password: string }): Promise<void> {
  await request(apiUrl("/auth/password"), { method: "PUT", body: input });
}
