import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { z } from "zod";
import { apiUrl, parseResponse, request } from "@/lib/api/client";

export const providerSchema = z.enum(["github", "gitlab"]);
export type Provider = z.infer<typeof providerSchema>;

export const PROVIDER_LABELS: Record<Provider, string> = { github: "GitHub", gitlab: "GitLab" };

const gitConnectionSchema = z.object({
  id: z.uuid(),
  provider: providerSchema,
  name: z.string(),
  api_url: z.string(),
  account_login: z.string(),
  status: z.enum(["active", "invalid"]),
  token_expires_at: z.string().nullable(),
  token_expiring: z.boolean(),
  last_verified_at: z.string(),
  last_error: z.string(),
  created_at: z.string(),
  updated_at: z.string(),
});
export type GitConnection = z.infer<typeof gitConnectionSchema>;

const repositorySchema = z.object({
  external_id: z.string(),
  full_name: z.string(),
  default_branch: z.string(),
  web_url: z.string(),
  private: z.boolean(),
  updated_at: z.string(),
});
export type GitRepository = z.infer<typeof repositorySchema>;

const branchSchema = z.object({ name: z.string(), commit_sha: z.string(), protected: z.boolean() });
export type GitBranch = z.infer<typeof branchSchema>;

const pageOf = <T extends z.ZodType>(item: T) => z.object({ items: z.array(item), next_page: z.number().int().nullable() });

/** One page of a provider list; next_page is null on the last page. */
export interface ProviderPage<T> {
  items: T[];
  next_page: number | null;
}

const base = "/git-connections";

export const gitKeys = {
  all: ["git-connections"] as const,
  list: () => [...gitKeys.all, "list"] as const,
  repositories: (id: string) => [...gitKeys.all, id, "repositories"] as const,
  branches: (id: string, repo: string) => [...gitKeys.all, id, "repositories", repo, "branches"] as const,
};

export function useGitConnections(enabled = true) {
  return useQuery({
    queryKey: gitKeys.list(),
    enabled,
    queryFn: async ({ signal }) =>
      parseResponse(z.object({ items: z.array(gitConnectionSchema) }), await request(apiUrl(base), { signal })).items,
  });
}

export interface CreateConnectionInput {
  provider: Provider;
  name: string;
  api_url: string;
  token: string;
}

function useInvalidate() {
  const queryClient = useQueryClient();
  return () => queryClient.invalidateQueries({ queryKey: gitKeys.all });
}

export function useCreateConnection() {
  const invalidate = useInvalidate();
  return useMutation({
    mutationFn: async (input: CreateConnectionInput) =>
      parseResponse(gitConnectionSchema, await request(apiUrl(base), { method: "POST", body: input })),
    onSuccess: invalidate,
  });
}

export function useReplaceToken(id: string) {
  const invalidate = useInvalidate();
  return useMutation({
    mutationFn: async (token: string) =>
      parseResponse(gitConnectionSchema, await request(apiUrl(`${base}/${id}/token`), { method: "PUT", body: { token } })),
    onSuccess: invalidate,
  });
}

export function useVerifyConnection(id: string) {
  const invalidate = useInvalidate();
  return useMutation({
    mutationFn: async () =>
      parseResponse(gitConnectionSchema, await request(apiUrl(`${base}/${id}/verify`), { method: "POST" })),
    onSuccess: invalidate,
  });
}

export function useDeleteConnection(id: string) {
  const invalidate = useInvalidate();
  return useMutation({
    mutationFn: async () => {
      await request(apiUrl(`${base}/${id}`), { method: "DELETE" });
    },
    onSuccess: invalidate,
  });
}

/** Repositories of a connection, loaded one provider page at a time. */
export function useRepositories(connectionId: string | undefined) {
  return useInfiniteQuery({
    queryKey: gitKeys.repositories(connectionId ?? ""),
    enabled: Boolean(connectionId),
    staleTime: 60_000,
    initialPageParam: 1,
    getNextPageParam: (last: ProviderPage<GitRepository>) => last.next_page ?? undefined,
    queryFn: async ({ signal, pageParam }): Promise<ProviderPage<GitRepository>> =>
      parseResponse(
        pageOf(repositorySchema),
        await request(apiUrl(`${base}/${connectionId ?? ""}/repositories?per_page=100&page=${String(pageParam)}`), { signal }),
      ),
  });
}

/** Branches of a repository, loaded one provider page at a time. */
export function useBranches(connectionId: string | undefined, repositoryId: string | undefined) {
  return useInfiniteQuery({
    queryKey: gitKeys.branches(connectionId ?? "", repositoryId ?? ""),
    enabled: Boolean(connectionId && repositoryId),
    staleTime: 60_000,
    initialPageParam: 1,
    getNextPageParam: (last: ProviderPage<GitBranch>) => last.next_page ?? undefined,
    queryFn: async ({ signal, pageParam }): Promise<ProviderPage<GitBranch>> =>
      parseResponse(
        pageOf(branchSchema),
        await request(apiUrl(`${base}/${connectionId ?? ""}/repositories/${repositoryId ?? ""}/branches?per_page=100&page=${String(pageParam)}`), {
          signal,
        }),
      ),
  });
}
