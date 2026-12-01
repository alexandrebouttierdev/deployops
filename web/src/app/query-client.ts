import { QueryClient } from "@tanstack/react-query";
import { ApiError } from "@/lib/api/client";

const MAX_RETRIES = 2;

/** Retries transient failures only: a 4xx will not succeed on retry. */
export function shouldRetry(failureCount: number, error: unknown): boolean {
  if (error instanceof ApiError && error.isClientError) return false;
  return failureCount < MAX_RETRIES;
}

export function createQueryClient(): QueryClient {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: shouldRetry, refetchOnWindowFocus: false, staleTime: 15_000 },
      mutations: { retry: false },
    },
  });
}
