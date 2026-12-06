import { screen, waitFor, within } from "@testing-library/react";
import { callsTo, errorResponse, jsonResponse, mockApi, renderRoute, userWith } from "@/test/render";

const appId = "1d3c8a9e-0000-4000-8000-0000000000bb";
const providerId = "5b2f7c1a-0000-4000-8000-0000000000dd";

const app = {
  id: appId,
  slug: "mon-api",
  name: "Mon API",
  description: "",
  repository: { git_connection_id: "6f1c2a52-0000-4000-8000-0000000000aa", external_id: "42", full_name: "acme/api", default_branch: "main", web_url: "https://x" },
  build_context: ".",
  dockerfile_path: "Dockerfile",
  container_port: 8080,
  health_check_path: "",
  environments: [{ environment: "production", branch: "main", auto_deploy: false, compose_project: "dop-mon-api-production", updated_at: "2026-12-02T10:00:00Z" }],
  created_at: "2026-12-02T10:00:00Z",
  updated_at: "2026-12-02T10:00:00Z",
};

const domain = (id: string, hostname: string, extra: Record<string, unknown> = {}) => ({
  id,
  application_id: appId,
  environment: "production",
  hostname,
  target_port: 8080,
  tls: "http01",
  redirect_https: true,
  is_primary: false,
  redirect_to_primary: false,
  dns_provider_id: null,
  manage_dns: false,
  dns: { status: "ok", detail: "Résolu vers 203.0.113.10.", checked_at: "2026-12-02T10:00:00Z" },
  certificate: { status: "valid", not_before: "2026-12-01T00:00:00Z", not_after: "2027-03-01T00:00:00Z", issuer: "R12", last_error: "", next_attempt_at: null },
  created_at: "2026-12-02T10:00:00Z",
  updated_at: "2026-12-02T10:00:00Z",
  ...extra,
});

const provider = { id: providerId, kind: "cloudflare", name: "Cloudflare", status: "active", last_error: "", last_verified_at: "2026-12-02T10:00:00Z", created_at: "2026-12-02T10:00:00Z" };

const appRoutes = (domains: unknown[]) => ({
  [`GET /api/v1/applications/${appId}`]: () => jsonResponse(200, app),
  [`GET /api/v1/applications/${appId}/environments/production/variables`]: () => jsonResponse(200, { items: [] }),
  [`GET /api/v1/applications/${appId}/deployments`]: () => jsonResponse(200, { items: [], page: 1, per_page: 10, total: 0 }),
  [`GET /api/v1/applications/${appId}/webhook`]: () =>
    jsonResponse(200, { provider: "github", configured: false, secret_updated_at: null, path: "/x", url: null, deliveries: [] }),
  [`GET /api/v1/applications/${appId}/domains`]: () => jsonResponse(200, { items: domains }),
  "GET /api/v1/dns-providers": () => jsonResponse(200, { items: [provider] }),
});

const primaryId = "9a000000-0000-4000-8000-000000000001";
const wwwId = "9a000000-0000-4000-8000-000000000002";

