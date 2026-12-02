import { useQuery, type QueryClient } from "@tanstack/react-query";
import { fetchCurrentUser } from "./api";
import type { CurrentUser } from "./schemas";

export const currentUserQueryKey = ["auth", "me"] as const;

/** Why the last session ended, read by the route guard. */
export type SessionEnd = "logout" | "expired";
const sessionEndQueryKey = ["auth", "end"] as const;

/** The signed-in user: undefined while loading, null when signed out. */
export function useCurrentUser() {
  return useQuery({
    queryKey: currentUserQueryKey,
    queryFn: ({ signal }) => fetchCurrentUser(signal),
    staleTime: 5 * 60_000,
  });
}

/** Records a new session (after sign-in). */
export function setSignedIn(queryClient: QueryClient, user: CurrentUser): void {
  queryClient.removeQueries({ queryKey: sessionEndQueryKey });
  queryClient.setQueryData(currentUserQueryKey, user);
}

/**
 * Forgets the session and every cached resource, which belonged to the
 * previous user. The route guard then redirects to the sign-in page.
 */
export function setSignedOut(queryClient: QueryClient, reason: SessionEnd): void {
  queryClient.removeQueries({ predicate: (query) => query.queryKey[0] !== currentUserQueryKey[0] });
  queryClient.setQueryData(sessionEndQueryKey, reason);
  queryClient.setQueryData(currentUserQueryKey, null);
}

/** The reason recorded by setSignedOut, if any. */
export function sessionEnd(queryClient: QueryClient): SessionEnd | undefined {
  return queryClient.getQueryData<SessionEnd>(sessionEndQueryKey);
}

/**
 * Returns a same-site path to go back to after sign-in. Anything else
 * (absolute URL, protocol-relative URL, the sign-in page itself) falls back
 * to the dashboard, so the parameter cannot be used as an open redirect.
 */
export function safeNextPath(raw: string | null): string {
  if (!raw || !raw.startsWith("/") || raw.startsWith("//") || raw.startsWith("/\\")) return "/";
  if (raw === "/login" || raw.startsWith("/login?") || raw.startsWith("/login/")) return "/";
  return raw;
}
