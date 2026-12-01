import { parseEnv } from "./env";

describe("parseEnv", () => {
  it("defaults to the same-origin versioned API", () => {
    expect(parseEnv({})).toEqual({ apiBaseUrl: "/api/v1", apiOrigin: "", mode: "production" });
    expect(parseEnv({ VITE_API_BASE_URL: "" }).apiBaseUrl).toBe("/api/v1");
  });

  it("accepts an absolute URL and derives the probe origin", () => {
    const env = parseEnv({ VITE_API_BASE_URL: "https://deploy.example.com/api/v1/" });
    expect(env.apiBaseUrl).toBe("https://deploy.example.com/api/v1");
    expect(env.apiOrigin).toBe("https://deploy.example.com");
  });

  it.each(["api/v1", "//evil.example.com", "ftp://example.com"])("rejects %s", (value) => {
    expect(() => parseEnv({ VITE_API_BASE_URL: value })).toThrow(/VITE_API_BASE_URL/);
  });
});
