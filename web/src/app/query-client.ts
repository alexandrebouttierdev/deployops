import { MutationCache, QueryCache, QueryClient } from "@tanstack/react-query";
import { setSignedOut } from "@/features/auth/session";
import { ApiError } from "@/lib/api/client";

const MAX_RETRIES = 2;

/** Retries transient failures only: a 4xx will not succeed on retry. */
export function shouldRetry(failureCount: number, error: unknown): boolean {
  if (error instanceof ApiError && error.isClientError) return false;
  return failureCount < MAX_RETRIES;
}

/** A 401 on any request means the session ended (expired, revoked). */
export function isSessionEnded(error: unknown): boolean {
  return error instanceof ApiError && error.status === 401 && error.code === "UNAUTHORIZED";
}

export function createQueryClient(): QueryClient {
  const onError = (error: unknown) => {
    if (isSessionEnded(error)) setSignedOut(client, "expired");
  };
  // The caches only call onError after construction, once client is set.
  const client: QueryClient = new QueryClient({
    queryCache: new QueryCache({ onError }),
    mutationCache: new MutationCache({
      onError: (error, _variables, _context, mutation) => {
        // A rejected sign-in is not the end of a session.
        if (mutation.options.meta?.["signIn"] !== true) onError(error);
      },
    }),
    defaultOptions: {
      queries: { retry: shouldRetry, refetchOnWindowFocus: false, staleTime: 15_000 },
      mutations: { retry: false },
    },
  });
  return client;
}
