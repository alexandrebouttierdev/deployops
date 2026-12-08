import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";
import { z } from "zod";
import { environmentSchema, type EnvironmentName } from "@/features/applications/api";
import { apiUrl, parseResponse, request } from "@/lib/api/client";

export const deploymentStatusSchema = z.enum([
  "queued",
  "preparing",
  "building",
  "scanning",
  "blocked",
  "deploying",
  "verifying",
  "succeeded",
  "failed",
  "cancelled",
]);
export type DeploymentStatus = z.infer<typeof deploymentStatusSchema>;

const TERMINAL: readonly DeploymentStatus[] = ["succeeded", "failed", "cancelled", "blocked"];
export const isTerminal = (s: DeploymentStatus) => TERMINAL.includes(s);

export const stepNameSchema = z.enum(["prepare", "clone", "build", "scan", "deploy", "verify"]);
export type StepName = z.infer<typeof stepNameSchema>;

const stepSchema = z.object({
  name: stepNameSchema,
  status: z.enum(["pending", "running", "succeeded", "failed", "skipped", "cancelled"]),
  started_at: z.string().nullable(),
  ended_at: z.string().nullable(),
  error_summary: z.string(),
});
export type DeploymentStep = z.infer<typeof stepSchema>;

const deploymentSchema = z.object({
  id: z.uuid(),
  application_id: z.uuid(),
  environment: environmentSchema,
  status: deploymentStatusSchema,
  trigger: z.enum(["webhook", "manual", "redeploy"]),
  triggered_by: z.string().nullable(),
  source_deployment_id: z.string().nullable(),
  branch: z.string(),
  commit_sha: z.string(),
  commit_message: z.string(),
  image_ref: z.string(),
  image_digest: z.string(),
  error_summary: z.string(),
  steps: z.array(stepSchema),
  queued_at: z.string(),
  started_at: z.string().nullable(),
  finished_at: z.string().nullable(),
  cancel_requested: z.boolean(),
  security_gate: z.object({ status: z.enum(["passed", "warning", "failed"]), summary: z.string() }).nullable(),
  has_sbom: z.boolean(),
});
export type Deployment = z.infer<typeof deploymentSchema>;

const recentDeploymentSchema = deploymentSchema.extend({
  application_name: z.string(),
  application_slug: z.string(),
});
export type RecentDeployment = z.infer<typeof recentDeploymentSchema>;

const deploymentDetailSchema = deploymentSchema.extend({
  config: z.object({
    slug: z.string(),
    build_context: z.string(),
    dockerfile_path: z.string(),
    container_port: z.number(),
    health_check_path: z.string(),
  }),
  compose_file: z.string(),
});
export type DeploymentDetail = z.infer<typeof deploymentDetailSchema>;

const logLineSchema = z.object({
  seq: z.number().int(),
  step: z.string(),
  stream: z.enum(["stdout", "stderr", "system"]),
  line: z.string(),
  created_at: z.string(),
});
export type LogLine = z.infer<typeof logLineSchema>;

export const STATUS_LABELS: Record<DeploymentStatus, string> = {
  queued: "En file",
  preparing: "Préparation",
  building: "Build",
  scanning: "Analyse",
  blocked: "Bloqué",
  deploying: "Déploiement",
  verifying: "Vérification",
  succeeded: "Réussi",
  failed: "Échoué",
  cancelled: "Annulé",
};

export const STEP_LABELS: Record<StepName, string> = {
  prepare: "Préparation",
  clone: "Récupération du commit",
  build: "Build de l'image",
  scan: "Analyse de sécurité",
  deploy: "Déploiement Compose",
  verify: "Vérification de santé",
};

export const TRIGGER_LABELS: Record<Deployment["trigger"], string> = {
  webhook: "Push",
  manual: "Manuel",
  redeploy: "Redéploiement",
};

export const deploymentKeys = {
  all: ["deployments"] as const,
  list: (appId: string, env: string, page: number) => [...deploymentKeys.all, "list", appId, env, page] as const,
  recent: (perPage: number) => [...deploymentKeys.all, "list", "recent", perPage] as const,
  detail: (id: string) => [...deploymentKeys.all, id] as const,
};

/** Polling period while something is in progress. */
const POLL_MS = 2000;

