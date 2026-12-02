import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { z } from "zod";
import { apiUrl, parseResponse, request } from "@/lib/api/client";

export const scannerSchema = z.enum(["gitleaks", "hadolint", "semgrep", "trivy", "grype", "syft"]);
export type ScannerName = z.infer<typeof scannerSchema>;
export const SCANNERS = scannerSchema.options;

export const SCANNER_LABELS: Record<ScannerName, { name: string; role: string }> = {
  gitleaks: { name: "Gitleaks", role: "Secrets exposés" },
  hadolint: { name: "Hadolint", role: "Dockerfile" },
  semgrep: { name: "Semgrep", role: "Analyse statique du code" },
  trivy: { name: "Trivy", role: "Dépendances et image" },
  grype: { name: "Grype", role: "Vulnérabilités de l'image" },
  syft: { name: "Syft", role: "SBOM" },
};

export const severitySchema = z.enum(["critical", "high", "medium", "low", "info"]);
export type Severity = z.infer<typeof severitySchema>;
export const SEVERITIES = severitySchema.options;

export const SEVERITY_LABELS: Record<Severity, string> = {
  critical: "Critique",
  high: "Élevée",
  medium: "Moyenne",
  low: "Faible",
  info: "Info",
};

export const policySchema = z.object({
  mode: z.enum(["enforce", "inform"]),
  scanners: z.array(scannerSchema),
  required_scanners: z.array(scannerSchema),
  max_findings: z.partialRecord(severitySchema, z.number().int()),
  block_on_secrets: z.boolean(),
});
export type SecurityPolicy = z.infer<typeof policySchema>;

const policyViewSchema = z.object({
  policy: policySchema,
  is_default: z.boolean(),
  updated_at: z.string().nullable(),
});

export const gateStatusSchema = z.enum(["passed", "warning", "failed"]);
export type GateStatus = z.infer<typeof gateStatusSchema>;

export const GATE_LABELS: Record<GateStatus, string> = {
  passed: "Security Gate : validé",
  warning: "Security Gate : avertissement",
  failed: "Security Gate : bloquant",
};

const scanSchema = z.object({
  scanner: scannerSchema,
  version: z.string(),
  status: z.enum(["succeeded", "failed", "skipped"]),
  started_at: z.string(),
  finished_at: z.string(),
  counts: z.record(z.string(), z.number()),
  findings_stored: z.number(),
  components: z.number(),
  error: z.string(),
});
export type ScanSummary = z.infer<typeof scanSchema>;

const reportSchema = z.object({
  gate: z.object({
    status: z.union([gateStatusSchema, z.literal("")]),
    summary: z.string(),
    policy: policySchema.nullable(),
  }),
  has_sbom: z.boolean(),
  scans: z.array(scanSchema),
});
export type SecurityReport = z.infer<typeof reportSchema>;

export const categorySchema = z.enum(["vulnerability", "secret", "code", "misconfiguration"]);
export type Category = z.infer<typeof categorySchema>;

export const CATEGORY_LABELS: Record<Category, string> = {
  vulnerability: "Vulnérabilité",
  secret: "Secret",
  code: "Code",
  misconfiguration: "Configuration",
};

const findingSchema = z.object({
  scanner: scannerSchema,
  category: categorySchema,
  severity: severitySchema,
  rule_id: z.string(),
  title: z.string(),
  component: z.string(),
  version: z.string(),
  fixed_version: z.string(),
  location: z.string(),
  reference: z.string(),
});
export type Finding = z.infer<typeof findingSchema>;

export const securityKeys = {
  policy: (appId: string) => ["security-policy", appId] as const,
  report: (id: string) => ["deployment-security", id] as const,
  findings: (id: string, severity: string, page: number) => ["deployment-findings", id, severity, page] as const,
};

export function useSecurityPolicy(appId: string) {
  return useQuery({
    queryKey: securityKeys.policy(appId),
    queryFn: async ({ signal }) =>
      parseResponse(policyViewSchema, await request(apiUrl(`/applications/${appId}/security-policy`), { signal })),
  });
}

export function useUpdateSecurityPolicy(appId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (policy: SecurityPolicy) =>
      parseResponse(
        policyViewSchema,
        await request(apiUrl(`/applications/${appId}/security-policy`), { method: "PUT", body: policy }),
      ),
    onSuccess: (v) => {
      queryClient.setQueryData(securityKeys.policy(appId), v);
    },
  });
}

/** Security report of a deployment; enabled once the scan step ran. */
export function useSecurityReport(id: string, enabled: boolean) {
  return useQuery({
    queryKey: securityKeys.report(id),
    enabled,
    queryFn: async ({ signal }) => parseResponse(reportSchema, await request(apiUrl(`/deployments/${id}/security`), { signal })),
  });
}

export const FINDINGS_PAGE = 25;

export function useFindings(id: string, severity: Severity | "", page: number, enabled: boolean) {
  return useQuery({
    queryKey: securityKeys.findings(id, severity, page),
    enabled,
    placeholderData: keepPreviousData,
    queryFn: async ({ signal }) => {
      const q = new URLSearchParams({ limit: String(FINDINGS_PAGE), offset: String((page - 1) * FINDINGS_PAGE) });
      if (severity) q.set("severity", severity);
      return parseResponse(
        z.object({ items: z.array(findingSchema), total: z.number() }),
        await request(apiUrl(`/deployments/${id}/security/findings?${q.toString()}`), { signal }),
      );
    },
  });
}

/** Download URL of the CycloneDX SBOM (same-origin, cookie-authenticated). */
export const sbomUrl = (id: string) => apiUrl(`/deployments/${id}/sbom`);
