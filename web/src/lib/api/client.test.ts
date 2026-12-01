import { jsonResponse } from "@/test/render";
import { ApiError, HTTP_ERROR, INVALID_RESPONSE, NETWORK_ERROR, request } from "./client";

function mockFetch(impl: (url: string, init?: RequestInit) => Promise<Response>) {
  const fn = vi.fn(impl);
  vi.stubGlobal("fetch", fn);
  return fn;
}

async function catchError(promise: Promise<unknown>): Promise<ApiError> {
  try {
    await promise;
  } catch (error) {
    if (error instanceof ApiError) return error;
    throw error;
  }
  throw new Error("expected the request to fail");
}

describe("request", () => {
  it("returns parsed JSON and sends the session cookie", async () => {
    const fetchMock = mockFetch(() => Promise.resolve(jsonResponse(200, { ok: true })));

    await expect(request("/api/v1/x")).resolves.toEqual({ ok: true });

    const init = fetchMock.mock.calls[0]?.[1];
    expect(init?.credentials).toBe("include");
    expect(init?.method).toBe("GET");
  });

  it("serializes a JSON body", async () => {
    const fetchMock = mockFetch(() => Promise.resolve(new Response(null, { status: 204 })));

    await expect(request("/x", { method: "POST", body: { a: 1 } })).resolves.toBeUndefined();

    const init = fetchMock.mock.calls[0]?.[1];
    expect(init?.body).toBe('{"a":1}');
    expect((init?.headers as Record<string, string>)["Content-Type"]).toBe("application/json");
  });

  it("converts the normalized error format into an ApiError", async () => {
    mockFetch(() =>
      Promise.resolve(
        jsonResponse(400, {
          error: { code: "VALIDATION_ERROR", message: "La requête est invalide.", details: [{ field: "name", message: "obligatoire" }] },
        }),
      ),
    );

    const error = await catchError(request("/x"));

    expect(error.status).toBe(400);
    expect(error.code).toBe("VALIDATION_ERROR");
    expect(error.message).toBe("La requête est invalide.");
    expect(error.details).toEqual([{ field: "name", message: "obligatoire" }]);
    expect(error.isClientError).toBe(true);
  });

  it("reports an unreachable server as a network error", async () => {
    mockFetch(() => Promise.reject(new TypeError("Failed to fetch")));

    const error = await catchError(request("/x"));

    expect(error.code).toBe(NETWORK_ERROR);
    expect(error.status).toBe(0);
  });

  it("reports a non-normalized error body as an HTTP error", async () => {
    mockFetch(() => Promise.resolve(new Response("<html>Bad gateway</html>", { status: 502 })));

    const error = await catchError(request("/x"));

    expect(error.code).toBe(HTTP_ERROR);
    expect(error.status).toBe(502);
  });

  it("reports an unreadable success body as an invalid response", async () => {
    mockFetch(() => Promise.resolve(new Response("not json", { status: 200 })));

    expect((await catchError(request("/x"))).code).toBe(INVALID_RESPONSE);
  });

  it("returns the body of an accepted non-2xx status", async () => {
    mockFetch(() => Promise.resolve(jsonResponse(503, { status: "not_ready", checks: [] })));

    await expect(request("/ready", { acceptStatuses: [503] })).resolves.toEqual({ status: "not_ready", checks: [] });
  });

  it("rethrows aborts unchanged", async () => {
    mockFetch(() => Promise.reject(new DOMException("aborted", "AbortError")));

    await expect(request("/x")).rejects.toBeInstanceOf(DOMException);
  });
});
