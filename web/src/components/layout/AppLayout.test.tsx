import { screen, within } from "@testing-library/react";
import { mockApi, renderRoute } from "@/test/render";

beforeEach(() => {
  mockApi();
});

describe("AppLayout", () => {
  it("marks the current page in the navigation", async () => {
    renderRoute("/applications");

    const nav = await screen.findByRole("navigation", { name: "Navigation principale" });
    expect(within(nav).getByRole("link", { name: "Applications" })).toHaveAttribute("aria-current", "page");
    expect(within(nav).getByRole("link", { name: "Tableau de bord" })).not.toHaveAttribute("aria-current");
  });

  it("navigates between pages", async () => {
    const { user } = renderRoute("/");
    expect(await screen.findByRole("heading", { level: 1, name: "Tableau de bord" })).toBeInTheDocument();

    await user.click(screen.getByRole("link", { name: "Applications" }));
    expect(screen.getByRole("heading", { level: 1, name: "Applications" })).toBeInTheDocument();
    expect(screen.getByText("Aucune application pour l'instant")).toBeInTheDocument();

    await user.click(screen.getByRole("link", { name: "Paramètres" }));
    expect(screen.getByRole("heading", { level: 1, name: "Paramètres" })).toBeInTheDocument();
    expect(screen.getByText("/api/v1")).toBeInTheDocument();
  });

  it("shows the signed-in user and role", async () => {
    renderRoute("/");
    expect(await screen.findByText("admin@example.com")).toBeInTheDocument();
    expect(screen.getByText("Administrateur")).toBeInTheDocument();
  });

  it("shows a not found page for unknown addresses", async () => {
    renderRoute("/does-not-exist");
    expect(await screen.findByRole("heading", { level: 1, name: "Page introuvable" })).toBeInTheDocument();
  });
});
