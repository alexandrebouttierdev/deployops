import { screen, waitFor, within } from "@testing-library/react";
import { callsTo, errorResponse, jsonResponse, mockApi, renderRoute, userWith } from "@/test/render";

const appId = "1d3c8a9e-0000-4000-8000-0000000000bb";
const connId = "6f1c2a52-0000-4000-8000-0000000000aa";

const app = {
  id: appId,
  slug: "mon-api",
  name: "Mon API",
  description: "",
  repository: { git_connection_id: connId, external_id: "42", full_name: "acme/api", default_branch: "main", web_url: "https://github.com/acme/api" },
  build_context: ".",
  dockerfile_path: "Dockerfile",
  container_port: 8080,
  health_check_path: "",
  environments: [
    { environment: "production", branch: "main", auto_deploy: true, compose_project: "dop-mon-api-production", updated_at: "2026-12-02T10:00:00Z" },
  ],
  created_at: "2026-12-02T10:00:00Z",
  updated_at: "2026-12-02T10:00:00Z",
};

const connection = {
  id: connId,
  provider: "github",
  name: "GitHub",
  api_url: "https://api.github.com",
  account_login: "octocat",
  status: "active",
  token_expires_at: null,
  token_expiring: false,
  last_verified_at: "2026-12-02T10:00:00Z",
  last_error: "",
  created_at: "2026-12-02T10:00:00Z",
  updated_at: "2026-12-02T10:00:00Z",
};

const webhookInfo = { provider: "github", configured: false, secret_updated_at: null, path: `/api/v1/webhooks/github/${appId}`, url: null, deliveries: [] };
const branchPath = `/api/v1/git-connections/${connId}/repositories/42/branches`;
const paginatedBranches = {
  [`GET ${branchPath}`]: () => jsonResponse(200, { items: [{ name: "develop", commit_sha: "a", protected: false }], next_page: 2 }),
  [`GET ${branchPath}?per_page=100&page=2`]: () => jsonResponse(200, { items: [{ name: "main", commit_sha: "b", protected: true }], next_page: null }),
};

