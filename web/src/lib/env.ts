import { z } from "zod";

const emptyToUndefined = (value: unknown) => (value === "" ? undefined : value);

const envSchema = z.object({
  VITE_API_BASE_URL: z.preprocess(
    emptyToUndefined,
    z
      .union([z.string().regex(/^\/[^/]/, "doit commencer par /"), z.url({ protocol: /^https?$/ })])
      .default("/api/v1"),
  ),
  MODE: z.string().default("production"),
});

export interface AppEnv {
  /** Prefix of versioned API calls, without trailing slash. */
  apiBaseUrl: string;
  /** Origin serving the probes (/health, /ready); empty for same origin. */
  apiOrigin: string;
  mode: string;
}

/** Validates the raw Vite environment. Throws with a readable message. */
export function parseEnv(raw: Record<string, unknown>): AppEnv {
  const result = envSchema.safeParse(raw);
  if (!result.success) {
    throw new Error(`Configuration de l'interface invalide :\n${z.prettifyError(result.error)}`);
  }
  const apiBaseUrl = result.data.VITE_API_BASE_URL.replace(/\/+$/, "");
  const apiOrigin = apiBaseUrl.startsWith("/") ? "" : new URL(apiBaseUrl).origin;
  return { apiBaseUrl, apiOrigin, mode: result.data.MODE };
}

export const env: AppEnv = parseEnv(import.meta.env);
