import { screen, waitFor } from "@testing-library/react";
import { ApiError } from "@/lib/api/client";
import { callsTo, errorResponse, mockApi, renderRoute } from "@/test/render";

const unauthorized = () => errorResponse(401, "UNAUTHORIZED", "Authentification requise.");

describe("RequireAuth", () => {
  it("shows a status while the session is checked", async () => {
    mockApi();
    renderRoute("/");
    expect(screen.getByRole("status")).toHaveTextContent("Vérification de la session…");
    expect(await screen.findByRole("heading", { level: 1, name: "Tableau de bord" })).toBeInTheDocument();
  });

  it("redirects a signed-out visitor to the sign-in page, remembering the page", async () => {
    mockApi({ "GET /api/v1/auth/me": unauthorized });
    const { router } = renderRoute("/settings?tab=git");

    await waitFor(() => {
      expect(router.state.location.pathname).toBe("/login");
    });
    expect(router.state.location.search).toBe(`?next=${encodeURIComponent("/settings?tab=git")}`);
    expect(screen.queryByRole("heading", { name: "Paramètres" })).not.toBeInTheDocument();
  });

  it("does not add a next parameter for the dashboard", async () => {
    mockApi({ "GET /api/v1/auth/me": unauthorized });
    const { router } = renderRoute("/");
    await waitFor(() => {
      expect(router.state.location.pathname).toBe("/login");
    });
    expect(router.state.location.search).toBe("");
  });

  it("offers to retry when the API cannot be reached", async () => {
    let up = false;
    const fetchMock = mockApi({
      "GET /api/v1/auth/me": () => (up ? mockedUser() : Promise.reject(new TypeError("Failed to fetch"))),
    });
    const { user } = renderRoute("/");

    expect(await screen.findByRole("alert")).toHaveTextContent("Le serveur DeployOps ne répond pas.");
    up = true;
    await user.click(screen.getByRole("button", { name: "Réessayer" }));

    expect(await screen.findByRole("heading", { level: 1, name: "Tableau de bord" })).toBeInTheDocument();
    expect(callsTo(fetchMock, "GET", "/api/v1/auth/me")).toHaveLength(2);
  });

  it("returns to the sign-in page when any request reports an ended session", async () => {
    mockApi();
    const { router, queryClient } = renderRoute("/applications");
    await screen.findByRole("heading", { level: 1, name: "Applications" });

    await queryClient
      .query({
        queryKey: ["applications", "list"],
        queryFn: () => Promise.reject(new ApiError(401, "UNAUTHORIZED", "Authentification requise.")),
      })
      .catch(() => undefined);

    await waitFor(() => {
      expect(router.state.location.pathname).toBe("/login");
    });
    expect(router.state.location.search).toBe("?next=%2Fapplications");
  });
});

async function mockedUser() {
  const { adminUser, jsonResponse } = await import("@/test/render");
  return jsonResponse(200, adminUser);
}