describe("Domains panel", () => {
  it("shows domains with their DNS and certificate state", async () => {
    mockApi(
      appRoutes([
        domain(primaryId, "shop.example.com", { is_primary: true }),
        domain(wwwId, "www.example.com", {
          redirect_to_primary: true,
          dns: { status: "mismatch", detail: "Adresses inattendues : 198.51.100.7 (attendu : 203.0.113.10).", checked_at: null },
          certificate: { status: "failed", not_before: null, not_after: null, issuer: "", last_error: "urn:ietf:params:acme:error:unauthorized", next_attempt_at: "2026-12-02T11:00:00Z" },
        }),
      ]),
    );
    renderRoute(`/applications/${appId}`);
    const panel = await screen.findByRole("region", { name: "Domaines" });
    expect(await within(panel).findByRole("link", { name: /shop\.example\.com/ })).toHaveAttribute("href", "https://shop.example.com");
    expect(within(panel).getByText("Principal")).toBeInTheDocument();
    expect(within(panel).getByText(/Certificat jusqu'au/)).toBeInTheDocument();
    expect(within(panel).getByText("DNS vers une autre adresse")).toBeInTheDocument();
    expect(within(panel).getByText(/Adresses inattendues/)).toBeInTheDocument();
    expect(within(panel).getByText("Certificat en échec")).toBeInTheDocument();
    expect(within(panel).getByText(/urn:ietf:params:acme:error:unauthorized/)).toBeInTheDocument();
    // Only the secondary domain can become primary.
    expect(within(panel).getAllByRole("button", { name: "Définir comme principal" })).toHaveLength(1);
  });

  it("adds a domain, converting the name to ASCII", async () => {
    const fetchMock = mockApi({
      ...appRoutes([]),
      [`POST /api/v1/applications/${appId}/environments/production/domains`]: () => jsonResponse(201, domain(primaryId, "xn--caf-dma.example.fr")),
    });
    const { user } = renderRoute(`/applications/${appId}`);
    const panel = await screen.findByRole("region", { name: "Domaines" });
    await user.click(await within(panel).findByRole("button", { name: "Ajouter un domaine" }));
    await user.type(within(panel).getByLabelText("Nom de domaine"), "Café.Example.fr.");
    await user.click(within(panel).getByRole("button", { name: "Ajouter" }));

    await waitFor(() => { expect(callsTo(fetchMock, "POST", `/api/v1/applications/${appId}/environments/production/domains`)).toHaveLength(1); });
    const [init] = callsTo(fetchMock, "POST", `/api/v1/applications/${appId}/environments/production/domains`);
    expect(JSON.parse(init?.body as string)).toEqual({
      hostname: "xn--caf-dma.example.fr",
      target_port: 8080,
      tls: "http01",
      redirect_https: true,
      redirect_to_primary: false,
      dns_provider_id: null,
      manage_dns: false,
    });
  });

  it("requires DNS-01 and a provider for a wildcard", async () => {
    const fetchMock = mockApi(appRoutes([]));
    const { user } = renderRoute(`/applications/${appId}`);
    const panel = await screen.findByRole("region", { name: "Domaines" });
    await user.click(await within(panel).findByRole("button", { name: "Ajouter un domaine" }));
    await user.type(within(panel).getByLabelText("Nom de domaine"), "*.preview.example.com");
    await user.click(within(panel).getByRole("button", { name: "Ajouter" }));
    expect(await within(panel).findByText("Un wildcard exige le défi DNS-01.")).toBeInTheDocument();

    await user.selectOptions(within(panel).getByLabelText("Certificat"), "dns01");
    await user.click(within(panel).getByRole("button", { name: "Ajouter" }));
    expect(await within(panel).findByText("Choisissez un fournisseur DNS.")).toBeInTheDocument();
    expect(callsTo(fetchMock, "POST", `/api/v1/applications/${appId}/environments/production/domains`)).toHaveLength(0);
  });

  it("behind Cloudflare Tunnel, adds a domain without certificate nor DNS management", async () => {
    const fetchMock = mockApi({
      ...appRoutes([domain(primaryId, "shop.example.com", { tls: "none", redirect_https: false, certificate: null, is_primary: true })]),
      "GET /api/v1/platform": () => jsonResponse(200, { exposure: "cloudflare-tunnel" }),
      [`POST /api/v1/applications/${appId}/environments/production/domains`]: () =>
        jsonResponse(201, domain(wwwId, "*.preview.example.com", { tls: "none", redirect_https: false, certificate: null })),
    });
    const { user } = renderRoute(`/applications/${appId}`);
    const panel = await screen.findByRole("region", { name: "Domaines" });
    expect(await within(panel).findByRole("link", { name: /shop\.example\.com/ })).toHaveAttribute("href", "https://shop.example.com");
    expect(within(panel).getByText("HTTPS par Cloudflare")).toBeInTheDocument();
    expect(within(panel).queryByRole("button", { name: /certificat/i })).not.toBeInTheDocument();

    await user.click(within(panel).getByRole("button", { name: "Ajouter un domaine" }));
    expect(within(panel).queryByLabelText("Certificat")).not.toBeInTheDocument();
    expect(within(panel).queryByText(/enregistrements A\/AAAA/)).not.toBeInTheDocument();
    expect(within(panel).getByText(/publiez ce nom dans le tunnel/)).toBeInTheDocument();
    // A wildcard needs no DNS-01 challenge: Cloudflare holds the certificate.
    await user.type(within(panel).getByLabelText("Nom de domaine"), "*.preview.example.com");
    await user.click(within(panel).getByRole("button", { name: "Ajouter" }));

    await waitFor(() => { expect(callsTo(fetchMock, "POST", `/api/v1/applications/${appId}/environments/production/domains`)).toHaveLength(1); });
    const [init] = callsTo(fetchMock, "POST", `/api/v1/applications/${appId}/environments/production/domains`);
    expect(JSON.parse(init?.body as string)).toMatchObject({ hostname: "*.preview.example.com", tls: "none", redirect_https: false, manage_dns: false });
  });

  it("on the local network, adds a plain HTTP domain without certificate nor Cloudflare", async () => {
    const fetchMock = mockApi({
      // A domain created in direct mode before the switch keeps its certificate in base: served in HTTP.
      ...appRoutes([domain(primaryId, "shop.lan", { is_primary: true })]),
      "GET /api/v1/platform": () => jsonResponse(200, { exposure: "lan" }),
      [`POST /api/v1/applications/${appId}/environments/production/domains`]: () =>
        jsonResponse(201, domain(wwwId, "*.preview.lan", { tls: "none", redirect_https: false, certificate: null })),
    });
    const { user } = renderRoute(`/applications/${appId}`);
    const panel = await screen.findByRole("region", { name: "Domaines" });
    expect(await within(panel).findByRole("link", { name: /shop\.lan/ })).toHaveAttribute("href", "http://shop.lan");
    expect(within(panel).getByText("HTTP, réseau local")).toBeInTheDocument();
    expect(within(panel).queryByText(/Cloudflare/)).not.toBeInTheDocument();
    expect(within(panel).queryByRole("button", { name: /certificat/i })).not.toBeInTheDocument();

    await user.click(within(panel).getByRole("button", { name: "Ajouter un domaine" }));
    expect(within(panel).queryByLabelText("Certificat")).not.toBeInTheDocument();
    expect(within(panel).queryByLabelText("Fournisseur DNS")).not.toBeInTheDocument();
    expect(within(panel).queryByText(/enregistrements A\/AAAA/)).not.toBeInTheDocument();
    expect(within(panel).queryByText(/HTTPS/)).not.toBeInTheDocument();
    expect(within(panel).getByText(/DNS du réseau local/)).toBeInTheDocument();
    // A wildcard needs no DNS-01 challenge: no certificate at all.
    await user.type(within(panel).getByLabelText("Nom de domaine"), "*.preview.lan");
    await user.click(within(panel).getByRole("button", { name: "Ajouter" }));

    await waitFor(() => { expect(callsTo(fetchMock, "POST", `/api/v1/applications/${appId}/environments/production/domains`)).toHaveLength(1); });
    const [init] = callsTo(fetchMock, "POST", `/api/v1/applications/${appId}/environments/production/domains`);
    expect(JSON.parse(init?.body as string)).toMatchObject({ hostname: "*.preview.lan", tls: "none", redirect_https: false, manage_dns: false });
  });

  it("shows server conflicts and runs domain actions", async () => {
    const fetchMock = mockApi({
      ...appRoutes([domain(primaryId, "shop.example.com", { is_primary: true }), domain(wwwId, "www.example.com")]),
      [`POST /api/v1/applications/${appId}/environments/production/domains`]: () => errorResponse(409, "CONFLICT", "Ce nom de domaine est déjà utilisé."),
      [`POST /api/v1/domains/${wwwId}/primary`]: () => jsonResponse(200, domain(wwwId, "www.example.com", { is_primary: true })),
      [`POST /api/v1/domains/${primaryId}/dns-check`]: () => jsonResponse(200, domain(primaryId, "shop.example.com", { is_primary: true })),
    });
    const { user } = renderRoute(`/applications/${appId}`);
    const panel = await screen.findByRole("region", { name: "Domaines" });
    await user.click(await within(panel).findByRole("button", { name: "Définir comme principal" }));
    await waitFor(() => { expect(callsTo(fetchMock, "POST", `/api/v1/domains/${wwwId}/primary`)).toHaveLength(1); });
    await user.click(within(panel).getAllByRole("button", { name: "Vérifier le DNS" })[0] as HTMLElement);
    await waitFor(() => { expect(callsTo(fetchMock, "POST", `/api/v1/domains/${primaryId}/dns-check`)).toHaveLength(1); });

    await user.click(within(panel).getByRole("button", { name: "Ajouter un domaine" }));
    await user.type(within(panel).getByLabelText("Nom de domaine"), "taken.example.com");
    await user.click(within(panel).getByRole("button", { name: "Ajouter" }));
    expect(await within(panel).findByText("Ce nom de domaine est déjà utilisé.")).toBeInTheDocument();
  });

  it("is read-only for viewers", async () => {
    const fetchMock = mockApi({
      ...appRoutes([domain(primaryId, "shop.example.com", { is_primary: true })]),
      "GET /api/v1/auth/me": () => jsonResponse(200, userWith("viewer")),
    });
    renderRoute(`/applications/${appId}`);
    const panel = await screen.findByRole("region", { name: "Domaines" });
    expect(await within(panel).findByText("shop.example.com")).toBeInTheDocument();
    expect(within(panel).getByRole("button", { name: "Vérifier le DNS" })).toBeInTheDocument();
    expect(within(panel).queryByRole("button", { name: "Ajouter un domaine" })).not.toBeInTheDocument();
    expect(within(panel).queryByRole("button", { name: /Supprimer/ })).not.toBeInTheDocument();
    expect(callsTo(fetchMock, "GET", "/api/v1/dns-providers")).toHaveLength(0);
  });
});

describe("DNS providers", () => {
  it("adds a Cloudflare account without ever showing the token", async () => {
    const fetchMock = mockApi({
      "GET /api/v1/dns-providers": () => jsonResponse(200, { items: [] }),
      "POST /api/v1/dns-providers": () => jsonResponse(201, provider),
    });
    const { user } = renderRoute("/settings");
    const panel = await screen.findByRole("region", { name: "Fournisseurs DNS" });
    const token = within(panel).getByLabelText("Jeton d'API");
    expect(token).toHaveAttribute("type", "password");
    await user.type(token, "cf-token-0123456789abcdefghij");
    await user.click(within(panel).getByRole("button", { name: "Enregistrer" }));
    expect(await within(panel).findByText(/Le jeton ne sera plus affiché/)).toBeInTheDocument();
    const [init] = callsTo(fetchMock, "POST", "/api/v1/dns-providers");
    expect(JSON.parse(init?.body as string)).toEqual({ name: "Cloudflare", token: "cf-token-0123456789abcdefghij" });
    expect(token).toHaveValue("");
  });

  it("lets developers see providers without managing them", async () => {
    mockApi({
      "GET /api/v1/auth/me": () => jsonResponse(200, userWith("developer")),
      "GET /api/v1/dns-providers": () => jsonResponse(200, { items: [{ ...provider, status: "invalid", last_error: "Jeton refusé par Cloudflare." }] }),
    });
    renderRoute("/settings");
    const panel = await screen.findByRole("region", { name: "Fournisseurs DNS" });
    expect(await within(panel).findByText("Jeton refusé")).toBeInTheDocument();
    expect(within(panel).queryByRole("button", { name: "Vérifier" })).not.toBeInTheDocument();
    expect(within(panel).queryByLabelText("Jeton d'API")).not.toBeInTheDocument();
  });
});
