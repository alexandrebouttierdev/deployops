import { keepPreviousData, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { z } from "zod";
import { apiUrl, parseResponse, request } from "@/lib/api/client";

export const environmentSchema = z.enum(["development", "staging", "production"]);
export type EnvironmentName = z.infer<typeof environmentSchema>;

export const ENVIRONMENT_LABELS: Record<EnvironmentName, string> = {
  development: "Development",
  staging: "Staging",
  production: "Production",
};

const environmentConfigSchema = z.object({
  environment: environmentSchema,
  branch: z.string(),
  auto_deploy: z.boolean(),
  compose_project: z.string(),
  updated_at: z.string(),
});
export type EnvironmentConfig = z.infer<typeof environmentConfigSchema>;

const applicationSchema = z.object({
  id: z.uuid(),
  slug: z.string(),
  name: z.string(),
  description: z.string(),
  repository: z.object({
    git_connection_id: z.string(),
    external_id: z.string(),
    full_name: z.string(),
    default_branch: z.string(),
    web_url: z.string(),
  }),
  build_context: z.string(),
  dockerfile_path: z.string(),
  container_port: z.number().int(),
  health_check_path: z.string(),
  environments: z.array(environmentConfigSchema),
  created_at: z.string(),
  updated_at: z.string(),
});
export type Application = z.infer<typeof applicationSchema>;

const applicationListSchema = z.object({
  items: z.array(applicationSchema),
  page: z.number().int(),
  per_page: z.number().int(),
  total: z.number().int(),
});

const variableSchema = z.object({
  key: z.string(),
  value: z.string().nullable(),
  is_secret: z.boolean(),
  updated_at: z.string(),
});
export type Variable = z.infer<typeof variableSchema>;

const webhookInfoSchema = z.object({
  provider: z.enum(["github", "gitlab"]),
  configured: z.boolean(),
  secret_updated_at: z.string().nullable(),
  path: z.string(),
  url: z.string().nullable(),
  deliveries: z.array(
    z.object({
      id: z.string(),
      delivery_id: z.string(),
      event: z.string(),
      branch: z.string(),
      commit_sha: z.string(),
      status: z.enum(["accepted", "ignored"]),
      reason: z.string(),
      environments: z.array(environmentSchema),
      received_at: z.string(),
      processed_at: z.string().nullable(),
    }),
  ),
});
export type WebhookInfo = z.infer<typeof webhookInfoSchema>;

const webhookSecretSchema = z.object({
  secret: z.string(),
  provider: z.enum(["github", "gitlab"]),
  path: z.string(),
  url: z.string().nullable(),
});
export type WebhookSecret = z.infer<typeof webhookSecretSchema>;

export const PER_PAGE = 20;

export const appKeys = {
  all: ["applications"] as const,
  list: (search: string, page: number) => [...appKeys.all, "list", search, page] as const,
  detail: (id: string) => [...appKeys.all, id] as const,
  variables: (id: string, env: EnvironmentName) => [...appKeys.all, id, "variables", env] as const,
  webhook: (id: string) => [...appKeys.all, id, "webhook"] as const,
};

export function useApplications(search: string, page: number) {
  return useQuery({
    queryKey: appKeys.list(search, page),
    placeholderData: keepPreviousData,
    queryFn: async ({ signal }) => {
      const q = new URLSearchParams({ page: String(page), per_page: String(PER_PAGE) });
      if (search) q.set("search", search);
      return parseResponse(applicationListSchema, await request(apiUrl(`/applications?${q.toString()}`), { signal }));
    },
  });
}

export function useApplication(id: string) {
  return useQuery({
    queryKey: appKeys.detail(id),
    queryFn: async ({ signal }) => parseResponse(applicationSchema, await request(apiUrl(`/applications/${id}`), { signal })),
  });
}

export interface CreateApplicationInput {
  name: string;
  slug?: string;
  description: string;
  git_connection_id: string;
  repository_external_id: string;
  build_context: string;
  dockerfile_path: string;
  container_port: number;
  health_check_path: string;
  environments: { environment: EnvironmentName; branch: string; auto_deploy: boolean }[];
}

export function useCreateApplication() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (input: CreateApplicationInput) =>
      parseResponse(applicationSchema, await request(apiUrl("/applications"), { method: "POST", body: input })),
    onSuccess: (app) => {
      queryClient.setQueryData(appKeys.detail(app.id), app);
      void queryClient.invalidateQueries({ queryKey: [...appKeys.all, "list"] });
    },
  });
}

