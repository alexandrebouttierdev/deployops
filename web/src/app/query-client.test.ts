import { ApiError, NETWORK_ERROR } from "@/lib/api/client";
import { shouldRetry } from "./query-client";

describe("shouldRetry", () => {
  it("never retries client errors", () => {
    expect(shouldRetry(0, new ApiError(404, "NOT_FOUND", "x"))).toBe(false);
  });

  it("retries transient failures a bounded number of times", () => {
    const error = new ApiError(0, NETWORK_ERROR, "x");
    expect(shouldRetry(0, error)).toBe(true);
    expect(shouldRetry(1, error)).toBe(true);
    expect(shouldRetry(2, error)).toBe(false);
  });
});
