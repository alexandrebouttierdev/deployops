import { render } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClientProvider } from "@tanstack/react-query";
import { createMemoryRouter } from "react-router";
import { RouterProvider } from "react-router/dom";
import { createQueryClient } from "@/app/query-client";
import { routes } from "@/app/routes";
import type { CurrentUser } from "@/features/auth/schemas";

/**
 * Renders the real route tree at path with the application's query client
 * (including its session handling), retries disabled.
 */
export function renderRoute(path: string) {
  const queryClient = createQueryClient();
  const defaults = queryClient.getDefaultOptions();
  queryClient.setDefaultOptions({ ...defaults, queries: { ...defaults.queries, retry: false } });

  const router = createMemoryRouter(routes, { initialEntries: [path] });
  const user = userEvent.setup();
  const result = render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
  return { ...result, router, user, queryClient };
}

/** Builds a JSON Response for fetch mocks. */
export function jsonResponse(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

export function errorResponse(status: number, code: string, message = "Erreur."): Response {
  return jsonResponse(status, { error: { code, message, details: [] } });
}

export const adminUser: CurrentUser = {
  user: {
    id: "568b4f88-6536-4707-b479-1e4c3e2a5b8c",
    email: "admin@example.com",
    role: "administrator",
    created_at: "2026-12-02T05:28:02.59006Z",
  },
  permissions: [
    "applications:read",
    "applications:write",
    "deployments:read",
    "deployments:trigger",
    "domains:write",
    "git_connections:read",
    "git_connections:manage",
    "settings:read",
    "settings:manage",
    "users:manage",
    "audit:read",
  ],
  session: { expires_at: "2026-12-09T05:28:17.769488Z" },
};

const readyBody = {
  status: "ready",
  checks: [
    { name: "postgres", status: "up" },
    { name: "redis", status: "up" },
  ],
};

type Handler = (init: RequestInit) => Response | Promise<Response>;

/**
 * Stubs fetch with one handler per "METHOD path" (or path for any method).
 * A handler may include the query string to match a specific page.
 * By default the user is signed in as adminUser and every service is up;
 * unknown routes answer 404.
 */
export function mockApi(overrides: Record<string, Handler> = {}) {
  const handlers: Record<string, Handler> = {
    "GET /api/v1/auth/me": () => jsonResponse(200, adminUser),
    "GET /api/v1/platform": () => jsonResponse(200, { exposure: "direct" }),
    "GET /ready": () => jsonResponse(200, readyBody),
    "GET /api/v1/applications": () => jsonResponse(200, { items: [], page: 1, per_page: 20, total: 0 }),
    "GET /api/v1/git-connections": () => jsonResponse(200, { items: [] }),
    "GET /api/v1/deployments": () => jsonResponse(200, { items: [], page: 1, per_page: 8, total: 0 }),
    ...overrides,
  };
  const fetchMock = vi.fn((url: string, init: RequestInit = {}) => {
    const { pathname: path, search } = new URL(url, "http://localhost");
    const method = init.method ?? "GET";
    const handler = handlers[`${method} ${path}${search}`] ?? handlers[`${method} ${path}`] ?? handlers[path];
    return Promise.resolve(handler ? handler(init) : errorResponse(404, "NOT_FOUND", "Ressource introuvable."));
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

/** The calls made to a route, as [method, path, init]. */
export function callsTo(fetchMock: ReturnType<typeof mockApi>, method: string, path: string): RequestInit[] {
  return fetchMock.mock.calls
    .filter(([url, init]) => (init?.method ?? "GET") === method && new URL(url, "http://localhost").pathname === path)
    .map(([, init]) => init ?? {});
}

/** A user with the given role permissions (see the backend policy). */
export function userWith(role: "developer" | "viewer"): CurrentUser {
  const permissions =
    role === "developer"
      ? ["applications:read", "applications:write", "deployments:read", "deployments:trigger", "domains:write", "git_connections:read"]
      : ["applications:read", "deployments:read"];
  return { ...adminUser, user: { ...adminUser.user, email: `${role}@example.com`, role }, permissions };
}