export type UpdateApplicationInput = Partial<
  Pick<Application, "name" | "description" | "build_context" | "dockerfile_path" | "container_port" | "health_check_path">
>;

function useApplicationMutation<T>(id: string, fn: (input: T) => Promise<unknown>) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (input: T) => parseResponse(applicationSchema, await fn(input)),
    onSuccess: (app) => {
      queryClient.setQueryData(appKeys.detail(id), app);
      void queryClient.invalidateQueries({ queryKey: [...appKeys.all, "list"] });
    },
  });
}

export function useUpdateApplication(id: string) {
  return useApplicationMutation(id, (input: UpdateApplicationInput) =>
    request(apiUrl(`/applications/${id}`), { method: "PATCH", body: input }),
  );
}

export function usePutEnvironment(id: string) {
  return useApplicationMutation(id, (input: { environment: EnvironmentName; branch: string; auto_deploy: boolean }) =>
    request(apiUrl(`/applications/${id}/environments/${input.environment}`), {
      method: "PUT",
      body: { branch: input.branch, auto_deploy: input.auto_deploy },
    }),
  );
}

export function useDeleteEnvironment(id: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (env: EnvironmentName) => {
      await request(apiUrl(`/applications/${id}/environments/${env}`), { method: "DELETE" });
    },
    onSuccess: () => queryClient.invalidateQueries({ queryKey: appKeys.detail(id) }),
  });
}

export function useDeleteApplication(id: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async () => {
      await request(apiUrl(`/applications/${id}`), { method: "DELETE" });
    },
    onSuccess: () => {
      queryClient.removeQueries({ queryKey: appKeys.detail(id) });
      void queryClient.invalidateQueries({ queryKey: [...appKeys.all, "list"] });
    },
  });
}

export function useVariables(id: string, env: EnvironmentName) {
  return useQuery({
    queryKey: appKeys.variables(id, env),
    queryFn: async ({ signal }) =>
      parseResponse(
        z.object({ items: z.array(variableSchema) }),
        await request(apiUrl(`/applications/${id}/environments/${env}/variables`), { signal }),
      ).items,
  });
}

export function useSetVariable(id: string, env: EnvironmentName) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (input: { key: string; value: string; is_secret: boolean }) =>
      parseResponse(
        variableSchema,
        await request(apiUrl(`/applications/${id}/environments/${env}/variables/${encodeURIComponent(input.key)}`), {
          method: "PUT",
          body: { value: input.value, is_secret: input.is_secret },
        }),
      ),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: appKeys.variables(id, env) }),
  });
}

export function useDeleteVariable(id: string, env: EnvironmentName) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (key: string) => {
      await request(apiUrl(`/applications/${id}/environments/${env}/variables/${encodeURIComponent(key)}`), {
        method: "DELETE",
      });
    },
    onSuccess: () => queryClient.invalidateQueries({ queryKey: appKeys.variables(id, env) }),
  });
}

export function useWebhook(id: string) {
  return useQuery({
    queryKey: appKeys.webhook(id),
    queryFn: async ({ signal }) =>
      parseResponse(webhookInfoSchema, await request(apiUrl(`/applications/${id}/webhook`), { signal })),
  });
}

export function useRotateWebhookSecret(id: string) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async () =>
      parseResponse(webhookSecretSchema, await request(apiUrl(`/applications/${id}/webhook/secret`), { method: "POST" })),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: appKeys.webhook(id) }),
  });
}