describe("Applications list", () => {
  it("lists, searches and paginates", async () => {
    const fetchMock = mockApi({
      "GET /api/v1/applications": () => jsonResponse(200, { items: [app], page: 1, per_page: 20, total: 45 }),
    });
    const { user, router } = renderRoute("/applications");

    expect(await screen.findByText("Mon API")).toBeInTheDocument();
    expect(screen.getByText("Page 1 sur 3 · 45 applications")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Suivante" }));
    await waitFor(() => {
      expect(router.state.location.search).toBe("?page=2");
    });

    await user.type(screen.getByRole("searchbox", { name: "Rechercher une application" }), "api");
    await waitFor(() => {
      expect(router.state.location.search).toBe("?search=api");
    });
    await waitFor(() => {
      expect(fetchMock.mock.calls.some(([url]) => url.includes("search=api") && url.includes("page=1"))).toBe(true);
    });
  });

  it("offers creation only to roles that can write", async () => {
    mockApi({ "GET /api/v1/auth/me": () => jsonResponse(200, userWith("viewer")) });
    renderRoute("/applications");
    expect(await screen.findByText("Aucune application pour l'instant")).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Nouvelle application" })).not.toBeInTheDocument();
  });
});

describe("New application", () => {
  it("preselects the default branch when it is loaded from the second page", async () => {
    mockApi({
      "GET /api/v1/git-connections": () => jsonResponse(200, { items: [connection] }),
      [`GET /api/v1/git-connections/${connId}/repositories`]: () =>
        jsonResponse(200, { items: [{ external_id: "42", full_name: "acme/api", default_branch: "main", web_url: "https://x", private: false, updated_at: "2026-12-01T00:00:00Z" }], next_page: null }),
      ...paginatedBranches,
    });
    const { user } = renderRoute("/applications/new");

    await user.selectOptions(await screen.findByLabelText("Connexion Git"), await screen.findByRole("option", { name: /octocat/ }));
    await user.selectOptions(screen.getByLabelText("Dépôt"), await screen.findByRole("option", { name: "acme/api" }));
    const more = await screen.findByRole("button", { name: "Charger plus de branches" });
    await user.click(screen.getByRole("checkbox", { name: "Staging" }));
    await user.selectOptions(screen.getByLabelText("Branche Staging"), "develop");
    await user.click(more);
    await waitFor(() => {
      expect(screen.getByLabelText("Branche Production")).toHaveValue("main");
    });
    expect(screen.getByLabelText("Branche Staging")).toHaveValue("develop");
  });

  it("picks a repository and branches, then creates the application", async () => {
    const fetchMock = mockApi({
      "GET /api/v1/git-connections": () => jsonResponse(200, { items: [connection] }),
      [`GET /api/v1/git-connections/${connId}/repositories`]: () =>
        jsonResponse(200, { items: [{ external_id: "42", full_name: "acme/api", default_branch: "main", web_url: "https://x", private: true, updated_at: "2026-12-01T00:00:00Z" }], next_page: null }),
      [`GET /api/v1/git-connections/${connId}/repositories/42/branches`]: () =>
        jsonResponse(200, { items: [{ name: "main", commit_sha: "a", protected: true }, { name: "develop", commit_sha: "b", protected: false }], next_page: null }),
      "POST /api/v1/applications": () => jsonResponse(201, app),
      [`GET /api/v1/applications/${appId}`]: () => jsonResponse(200, app),
      [`GET /api/v1/applications/${appId}/environments/production/variables`]: () => jsonResponse(200, { items: [] }),
      [`GET /api/v1/applications/${appId}/webhook`]: () => jsonResponse(200, webhookInfo),
    });
    const { user, router } = renderRoute("/applications/new");

    await user.type(await screen.findByLabelText("Nom"), "Mon API");
    await user.selectOptions(screen.getByLabelText("Connexion Git"), connId);
    await user.selectOptions(await screen.findByLabelText("Dépôt"), await screen.findByRole("option", { name: "acme/api (privé)" }));
    await screen.findAllByRole("option", { name: "develop" });

    await user.click(screen.getByRole("checkbox", { name: "Staging" }));
    await user.selectOptions(screen.getByLabelText("Branche Staging"), "develop");
    const stagingRow = screen.getByRole("checkbox", { name: "Staging" }).closest("li");
    if (!stagingRow) throw new Error("row");
    await user.click(within(stagingRow).getByRole("checkbox", { name: "Déployer à chaque push" }));

    await user.click(screen.getByRole("button", { name: "Créer l'application" }));

    await waitFor(() => {
      expect(router.state.location.pathname).toBe(`/applications/${appId}`);
    });
    const [init] = callsTo(fetchMock, "POST", "/api/v1/applications");
    const body = JSON.parse(init?.body as string) as Record<string, unknown>;
    expect(body).toMatchObject({
      name: "Mon API",
      git_connection_id: connId,
      repository_external_id: "42",
      container_port: 8080,
      environments: [
        { environment: "staging", branch: "develop", auto_deploy: true },
        { environment: "production", branch: "main", auto_deploy: false },
      ],
    });
    expect(body).not.toHaveProperty("slug");
  });

  it("validates before calling the API and shows server errors on fields", async () => {
    const fetchMock = mockApi({
      "GET /api/v1/git-connections": () => jsonResponse(200, { items: [connection] }),
      "POST /api/v1/applications": () =>
        jsonResponse(409, { error: { code: "CONFLICT", message: "Cet identifiant est déjà utilisé.", details: [{ field: "slug", message: "Choisissez un autre identifiant." }] } }),
      [`GET /api/v1/git-connections/${connId}/repositories`]: () =>
        jsonResponse(200, { items: [{ external_id: "42", full_name: "acme/api", default_branch: "main", web_url: "https://x", private: false, updated_at: "2026-12-01T00:00:00Z" }], next_page: null }),
      [`GET /api/v1/git-connections/${connId}/repositories/42/branches`]: () =>
        jsonResponse(200, { items: [{ name: "main", commit_sha: "a", protected: true }], next_page: null }),
    });
    const { user } = renderRoute("/applications/new");

    await user.click(await screen.findByRole("button", { name: "Créer l'application" }));
    expect(await screen.findByText("Donnez un nom à l'application.")).toBeInTheDocument();
    expect(screen.getByText("Choisissez une connexion Git.")).toBeInTheDocument();
    expect(callsTo(fetchMock, "POST", "/api/v1/applications")).toHaveLength(0);

    await user.type(screen.getByLabelText("Nom"), "Mon API");
    await user.type(screen.getByLabelText("Identifiant (slug)"), "mon-api");
    await user.selectOptions(screen.getByLabelText("Connexion Git"), connId);
    await user.selectOptions(await screen.findByLabelText("Dépôt"), await screen.findByRole("option", { name: "acme/api" }));
    await screen.findAllByRole("option", { name: "main" });
    await user.click(screen.getByRole("button", { name: "Créer l'application" }));

    expect(await screen.findByText("Choisissez un autre identifiant.")).toBeInTheDocument();
    expect(screen.getByLabelText("Identifiant (slug)")).toHaveAttribute("aria-invalid", "true");
  });

  it("explains that a Git connection is needed first", async () => {
    mockApi();
    renderRoute("/applications/new");
    expect(await screen.findByText(/Aucune connexion Git active/)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Connectez un compte GitHub ou GitLab" })).toHaveAttribute("href", "/git");
  });
});

describe("Application detail", () => {
  const base = `/api/v1/applications/${appId}`;

  it("selects a branch from the second page when editing an environment", async () => {
    mockApi({
      [`GET ${base}`]: () => jsonResponse(200, { ...app, environments: [{ ...app.environments[0], branch: "develop" }] }),
      ...paginatedBranches,
    });
    const { user } = renderRoute(`/applications/${appId}`);

    const panel = await screen.findByRole("region", { name: "Environnements" });
    await user.click(within(panel).getByRole("button", { name: "Modifier" }));
    await user.click(await within(panel).findByRole("button", { name: "Charger plus de branches" }));
    await user.selectOptions(within(panel).getByLabelText("Branche suivie"), await within(panel).findByRole("option", { name: "main" }));
    expect(within(panel).getByLabelText("Branche suivie")).toHaveValue("main");
  });

  it("never shows secret values and sends new ones once", async () => {
    let vars = [
      { key: "DB_PASSWORD", value: null, is_secret: true, updated_at: "2026-12-02T10:00:00Z" },
      { key: "PORT", value: "8080", is_secret: false, updated_at: "2026-12-02T10:00:00Z" },
    ];
    const fetchMock = mockApi({
      [`GET ${base}`]: () => jsonResponse(200, app),
      [`GET ${base}/webhook`]: () => jsonResponse(200, webhookInfo),
      [`GET ${base}/environments/production/variables`]: () => jsonResponse(200, { items: vars }),
      [`PUT ${base}/environments/production/variables/API_TOKEN`]: () => {
        vars = [...vars, { key: "API_TOKEN", value: null, is_secret: true, updated_at: "2026-12-02T11:00:00Z" }];
        return jsonResponse(200, { key: "API_TOKEN", value: null, is_secret: true, updated_at: "2026-12-02T11:00:00Z" });
      },
    });
    const { user } = renderRoute(`/applications/${appId}`);

    expect(await screen.findByText("DB_PASSWORD")).toBeInTheDocument();
    expect(screen.getByText("Valeur masquée")).toBeInTheDocument();
    expect(screen.getByText("8080", { selector: "p" })).toBeInTheDocument();

    const form = screen.getByText("Ajouter une variable").closest("form");
    if (!form) throw new Error("variable form not found");
    await user.type(within(form).getByLabelText("Nom"), "API_TOKEN");
    await user.type(within(form).getByLabelText("Valeur"), "tok_123");
    await user.click(within(form).getByRole("checkbox", { name: /Secret/ }));
    await user.click(within(form).getByRole("button", { name: "Enregistrer" }));

    expect(await screen.findByText("API_TOKEN enregistrée. Sa valeur ne sera plus affichée.")).toBeInTheDocument();
    expect(await screen.findByText("API_TOKEN")).toBeInTheDocument();
    expect(screen.queryByText("tok_123")).not.toBeInTheDocument();
    expect(screen.queryByDisplayValue("tok_123")).not.toBeInTheDocument();
    const [init] = callsTo(fetchMock, "PUT", `${base}/environments/production/variables/API_TOKEN`);
    expect(JSON.parse(init?.body as string)).toEqual({ value: "tok_123", is_secret: true });
  });

  it("shows a new webhook secret once", async () => {
    let configured = false;
    mockApi({
      [`GET ${base}`]: () => jsonResponse(200, app),
      [`GET ${base}/environments/production/variables`]: () => jsonResponse(200, { items: [] }),
      [`GET ${base}/webhook`]: () => jsonResponse(200, { ...webhookInfo, configured }),
      [`POST ${base}/webhook/secret`]: () => {
        configured = true;
        return jsonResponse(200, { secret: "c0ffee", provider: "github", path: webhookInfo.path, url: null });
      },
    });
    const { user } = renderRoute(`/applications/${appId}`);

    expect(await screen.findByDisplayValue(`${window.location.origin}${webhookInfo.path}`)).toBeInTheDocument();
    expect(screen.getByText(/Un push déclenche le déploiement de : Production \(main\)/)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Générer le secret" }));

    expect(await screen.findByDisplayValue("c0ffee")).toBeInTheDocument();
    expect(screen.getByText("Copiez ce secret maintenant : il ne sera plus affiché.")).toBeInTheDocument();
    expect(await screen.findByText("Configuré")).toBeInTheDocument();
  });

  it("selects the webhook URL when the clipboard is unavailable on LAN", async () => {
    const url = `http://192.168.1.12${webhookInfo.path}`;
    mockApi({
      "GET /api/v1/platform": () => jsonResponse(200, { exposure: "lan" }),
      [`GET ${base}`]: () => jsonResponse(200, app),
      [`GET ${base}/webhook`]: () => jsonResponse(200, { ...webhookInfo, url }),
    });
    const { user } = renderRoute(`/applications/${appId}`);
    vi.spyOn(navigator, "clipboard", "get").mockReturnValue(undefined as unknown as Clipboard);

    await user.click(await screen.findByRole("button", { name: "Sélectionner l'URL du webhook" }));
    const input = screen.getByDisplayValue<HTMLInputElement>(url);
    expect(input).toHaveFocus();
    expect(input.selectionStart).toBe(0);
    expect(input.selectionEnd).toBe(url.length);
  });

  it("deletes after typing the slug", async () => {
    const fetchMock = mockApi({
      [`GET ${base}`]: () => jsonResponse(200, app),
      [`GET ${base}/environments/production/variables`]: () => jsonResponse(200, { items: [] }),
      [`GET ${base}/webhook`]: () => jsonResponse(200, webhookInfo),
      [`DELETE ${base}`]: () => new Response(null, { status: 204 }),
    });
    const { user, router } = renderRoute(`/applications/${appId}`);

    const confirm = await screen.findByLabelText("Saisissez mon-api pour confirmer");
    const button = screen.getByRole("button", { name: "Supprimer définitivement" });
    expect(button).toBeDisabled();
    await user.type(confirm, "mon-api");
    await user.click(button);

    await waitFor(() => {
      expect(router.state.location.pathname).toBe("/applications");
    });
    expect(callsTo(fetchMock, "DELETE", base)).toHaveLength(1);
  });

  it("is read-only for viewers", async () => {
    mockApi({
      "GET /api/v1/auth/me": () => jsonResponse(200, userWith("viewer")),
      [`GET ${base}`]: () => jsonResponse(200, app),
      [`GET ${base}/environments/production/variables`]: () => jsonResponse(200, { items: [] }),
      [`GET ${base}/webhook`]: () => jsonResponse(200, webhookInfo),
    });
    renderRoute(`/applications/${appId}`);
    expect(await screen.findByText("dop-mon-api-production")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Modifier" })).not.toBeInTheDocument();
    expect(screen.queryByText("Ajouter une variable")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Générer/ })).not.toBeInTheDocument();
    expect(screen.queryByText("Supprimer l'application")).not.toBeInTheDocument();
  });

  it("explains an unknown application", async () => {
    mockApi({ [`GET ${base}`]: () => errorResponse(404, "NOT_FOUND", "Application introuvable.") });
    renderRoute(`/applications/${appId}`);
    expect(await screen.findByRole("heading", { name: "Application introuvable" })).toBeInTheDocument();
  });
});
