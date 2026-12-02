import { ApiError, apiUrl, parseResponse, request } from "@/lib/api/client";
import { currentUserSchema, type CurrentUser, type LoginInput } from "./schemas";

/**
 * Opens a session. The server sets an HttpOnly session cookie; no token is
 * ever visible to or stored by the interface.
 */
export async function login(input: LoginInput): Promise<CurrentUser> {
  const data = await request(apiUrl("/auth/login"), { method: "POST", body: input });
  return parseResponse(currentUserSchema, data);
}

/** Closes the current session. Succeeds even without a valid session. */
export async function logout(): Promise<void> {
  await request(apiUrl("/auth/logout"), { method: "POST" });
}

/** Returns the signed-in user, or null when there is no valid session. */
export async function fetchCurrentUser(signal?: AbortSignal): Promise<CurrentUser | null> {
  try {
    const data = await request(apiUrl("/auth/me"), signal ? { signal } : {});
    return parseResponse(currentUserSchema, data);
  } catch (error) {
    if (error instanceof ApiError && error.status === 401) return null;
    throw error;
  }
}
