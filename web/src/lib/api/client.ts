import { z } from "zod";
import { env } from "@/lib/env";

/** Codes produced by the client itself, in addition to the API codes. */
export const NETWORK_ERROR = "NETWORK_ERROR";
export const INVALID_RESPONSE = "INVALID_RESPONSE";
export const HTTP_ERROR = "HTTP_ERROR";

export interface ApiErrorDetail {
  field?: string;
  message: string;
}

/** Any failed API call, normalized from the server error format (§8.3). */
export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly details: ApiErrorDetail[];

  constructor(status: number, code: string, message: string, details: ApiErrorDetail[] = []) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
    this.details = details;
  }

  get isClientError(): boolean {
    return this.status >= 400 && this.status < 500;
  }
}

const errorBodySchema = z.object({
  error: z.object({
    code: z.string(),
    message: z.string(),
    details: z
      .array(z.object({ field: z.string().optional(), message: z.string() }))
      .default([]),
  }),
});

export interface RequestOptions {
  method?: "GET" | "POST" | "PUT" | "PATCH" | "DELETE";
  body?: unknown;
  signal?: AbortSignal;
  /** Non-2xx statuses whose body is a valid result (e.g. 503 on /ready). */
  acceptStatuses?: readonly number[];
}

/**
 * Performs an HTTP request and returns the parsed JSON body. Every failure
 * is thrown as an ApiError; aborts are rethrown unchanged.
 */
export async function request(url: string, options: RequestOptions = {}): Promise<unknown> {
  const { method = "GET", body, signal, acceptStatuses = [] } = options;
  const headers: Record<string, string> = { Accept: "application/json" };
  const init: RequestInit = { method, headers, credentials: "include" };
  if (signal) init.signal = signal;
  if (body !== undefined) {
    headers["Content-Type"] = "application/json";
    init.body = JSON.stringify(body);
  }

  let response: Response;
  try {
    response = await fetch(url, init);
  } catch (error) {
    if (error instanceof DOMException && error.name === "AbortError") throw error;
    throw new ApiError(0, NETWORK_ERROR, "Le serveur DeployOps est injoignable.");
  }

  if (response.status === 204) return undefined;

  const text = await response.text();
  let data: unknown;
  try {
    data = text === "" ? undefined : JSON.parse(text);
  } catch {
    data = undefined;
    if (response.ok) {
      throw new ApiError(response.status, INVALID_RESPONSE, "La réponse du serveur est illisible.");
    }
  }

  if (response.ok || acceptStatuses.includes(response.status)) return data;

  const parsed = errorBodySchema.safeParse(data);
  if (parsed.success) {
    const { code, message, details } = parsed.data.error;
    throw new ApiError(
      response.status,
      code,
      message,
      details.map((d) => (d.field === undefined ? { message: d.message } : { field: d.field, message: d.message })),
    );
  }
  throw new ApiError(response.status, HTTP_ERROR, `Le serveur a répondu avec le statut ${response.status}.`);
}

/** Builds the URL of a versioned API route, e.g. apiUrl("/auth/login"). */
export function apiUrl(path: string): string {
  return `${env.apiBaseUrl}${path}`;
}

/** Builds the URL of a probe endpoint (/health, /ready). */
export function probeUrl(path: "/health" | "/ready"): string {
  return `${env.apiOrigin}${path}`;
}

/** Parses data with schema, turning a mismatch into an INVALID_RESPONSE error. */
export function parseResponse<T>(schema: z.ZodType<T>, data: unknown): T {
  const result = schema.safeParse(data);
  if (!result.success) {
    throw new ApiError(200, INVALID_RESPONSE, "La réponse du serveur ne correspond pas au format attendu.");
  }
  return result.data;
}
