import { screen, within } from "@testing-library/react";
import { jsonResponse, renderRoute } from "@/test/render";

function serviceRow(name: string): HTMLElement {
  const row = screen.getByText(name).closest("li");
  if (!row) throw new Error(`row ${name} not found`);
  return row;
}

describe("PlatformServices", () => {
  it("shows a loading state, then every service as operational", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(() =>
        Promise.resolve(
          jsonResponse(200, { status: "ready", checks: [{ name: "postgres", status: "up" }, { name: "redis", status: "up" }] }),
        ),
      ),
    );
    renderRoute("/");

    expect(screen.getByRole("status")).toHaveTextContent("Vérification des services…");
    expect(await screen.findByText("PostgreSQL")).toBeInTheDocument();
    for (const name of ["API DeployOps", "PostgreSQL", "Redis"]) {
      expect(within(serviceRow(name)).getByText("Opérationnel")).toBeInTheDocument();
    }
  });

  it("shows an unavailable dependency reported by a 503", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(() =>
        Promise.resolve(
          jsonResponse(503, { status: "not_ready", checks: [{ name: "postgres", status: "up" }, { name: "redis", status: "down" }] }),
        ),
      ),
    );
    renderRoute("/");

    await screen.findByText("PostgreSQL");
    expect(within(serviceRow("Redis")).getByText("Indisponible")).toBeInTheDocument();
    expect(within(serviceRow("PostgreSQL")).getByText("Opérationnel")).toBeInTheDocument();
  });

  it("explains an unreachable API", async () => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.reject(new TypeError("Failed to fetch"))));
    renderRoute("/");

    expect(await screen.findByRole("alert")).toHaveTextContent("Vérifiez que l'API DeployOps est démarrée.");
    expect(within(serviceRow("API DeployOps")).getByText("Indisponible")).toBeInTheDocument();
    expect(within(serviceRow("Redis")).getByText("État inconnu")).toBeInTheDocument();
  });
});
