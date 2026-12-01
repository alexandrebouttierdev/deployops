import { screen, within } from "@testing-library/react";
import { jsonResponse, renderRoute } from "@/test/render";

beforeEach(() => {
  vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(jsonResponse(200, { status: "ready", checks: [] }))));
});

describe("AppLayout", () => {
  it("marks the current page in the navigation", () => {
    renderRoute("/applications");

    const nav = screen.getByRole("navigation", { name: "Navigation principale" });
    expect(within(nav).getByRole("link", { name: "Applications" })).toHaveAttribute("aria-current", "page");
    expect(within(nav).getByRole("link", { name: "Tableau de bord" })).not.toHaveAttribute("aria-current");
  });

  it("navigates between pages", async () => {
    const { user } = renderRoute("/");
    expect(screen.getByRole("heading", { level: 1, name: "Tableau de bord" })).toBeInTheDocument();

    await user.click(screen.getByRole("link", { name: "Applications" }));
    expect(screen.getByRole("heading", { level: 1, name: "Applications" })).toBeInTheDocument();
    expect(screen.getByText("Aucune application pour l'instant")).toBeInTheDocument();

    await user.click(screen.getByRole("link", { name: "Paramètres" }));
    expect(screen.getByRole("heading", { level: 1, name: "Paramètres" })).toBeInTheDocument();
    expect(screen.getByText("/api/v1")).toBeInTheDocument();
  });

  it("shows a not found page for unknown addresses", () => {
    renderRoute("/does-not-exist");
    expect(screen.getByRole("heading", { level: 1, name: "Page introuvable" })).toBeInTheDocument();
  });
});
