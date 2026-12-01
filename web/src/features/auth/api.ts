import { apiUrl, request } from "@/lib/api/client";
import type { LoginInput } from "./schemas";

/**
 * Opens a session. The server sets an HttpOnly session cookie; no token is
 * ever stored by the interface. The endpoint is implemented with the
 * authentication module (roadmap phase 1).
 */
export async function login(input: LoginInput): Promise<void> {
  await request(apiUrl("/auth/login"), { method: "POST", body: input });
}
