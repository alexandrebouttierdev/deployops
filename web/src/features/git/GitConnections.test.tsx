import { screen, waitFor, within } from "@testing-library/react";
import { callsTo, errorResponse, jsonResponse, mockApi, renderRoute, userWith } from "@/test/render";

const connection = {
  id: "6f1c2a52-0000-4000-8000-0000000000aa",
  provider: "github",
  name: "GitHub perso",
  api_url: "https://api.github.com",
  account_login: "octocat",
  status: "active",
  token_expires_at: "2026-12-10T00:00:00Z",
  token_expiring: true,
  last_verified_at: "2026-12-02T10:00:00Z",
  last_error: "",
  created_at: "2026-12-02T10:00:00Z",
  updated_at: "2026-12-02T10:00:00Z",
};

describe("Git connections", () => {
  it("lists connections with their state", async () => {
    mockApi({
      "GET /api/v1/git-connections": () =>
        jsonResponse(200, {
          items: [connection, { ...connection, id: "6f1c2a52-0000-4000-8000-0000000000bb", name: "GitLab", provider: "gitlab", status: "invalid", token_expires_at: null, token_expiring: false, last_error: "Le token a été refusé (expiré ou révoqué) : renouvelez-le." }],
        }),
    });
    renderRoute("/git");

    const first = (await screen.findByText("GitHub perso")).closest("li");
    if (!first) throw new Error("row not found");
    expect(within(first).getByText("Active")).toBeInTheDocument();
    expect(within(first).getByText(/Expire le/)).toBeInTheDocument();
    expect(screen.getByText("Token refusé")).toBeInTheDocument();
    expect(screen.getByText(/renouvelez-le/)).toBeInTheDocument();
  });

  it("lets an administrator connect an account; the token is sent once", async () => {
    let created = false;
    const fetchMock = mockApi({
      "GET /api/v1/git-connections": () => jsonResponse(200, { items: created ? [connection] : [] }),
      "POST /api/v1/git-connections": () => {
        created = true;
        return jsonResponse(201, connection);
      },
    });
    const { user } = renderRoute("/git");

    await user.click(await screen.findByRole("button", { name: "Connecter un compte" }));
    await user.type(screen.getByLabelText("Nom"), "GitHub perso");
    await user.type(screen.getByLabelText("Token d'accès"), "ghp_secret_value");
    await user.click(screen.getByRole("button", { name: "Connecter" }));

    expect(await screen.findByText("GitHub perso")).toBeInTheDocument();
    const [init] = callsTo(fetchMock, "POST", "/api/v1/git-connections");
    expect(JSON.parse(init?.body as string)).toEqual({ provider: "github", name: "GitHub perso", api_url: "", token: "ghp_secret_value" });
    expect(screen.queryByDisplayValue("ghp_secret_value")).not.toBeInTheDocument();
  });

  it("shows a rejected token under the token field", async () => {
    mockApi({
      "POST /api/v1/git-connections": () =>
        jsonResponse(400, {
          error: { code: "VALIDATION_ERROR", message: "Le token a été refusé.", details: [{ field: "token", message: "Le fournisseur a refusé ce token." }] },
        }),
    });
    const { user } = renderRoute("/git");
    await user.click(await screen.findByRole("button", { name: "Connecter un compte" }));
    await user.type(screen.getByLabelText("Nom"), "x");
    await user.type(screen.getByLabelText("Token d'accès"), "bad");
    await user.click(screen.getByRole("button", { name: "Connecter" }));

    expect(await screen.findByText("Le fournisseur a refusé ce token.")).toBeInTheDocument();
    expect(screen.getByLabelText("Token d'accès")).toHaveAttribute("aria-invalid", "true");
  });

  it("asks for confirmation before deleting and reports a connection in use", async () => {
    const fetchMock = mockApi({
      "GET /api/v1/git-connections": () => jsonResponse(200, { items: [connection] }),
      [`DELETE /api/v1/git-connections/${connection.id}`]: () =>
        errorResponse(409, "CONFLICT", "Cette connexion est utilisée par des applications."),
    });
    const { user } = renderRoute("/git");
    await user.click(await screen.findByRole("button", { name: "Supprimer" }));
    expect(callsTo(fetchMock, "DELETE", `/api/v1/git-connections/${connection.id}`)).toHaveLength(0);

    await user.click(screen.getByRole("button", { name: "Supprimer définitivement" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("utilisée par des applications");
  });

  it("is read-only for developers and hidden from viewers", async () => {
    mockApi({
      "GET /api/v1/auth/me": () => jsonResponse(200, userWith("developer")),
      "GET /api/v1/git-connections": () => jsonResponse(200, { items: [connection] }),
    });
    renderRoute("/git");
    expect(await screen.findByText("GitHub perso")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Connecter un compte" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Supprimer" })).not.toBeInTheDocument();
  });

  it("hides the navigation entry without the permission", async () => {
    mockApi({ "GET /api/v1/auth/me": () => jsonResponse(200, userWith("viewer")) });
    renderRoute("/");
    const nav = await screen.findByRole("navigation", { name: "Navigation principale" });
    await waitFor(() => {
      expect(within(nav).queryByRole("link", { name: "Connexions Git" })).not.toBeInTheDocument();
    });
    expect(within(nav).getByRole("link", { name: "Applications" })).toBeInTheDocument();
  });
});
