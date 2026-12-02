import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { z } from "zod";
import { environmentSchema, type EnvironmentName } from "@/features/applications/api";
import { apiUrl, parseResponse, request } from "@/lib/api/client";

export const tlsModeSchema = z.enum(["none", "http01", "dns01"]);
export type TLSMode = z.infer<typeof tlsModeSchema>;

export const TLS_LABELS: Record<TLSMode, string> = {
  none: "HTTP seulement",
  http01: "Let's Encrypt (HTTP-01)",
  dns01: "Let's Encrypt (DNS-01, Cloudflare)",
};

const dnsStatusSchema = z.enum(["unknown", "ok", "mismatch", "unresolved", "error"]);
export type DNSStatus = z.infer<typeof dnsStatusSchema>;

export const DNS_STATUS_LABELS: Record<DNSStatus, string> = {
  unknown: "DNS non vérifié",
  ok: "DNS correct",
  mismatch: "DNS vers une autre adresse",
  unresolved: "DNS introuvable",
  error: "DNS en erreur",
};

const certificateSchema = z.object({
  status: z.enum(["pending", "valid", "failed"]),
  not_before: z.string().nullable(),
  not_after: z.string().nullable(),
  issuer: z.string(),
  last_error: z.string(),
  next_attempt_at: z.string().nullable(),
});
export type Certificate = z.infer<typeof certificateSchema>;

const domainSchema = z.object({
  id: z.uuid(),
  application_id: z.uuid(),
  environment: environmentSchema,
  hostname: z.string(),
  target_port: z.number().int(),
  tls: tlsModeSchema,
  redirect_https: z.boolean(),
  is_primary: z.boolean(),
  redirect_to_primary: z.boolean(),
  dns_provider_id: z.uuid().nullable(),
  manage_dns: z.boolean(),
  dns: z.object({ status: dnsStatusSchema, detail: z.string(), checked_at: z.string().nullable() }),
  certificate: certificateSchema.nullable(),
  created_at: z.string(),
  updated_at: z.string(),
});
export type Domain = z.infer<typeof domainSchema>;

const dnsProviderSchema = z.object({
  id: z.uuid(),
  kind: z.literal("cloudflare"),
  name: z.string(),
  status: z.enum(["active", "invalid"]),
  last_error: z.string(),
  last_verified_at: z.string().nullable(),
  created_at: z.string(),
});
export type DNSProvider = z.infer<typeof dnsProviderSchema>;

export const domainKeys = {
  all: ["domains"] as const,
  list: (appId: string) => [...domainKeys.all, appId] as const,
};
export const dnsProviderKeys = { all: ["dns-providers"] as const };

/** Settings of a domain; the hostname is only sent on creation. */
export interface DomainSettings {
  target_port: number;
  tls: TLSMode;
  redirect_https: boolean;
  redirect_to_primary: boolean;
  dns_provider_id: string | null;
  manage_dns: boolean;
}

const hasPendingWork = (d: Domain) =>
  d.certificate?.status === "pending" || (d.tls !== "none" && d.certificate === null);

export function useDomains(appId: string) {
  return useQuery({
    queryKey: domainKeys.list(appId),
    queryFn: async ({ signal }) =>
      parseResponse(z.object({ items: z.array(domainSchema) }), await request(apiUrl(`/applications/${appId}/domains`), { signal }))
        .items,
    // Certificates are issued in the background: refresh while pending.
    refetchInterval: (query) => (query.state.data?.some(hasPendingWork) ? 5000 : false),
  });
}

function useDomainMutation<T>(appId: string, fn: (input: T) => Promise<unknown>) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: fn,
    onSuccess: () => queryClient.invalidateQueries({ queryKey: domainKeys.list(appId) }),
  });
}

/** Mutation without input (actions on one domain). */
function useDomainCommand(appId: string, fn: () => Promise<unknown>) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: fn,
    onSuccess: () => queryClient.invalidateQueries({ queryKey: domainKeys.list(appId) }),
  });
}

export function useCreateDomain(appId: string, env: EnvironmentName) {
  return useDomainMutation(appId, async (input: DomainSettings & { hostname: string }) =>
    parseResponse(
      domainSchema,
      await request(apiUrl(`/applications/${appId}/environments/${env}/domains`), { method: "POST", body: input }),
    ),
  );
}

export function useUpdateDomain(appId: string, id: string) {
  return useDomainMutation(appId, async (input: DomainSettings) =>
    parseResponse(domainSchema, await request(apiUrl(`/domains/${id}`), { method: "PATCH", body: input })),
  );
}

export function useDomainAction(appId: string, id: string, action: "primary" | "dns-check" | "certificate") {
  return useDomainCommand(appId, async () =>
    parseResponse(domainSchema, await request(apiUrl(`/domains/${id}/${action}`), { method: "POST" })),
  );
}

export function useDeleteDomain(appId: string, id: string) {
  return useDomainCommand(appId, async () => {
    await request(apiUrl(`/domains/${id}`), { method: "DELETE" });
  });
}

export function useDNSProviders(enabled = true) {
  return useQuery({
    queryKey: dnsProviderKeys.all,
    enabled,
    queryFn: async ({ signal }) =>
      parseResponse(z.object({ items: z.array(dnsProviderSchema) }), await request(apiUrl("/dns-providers"), { signal })).items,
  });
}

function useProviderMutation<T>(fn: (input: T) => Promise<unknown>) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: fn,
    onSuccess: () => queryClient.invalidateQueries({ queryKey: dnsProviderKeys.all }),
  });
}

function useProviderCommand(fn: () => Promise<unknown>) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: fn,
    onSuccess: () => queryClient.invalidateQueries({ queryKey: dnsProviderKeys.all }),
  });
}

export function useCreateDNSProvider() {
  return useProviderMutation(async (input: { name: string; token: string }) =>
    parseResponse(dnsProviderSchema, await request(apiUrl("/dns-providers"), { method: "POST", body: input })),
  );
}

export function useUpdateDNSProvider(id: string) {
  return useProviderMutation(async (input: { name?: string; token?: string }) =>
    parseResponse(dnsProviderSchema, await request(apiUrl(`/dns-providers/${id}`), { method: "PATCH", body: input })),
  );
}

export function useVerifyDNSProvider(id: string) {
  return useProviderCommand(async () =>
    parseResponse(dnsProviderSchema, await request(apiUrl(`/dns-providers/${id}/verify`), { method: "POST" })),
  );
}

export function useDeleteDNSProvider(id: string) {
  return useProviderCommand(async () => {
    await request(apiUrl(`/dns-providers/${id}`), { method: "DELETE" });
  });
}

/**
 * Converts what a user types into the hostname the API expects:
 * lowercase, no trailing dot, internationalized names in punycode.
 */
export function toASCIIHostname(input: string): string {
  const h = input.trim().toLowerCase().replace(/\.$/, "");
  const wildcard = h.startsWith("*.");
  const base = wildcard ? h.slice(2) : h;
  try {
    const ascii = new URL(`http://${base}`).hostname;
    return wildcard ? `*.${ascii}` : ascii;
  } catch {
    return h;
  }
}

/** Days until a date, rounded down (negative once past). */
export function daysUntil(iso: string, now = Date.now()): number {
  return Math.floor((new Date(iso).getTime() - now) / 86_400_000);
}