export function useDeployments(appId: string, env: EnvironmentName | "", page: number) {
  return useQuery({
    queryKey: deploymentKeys.list(appId, env, page),
    placeholderData: keepPreviousData,
    queryFn: async ({ signal }) => {
      const q = new URLSearchParams({ page: String(page), per_page: "10" });
      if (env) q.set("environment", env);
      return parseResponse(
        z.object({ items: z.array(deploymentSchema), page: z.number(), per_page: z.number(), total: z.number() }),
        await request(apiUrl(`/applications/${appId}/deployments?${q.toString()}`), { signal }),
      );
    },
    refetchInterval: (query) => (query.state.data?.items.some((d) => !isTerminal(d.status)) ? POLL_MS : false),
  });
}

/** The latest deployments of the whole instance, across applications. */
export function useRecentDeployments(perPage: number) {
  return useQuery({
    queryKey: deploymentKeys.recent(perPage),
    queryFn: async ({ signal }) =>
      parseResponse(
        z.object({ items: z.array(recentDeploymentSchema), page: z.number(), per_page: z.number(), total: z.number() }),
        await request(apiUrl(`/deployments?per_page=${String(perPage)}`), { signal }),
      ),
    refetchInterval: (query) => (query.state.data?.items.some((d) => !isTerminal(d.status)) ? POLL_MS : false),
  });
}

export function useDeployment(id: string) {
  return useQuery({
    queryKey: deploymentKeys.detail(id),
    queryFn: async ({ signal }) =>
      parseResponse(deploymentDetailSchema, await request(apiUrl(`/deployments/${id}`), { signal })),
    refetchInterval: (query) => (query.state.data && !isTerminal(query.state.data.status) ? POLL_MS : false),
  });
}

function useDeploymentMutation(fn: () => Promise<unknown>) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async () => parseResponse(deploymentDetailSchema, await fn()),
    onSuccess: (d) => {
      queryClient.setQueryData(deploymentKeys.detail(d.id), d);
      void queryClient.invalidateQueries({ queryKey: [...deploymentKeys.all, "list"] });
    },
  });
}

export function useTriggerDeployment(appId: string, env: EnvironmentName) {
  return useDeploymentMutation(() =>
    request(apiUrl(`/applications/${appId}/environments/${env}/deployments`), { method: "POST" }),
  );
}

export function useCancelDeployment(id: string) {
  return useDeploymentMutation(() => request(apiUrl(`/deployments/${id}/cancel`), { method: "POST" }));
}

export function useRedeploy(id: string) {
  return useDeploymentMutation(() => request(apiUrl(`/deployments/${id}/redeploy`), { method: "POST" }));
}

/**
 * Logs of a deployment, fetched incrementally (?after=last seq) while it is
 * active, then once more when it ends.
 */
export function useDeploymentLogs(id: string, active: boolean) {
  const [logs, setLogs] = useState<{ id: string; lines: LogLine[]; error: unknown }>({ id, lines: [], error: null });
  const last = useRef({ id, seq: 0 });
  if (logs.id !== id) setLogs({ id, lines: [], error: null });

  useEffect(() => {
    let timer: ReturnType<typeof setTimeout> | undefined;
    const controller = new AbortController();
    const { signal } = controller;
    if (last.current.id !== id) last.current = { id, seq: 0 };
    const cursor = last.current;
    const load = async () => {
      try {
        const data = parseResponse(
          z.object({ items: z.array(logLineSchema) }),
          await request(apiUrl(`/deployments/${id}/logs?after=${String(cursor.seq)}`), { signal }),
        );
        if (signal.aborted) return;
        setLogs((prev) => {
          if (prev.id !== id || (data.items.length === 0 && !prev.error)) return prev;
          return { id, lines: [...prev.lines, ...data.items], error: null };
        });
        if (data.items.length > 0) {
          cursor.seq = data.items[data.items.length - 1]?.seq ?? cursor.seq;
          // A full page means more lines are waiting.
          if (data.items.length >= 2000) {
            void load();
            return;
          }
        }
      } catch (e) {
        if (!signal.aborted) setLogs((prev) => prev.id === id ? { ...prev, error: e } : prev);
      }
      if (!signal.aborted && active) timer = setTimeout(() => void load(), POLL_MS);
    };
    void load();
    return () => {
      controller.abort();
      if (timer) clearTimeout(timer);
    };
  }, [id, active]);

  return logs;
}
