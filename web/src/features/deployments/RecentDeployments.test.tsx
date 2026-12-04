import { screen, within } from "@testing-library/react";
import { errorResponse, jsonResponse, mockApi, renderRoute } from "@/test/render";

const recent = (id: string, status: string, extra: Record<string, unknown> = {}) => ({
  id,
  application_id: "1d3c8a9e-0000-4000-8000-0000000000bb",
  application_name: "Boutique",
  application_slug: "boutique",
  environment: "production",
  status,
  trigger: "webhook",
  triggered_by: null,
  source_deployment_id: null,
  branch: "main",
  commit_sha: "6dcb09b5b57875f334f61aebed695e2e4193db5e",
  commit_message: "Paiement en plusieurs fois",
  image_ref: "",
  image_digest: "",
  error_summary: "",
  steps: [],
  queued_at: "2026-12-02T10:00:00Z",
  started_at: null,
  finished_at: null,
  cancel_requested: false,
  security_gate: null,
  has_sbom: false,
  ...extra,
});

describe("Tableau de bord : derniers déploiements", () => {
  it("lists the latest deployments of every application", async () => {
    const fetchMock = mockApi({
      "GET /api/v1/deployments": () =>
        jsonResponse(200, {
          items: [
            recent("7a6b3c2d-0000-4000-8000-0000000000c1", "building", { environment: "staging", trigger: "manual" }),
            recent("7a6b3c2d-0000-4000-8000-0000000000c2", "blocked", {
              application_name: "API commandes",
              error_summary: "Security Gate : déploiement bloqué.",
            }),
          ],
          page: 1,
          per_page: 8,
          total: 12,
        }),
    });
    renderRoute("/");

    const panel = await screen.findByRole("region", { name: "Derniers déploiements" });
    const links = await within(panel).findAllByRole("link", { name: /6dcb09b/ });
    expect(links).toHaveLength(2);
    expect(links[0]).toHaveAttribute("href", "/deployments/7a6b3c2d-0000-4000-8000-0000000000c1");
    expect(links[0]).toHaveTextContent("Boutique · Staging");
    expect(links[0]).toHaveTextContent("Build");
    expect(links[1]).toHaveTextContent("API commandes · Production");
    expect(links[1]).toHaveTextContent("Security Gate : déploiement bloqué.");
    expect(within(panel).getByText("1 en cours")).toBeInTheDocument();
    expect(within(panel).getByText(/2 plus récents sur 12/)).toBeInTheDocument();
    expect(within(panel).queryByText("Aucun déploiement pour l'instant")).not.toBeInTheDocument();
    const url = fetchMock.mock.calls.map(([u]) => new URL(u, "http://localhost")).find((u) => u.pathname === "/api/v1/deployments");
    expect(url?.search).toBe("?per_page=8");
  });

  it("explains the pipeline while nothing was deployed", async () => {
    mockApi();
    renderRoute("/");
    const panel = await screen.findByRole("region", { name: "Derniers déploiements" });
    expect(await within(panel).findByText("Aucun déploiement pour l'instant")).toBeInTheDocument();
    expect(within(panel).getByRole("link", { name: "Voir les applications" })).toHaveAttribute("href", "/applications");
  });

  it("reports an error", async () => {
    mockApi({ "GET /api/v1/deployments": () => errorResponse(500, "INTERNAL", "Erreur interne.") });
    renderRoute("/");
    const panel = await screen.findByRole("region", { name: "Derniers déploiements" });
    expect(await within(panel).findByRole("alert")).toHaveTextContent("Erreur interne.");
  });
});
