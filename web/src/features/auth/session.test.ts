import { can, type CurrentUser } from "./schemas";
import { safeNextPath } from "./session";

describe("safeNextPath", () => {
  it.each([
    ["/settings", "/settings"],
    ["/applications?page=2", "/applications?page=2"],
    [null, "/"],
    ["", "/"],
    ["https://evil.example", "/"],
    ["//evil.example/path", "/"],
    ["/\\evil.example", "/"],
    ["javascript:alert(1)", "/"],
    ["/login", "/"],
    ["/login?next=%2F", "/"],
  ])("%s → %s", (raw, expected) => {
    expect(safeNextPath(raw)).toBe(expected);
  });
});

describe("can", () => {
  const viewer = { permissions: ["applications:read"] } as CurrentUser;
  it("reads permissions sent by the server", () => {
    expect(can(viewer, "applications:read")).toBe(true);
    expect(can(viewer, "applications:write")).toBe(false);
    expect(can(null, "applications:read")).toBe(false);
  });
});
